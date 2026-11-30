package v1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"
	"golang.org/x/time/rate"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// RefanOutLister pages live embedded listings (*matching.KNN).
type RefanOutLister interface {
	ListLiveForRefanOut(ctx context.Context, f matching.RefanOutFilter) ([]matching.RefanOutRow, error)
}

// FanOutPublisher publishes the same OpportunityFanOutV1 event the worker
// publishes after an embed, so the existing consumer does the matching.
type FanOutPublisher interface {
	PublishFanOut(ctx context.Context, job eventsv1.OpportunityFanOutV1) error
}

// MatchRetirer retires (or restores) existing matches per listing
// (*matching.Retirer).
type MatchRetirer interface {
	RetireListing(ctx context.Context, opportunityID string, opts matching.RetireOptions) (matching.RetireResult, error)
	UnretireListings(ctx context.Context, opportunityIDs []string, dryRun bool) (matching.UnretireResult, error)
}

// RefanOutDeps wires the re-fan-out endpoint.
type RefanOutDeps struct {
	Lister    RefanOutLister
	Publisher FanOutPublisher
	// MaxBatch caps one call's limit (default 500).
	MaxBatch int
	// RatePerSec bounds publishes per second so the consumer is not flooded
	// (default 50; <=0 uses the default).
	RatePerSec float64
	// Retirer enables retire=true / unretire=true; nil answers 501.
	Retirer MatchRetirer
	// MaxRetireBatch caps listings evaluated per retire call (default 50):
	// each listing loads seeker profiles and may embed titles, which is far
	// heavier than a publish.
	MaxRetireBatch int
	// MaxRetirePerCall is the safety breaker: at most this many matches are
	// retired (or counted, in a dry run) per call (default 1000).
	MaxRetirePerCall int
	// MaxRetireCall is an in-process time budget for one retire call: it stops
	// between listings once exceeded and returns next_after_id (default 20 s,
	// under Frame's 30 s HTTP write timeout). It is not a per-peer timeout.
	MaxRetireCall time.Duration
}

const (
	defaultRetireBatch   = 50
	defaultRetirePerCall = 1000
	defaultRetireCall    = 20 * time.Second
)

const (
	defaultRefanOutBatch = 500
	defaultRefanOutRate  = 50.0
	// maxRefanOutCallSeconds keeps one call under Frame's 30 s HTTP write
	// timeout: batch is clamped to rate x this budget.
	maxRefanOutCallSeconds = 25.0
)

// ClampRefanOut applies defaults and bounds the batch so a call at the given
// rate finishes within maxRefanOutCallSeconds.
func ClampRefanOut(batch int, perSec float64) (int, float64) {
	if batch <= 0 {
		batch = defaultRefanOutBatch
	}
	if perSec <= 0 {
		perSec = defaultRefanOutRate
	}
	if budget := int(perSec * maxRefanOutCallSeconds); batch > budget {
		batch = max(budget, 1)
	}
	return batch, perSec
}

type refanOutResponse struct {
	OK        bool `json:"ok"`
	DryRun    bool `json:"dry_run"`
	Scanned   int  `json:"scanned"`
	Published int  `json:"published"`
	// NextAfterID is the cursor to pass as after_id on the next call; it is
	// the last listing handled, so a partial or failed call resumes exactly.
	NextAfterID string `json:"next_after_id"`
	// Done is true when the catalogue (for this filter) is exhausted.
	Done      bool   `json:"done"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Error     string `json:"error,omitempty"`

	// Retire mode (retire=true). Retired / WouldRetire (dry run) total the
	// matches hidden; Evaluated the untouched 'new' matches considered.
	Retire      bool `json:"retire,omitempty"`
	Evaluated   int  `json:"evaluated,omitempty"`
	Retired     int  `json:"retired,omitempty"`
	WouldRetire int  `json:"would_retire,omitempty"`
	// Skipped counts listings whose fit rules could not run (no facts).
	Skipped int `json:"skipped,omitempty"`
	// CapHit is true when the per-call retirement cap stopped the call; the
	// cursor then points before the unfinished listing, so the next call
	// resumes there (raise MATCHING_RETIRE_MAX_PER_CALL or just continue).
	CapHit bool `json:"cap_hit,omitempty"`
	// Truncated is set on a dry run whose breaker cut a listing short: that
	// listing's would_retire is a lower bound and the cursor moved past it.
	Truncated bool `json:"truncated,omitempty"`
	// TimeBudgetHit is true when the call's time budget stopped it early;
	// continue from next_after_id.
	TimeBudgetHit bool                `json:"time_budget_hit,omitempty"`
	PerListing    []retireListingStat `json:"per_listing,omitempty"`
	// Unretire mode (unretire=true).
	Unretire      bool `json:"unretire,omitempty"`
	Unretired     int  `json:"unretired,omitempty"`
	WouldUnretire int  `json:"would_unretire,omitempty"`
	// Parked counts restored matches that exceeded the candidate's weekly
	// budget and were set to overflow instead (would_park on a dry run).
	Parked    int `json:"parked_overflow,omitempty"`
	WouldPark int `json:"would_park_overflow,omitempty"`
}

type retireListingStat struct {
	OpportunityID string `json:"opportunity_id"`
	Evaluated     int    `json:"evaluated"`
	Retired       int    `json:"retired,omitempty"`
	WouldRetire   int    `json:"would_retire,omitempty"`
}

// RefanOutHandler serves POST /_admin/matches/refanout: it re-publishes the
// fan-out event for one keyset page of live listings (active, visible,
// embedded, not expired), marked Replay so the consumer refreshes matches
// under the current rules without alerting anyone. Embeddings are untouched.
//
// Query: kind, posted_since, seen_since (RFC3339 or YYYY-MM-DD), after_id,
// limit (<= MaxBatch), dry_run=true (count only). The operator repeats the
// call with next_after_id until done is true. Re-running is safe: match rows
// are upserted per (candidate, opportunity).
func RefanOutHandler(deps RefanOutDeps) http.Handler {
	maxBatch, perSec := ClampRefanOut(deps.MaxBatch, deps.RatePerSec)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeRefanOut(w, http.StatusMethodNotAllowed, refanOutResponse{Error: "method not allowed"})
			return
		}
		ctx := r.Context()
		q := r.URL.Query()
		f := matching.RefanOutFilter{
			Kind:    strings.TrimSpace(q.Get("kind")),
			AfterID: strings.TrimSpace(q.Get("after_id")),
			Limit:   maxBatch,
		}
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				writeRefanOut(w, http.StatusBadRequest, refanOutResponse{Error: "limit must be a positive integer"})
				return
			}
			f.Limit = min(n, maxBatch)
		}
		var err error
		if f.PostedSince, err = parseSince(q.Get("posted_since")); err != nil {
			writeRefanOut(w, http.StatusBadRequest, refanOutResponse{Error: "posted_since: " + err.Error()})
			return
		}
		if f.SeenSince, err = parseSince(q.Get("seen_since")); err != nil {
			writeRefanOut(w, http.StatusBadRequest, refanOutResponse{Error: "seen_since: " + err.Error()})
			return
		}
		dry := q.Get("dry_run") == "true"
		retire, unretire := q.Get("retire") == "true", q.Get("unretire") == "true"
		if retire && unretire {
			writeRefanOut(w, http.StatusBadRequest, refanOutResponse{Error: "retire and unretire are mutually exclusive"})
			return
		}
		if (retire || unretire) && deps.Retirer == nil {
			writeRefanOut(w, http.StatusNotImplemented, refanOutResponse{Error: "retire is not configured"})
			return
		}
		if retire && f.Kind == "" {
			// Fit rules are calibrated per kind; a retire pass must be explicit about it.
			writeRefanOut(w, http.StatusBadRequest, refanOutResponse{Error: "retire requires an explicit kind (e.g. kind=job)"})
			return
		}
		if retire || unretire {
			// Retire passes are heavier per listing than a publish.
			f.Limit = min(f.Limit, retireBatch(deps.MaxRetireBatch))
			f.SkipEmbedding = true // not needed: nothing is published
		}

		rows, err := deps.Lister.ListLiveForRefanOut(ctx, f)
		if err != nil {
			util.Log(ctx).WithError(err).Error("refanout: list failed")
			writeRefanOut(w, http.StatusInternalServerError, refanOutResponse{Error: "list failed"})
			return
		}
		resp := refanOutResponse{OK: true, DryRun: dry, Scanned: len(rows), NextAfterID: f.AfterID}
		switch {
		case retire:
			retireListings(ctx, w, deps, rows, f, dry, perSec, &resp)
			return
		case unretire:
			unretireListings(ctx, w, deps, rows, f, dry, &resp)
			return
		}
		limiter := rate.NewLimiter(rate.Limit(perSec), 1)
		for _, row := range rows {
			if dry {
				resp.NextAfterID = row.OpportunityID
				continue
			}
			if err := limiter.Wait(ctx); err != nil {
				resp.Cancelled = true
				break
			}
			if err := deps.Publisher.PublishFanOut(ctx, fanOutEvent(row)); err != nil {
				util.Log(ctx).WithError(err).WithField("opportunity_id", row.OpportunityID).
					Error("refanout: publish failed; stopping")
				resp.OK = false
				resp.Error = fmt.Sprintf("publish %s failed", row.OpportunityID)
				writeRefanOut(w, http.StatusBadGateway, resp)
				return
			}
			resp.Published++
			resp.NextAfterID = row.OpportunityID
		}
		// A short page is the end only when it was fully handled.
		resp.Done = !resp.Cancelled && len(rows) < f.Limit
		util.Log(ctx).WithField("scanned", resp.Scanned).WithField("published", resp.Published).
			WithField("next_after_id", resp.NextAfterID).WithField("done", resp.Done).
			Info("refanout: batch complete")
		writeRefanOut(w, http.StatusOK, resp)
	})
}

func retireBatch(n int) int {
	if n <= 0 {
		return defaultRetireBatch
	}
	return n
}

// retireListings is the retire=true pass: it evaluates each listing's
// existing 'new' matches synchronously (so the response can report counts and
// the cap) and publishes nothing, so nobody is alerted.
func retireListings(ctx context.Context, w http.ResponseWriter, deps RefanOutDeps, rows []matching.RefanOutRow,
	f matching.RefanOutFilter, dry bool, perSec float64, resp *refanOutResponse) {
	resp.Retire = true
	budget := deps.MaxRetirePerCall
	if budget <= 0 {
		budget = defaultRetirePerCall
	}
	limiter := rate.NewLimiter(rate.Limit(perSec), 1)
	callBudget := deps.MaxRetireCall
	if callBudget <= 0 {
		callBudget = defaultRetireCall
	}
	started := time.Now()
	capped := false
	for i, row := range rows {
		// In-process budget, checked between listings (always one listing of progress).
		if i > 0 && time.Since(started) >= callBudget {
			resp.TimeBudgetHit = true
			break
		}
		if err := limiter.Wait(ctx); err != nil {
			resp.Cancelled = true
			break
		}
		left := budget - resp.Retired - resp.WouldRetire
		if left <= 0 {
			capped = true
			break
		}
		res, err := deps.Retirer.RetireListing(ctx, row.OpportunityID, matching.RetireOptions{DryRun: dry, Max: left})
		if err != nil {
			util.Log(ctx).WithError(err).WithField("opportunity_id", row.OpportunityID).
				Error("refanout: retire failed; stopping")
			resp.OK = false
			resp.Error = fmt.Sprintf("retire %s failed", row.OpportunityID)
			writeRefanOut(w, http.StatusBadGateway, *resp)
			return
		}
		resp.Evaluated += res.Evaluated
		resp.Retired += res.Retired
		resp.WouldRetire += res.WouldRetire
		if res.Skipped != "" {
			resp.Skipped++
		}
		if res.Retired+res.WouldRetire > 0 {
			resp.PerListing = append(resp.PerListing, retireListingStat{
				OpportunityID: row.OpportunityID, Evaluated: res.Evaluated,
				Retired: res.Retired, WouldRetire: res.WouldRetire,
			})
		}
		if res.CapHit {
			capped = true
			if dry {
				// A dry run retires nothing, so re-running the listing would
				// loop forever: move past it and say its count is partial.
				resp.Truncated = true
				resp.NextAfterID = row.OpportunityID
			}
			// A real run made progress (it retired up to the cap); the cursor
			// stays before the listing so the rest is retired next call.
			break
		}
		resp.NextAfterID = row.OpportunityID
	}
	resp.CapHit = capped
	resp.Done = !resp.Cancelled && !capped && !resp.TimeBudgetHit && len(rows) < f.Limit
	util.Log(ctx).WithField("evaluated", resp.Evaluated).WithField("retired", resp.Retired).
		WithField("would_retire", resp.WouldRetire).WithField("dry_run", dry).
		WithField("cap_hit", capped).WithField("next_after_id", resp.NextAfterID).
		Info("refanout: retire batch complete")
	writeRefanOut(w, http.StatusOK, *resp)
}

// unretireListings restores retired matches of one page of listings.
func unretireListings(ctx context.Context, w http.ResponseWriter, deps RefanOutDeps, rows []matching.RefanOutRow,
	f matching.RefanOutFilter, dry bool, resp *refanOutResponse) {
	resp.Unretire = true
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.OpportunityID
	}
	res, err := deps.Retirer.UnretireListings(ctx, ids, dry)
	if err != nil {
		util.Log(ctx).WithError(err).Error("refanout: unretire failed")
		resp.OK = false
		resp.Error = "unretire failed"
		writeRefanOut(w, http.StatusBadGateway, *resp)
		return
	}
	if dry {
		resp.WouldUnretire, resp.WouldPark = res.Restored, res.Parked
	} else {
		resp.Unretired, resp.Parked = res.Restored, res.Parked
	}
	if len(ids) > 0 {
		resp.NextAfterID = ids[len(ids)-1]
	}
	resp.Done = len(rows) < f.Limit
	util.Log(ctx).WithField("unretired", res.Restored).WithField("parked", res.Parked).WithField("dry_run", dry).Info("refanout: unretire batch complete")
	writeRefanOut(w, http.StatusOK, *resp)
}

func fanOutEvent(r matching.RefanOutRow) eventsv1.OpportunityFanOutV1 {
	ev := eventsv1.OpportunityFanOutV1{
		OpportunityID: r.OpportunityID,
		Title:         r.Title,
		IssuingEntity: r.IssuingEntity,
		Description:   r.Description,
		Kind:          r.Kind,
		Country:       r.Country,
		AmountMax:     r.AmountMax,
		Embedding:     r.Embedding,
		Replay:        true,
	}
	if r.PostedAt != nil {
		ev.PostedAt = r.PostedAt.UTC().Format(time.RFC3339)
	}
	return ev
}

func parseSince(v string) (*time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("want RFC3339 or YYYY-MM-DD")
}

func writeRefanOut(w http.ResponseWriter, status int, resp refanOutResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// QueueFanOutPublisher publishes OpportunityFanOutV1 on the fan-out queue
// the consumer drains (same envelope the worker's embed handler publishes).
type QueueFanOutPublisher struct {
	svc *frame.Service
	ref string
}

// NewQueueFanOutPublisher builds a publisher for queue reference ref (the
// reference must be registered with queueurl.RegisterPublisher).
func NewQueueFanOutPublisher(svc *frame.Service, ref string) *QueueFanOutPublisher {
	return &QueueFanOutPublisher{svc: svc, ref: ref}
}

// PublishFanOut implements FanOutPublisher.
func (p *QueueFanOutPublisher) PublishFanOut(ctx context.Context, job eventsv1.OpportunityFanOutV1) error {
	if p == nil || p.svc == nil || p.svc.QueueManager() == nil {
		return fmt.Errorf("fanout publisher: queue manager not configured")
	}
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, job))
	if err != nil {
		return fmt.Errorf("fanout publisher: marshal: %w", err)
	}
	return p.svc.QueueManager().Publish(ctx, p.ref, body)
}
