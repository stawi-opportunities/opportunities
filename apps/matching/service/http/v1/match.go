package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// CandidateStore is the read-only interface the match handler needs.
// Real impl is *candidatestore.Reader from pkg/candidatestore.
type CandidateStore interface {
	LatestEmbedding(ctx context.Context, candidateID string) (eventsv1.CandidateEmbeddingV1, error)
	LatestPreferences(ctx context.Context, candidateID string) (eventsv1.PreferencesUpdatedV1, error)
}

// SearchRequest carries the parameters the match handler wants the
// search adapter to filter on. Vector is the KNN query vector.
type SearchRequest struct {
	Vector             []float32
	Limit              int
	RemotePreference   string
	SalaryMinFloor     int
	PreferredLocations []string
}

// SearchHit is one row from the opportunities canonical store returned
// to the match handler.
//
// Reasons is an optional list of short, human-readable strings explaining
// why this opportunity matched (populated when the per-kind matcher is
// run; empty for the CV-vs-job KNN-only pipeline).
type SearchHit struct {
	CanonicalID string
	Slug        string
	Title       string
	ApplyURL    string
	Company     string
	Score       float64
	Reasons     []string
}

// SearchIndex is the interface the handler depends on. The production
// implementation is *PostgresSearch (pgvector KNN + JSONB filters).
type SearchIndex interface {
	KNNWithFilters(ctx context.Context, req SearchRequest) ([]SearchHit, error)
}

// MatchDeps bundles collaborators.
type MatchDeps struct {
	Svc     *frame.Service
	Store   CandidateStore
	Search  SearchIndex
	Persist MatchPersister // optional; when set, results land in candidate_matches
	// WeekCount optional; when set with Entitlements, enforces weekly remaining on persist.
	WeekCount WeekCounter
	// Entitlements returns plan caps for the candidate (free-proof when unpaid).
	Entitlements func(ctx context.Context, candidateID string) billing.Entitlements
	TopK         int // default 20
	// RequireAuthCandidate when non-empty forces the query candidate_id to
	// match the authenticated identity (prevents IDOR on the legacy route).
	RequireAuthCandidate string
	// WantsAlerts gates every-match notification (match_alerts). Digests cover summaries.
	WantsAlerts func(ctx context.Context, candidateID string) bool
	// NotificationCli is the platform notification service client (profile-style).
	NotificationCli notificationv1connect.NotificationServiceClient
	// Templates are MESSAGE_TEMPLATE_* names from config.
	Templates notify.Templates
	// ProfileID resolves candidate_id → platform profile_id. Nil → use candidate_id.
	ProfileID func(ctx context.Context, candidateID string) string
	// PublicSiteURL for dashboard links in template variables.
	PublicSiteURL string
	// FreeTier limits what an unpaid candidate sees (nil fails closed:
	// everyone gets the free tier).
	FreeTier *freetier.Gate
	// Alerts delivers the match alert (delayed for unpaid candidates). Nil:
	// no alert.
	Alerts *alerts.Dispatcher
	// ServiceCtx is the service's lifetime context (cancelled on shutdown).
	// The matches-ready side effects run on it in Frame's worker pool, so
	// a client that disconnects once its matches are computed does not
	// drop them. Nil runs them inline on the request context.
	ServiceCtx context.Context
}

// matchResponse is the JSON body returned from the handler.
type matchResponse struct {
	OK           bool               `json:"ok"`
	CandidateID  string             `json:"candidate_id"`
	MatchBatchID string             `json:"match_batch_id"`
	Matches      []matchResponseRow `json:"matches"`
	// LockedCount is set for an unpaid candidate: how many further matches
	// exist, never which.
	LockedCount *int `json:"locked_count,omitempty"`
	// SubscriptionRequired is set for an unpaid candidate: free seekers are
	// not matched on request (they search jobs themselves).
	SubscriptionRequired bool `json:"subscription_required,omitempty"`
}

type matchResponseRow struct {
	CanonicalID string   `json:"canonical_id"`
	Slug        string   `json:"slug,omitempty"`
	Title       string   `json:"title,omitempty"`
	ApplyURL    string   `json:"apply_url,omitempty"`
	Company     string   `json:"company,omitempty"`
	Score       *float64 `json:"score,omitempty"`
	Reasons     []string `json:"reasons,omitempty"`
}

// MatchHandler returns an http.HandlerFunc for:
//
//	GET /candidates/match?candidate_id=cnd_X
//
// Prefer wrapping with CandidateAuth and omitting candidate_id so the
// JWT subject is used. When candidate_id is supplied it must match the
// authenticated subject (when RequireAuthCandidate is set via auth MW
// context, or when both are present).
//
// Reads the candidate's latest embedding + preferences, runs
// a pgvector KNN-with-filters query, takes the top-K by score, persists
// into candidate_matches, emits MatchesReadyV1, returns JSON.
func MatchHandler(deps MatchDeps) http.HandlerFunc {
	svcPipeline := NewMatchService(deps.Store, deps.Search, deps.TopK)
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)

		if r.Method != http.MethodGet {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		candidateID := strings.TrimSpace(r.URL.Query().Get("candidate_id"))
		// Prefer authenticated identity when available.
		if authID, ok := candidateIDFromAuth(ctx); ok {
			if candidateID != "" && candidateID != authID {
				http.Error(w, `{"error":"candidate_id does not match authenticated subject"}`, http.StatusForbidden)
				return
			}
			candidateID = authID
		}
		if candidateID == "" {
			http.Error(w, `{"error":"candidate_id is required"}`, http.StatusBadRequest)
			return
		}

		// Free seekers get no automatic matching (owner decision
		// 2026-12-09): no search runs for them; they learn how many matches
		// they are missing, never which.
		if paid, pErr := deps.FreeTier.Paid(ctx, candidateID); pErr != nil || !paid {
			if pErr != nil {
				log.WithError(pErr).Error("match: tier lookup failed")
				http.Error(w, `{"error":"could not load your plan"}`, http.StatusBadGateway)
				return
			}
			view, vErr := deps.FreeTier.View(ctx, candidateID, candidateID)
			if vErr != nil {
				log.WithError(vErr).Error("match: free tier lookup failed")
				http.Error(w, `{"error":"could not load your plan"}`, http.StatusBadGateway)
				return
			}
			locked := view.LockedCount
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(matchResponse{OK: true, CandidateID: candidateID,
				Matches: []matchResponseRow{}, LockedCount: &locked, SubscriptionRequired: true})
			return
		}

		res, err := svcPipeline.RunMatch(ctx, candidateID)
		if errors.Is(err, ErrNoEmbedding) {
			http.Error(w, `{"error":"embedding not available — upload CV first"}`, http.StatusNotFound)
			return
		}
		if err != nil {
			log.WithError(err).Error("match: RunMatch failed")
			http.Error(w, `{"error":"search failed"}`, http.StatusBadGateway)
			return
		}

		// Always collect matches for the dashboard / API response (capped).
		var caps *PersistCaps
		if deps.Entitlements != nil {
			ent := deps.Entitlements(ctx, candidateID)
			weekUsed := LoadWeekUsed(ctx, deps.WeekCount, candidateID)
			c := CapsFromEntitlements(ent, weekUsed, 0)
			caps = &c
		}
		if err := PersistMatchResult(ctx, deps.Persist, res, "http_match", caps); err != nil {
			log.WithError(err).Warn("match: persist candidate_matches failed")
		}

		// The free shortlist is read after the persist above, so this run's
		// matches rank in it.
		view, err := deps.FreeTier.View(ctx, candidateID, res.CandidateID)
		if err != nil {
			log.WithError(err).Error("match: free tier lookup failed")
			http.Error(w, `{"error":"could not load your plan"}`, http.StatusBadGateway)
			return
		}
		rows := make([]matchResponseRow, 0, len(res.Matches))
		eventRows := make([]eventsv1.MatchRow, 0, len(res.Matches))
		for _, h := range res.Matches {
			eventRows = append(eventRows, eventsv1.MatchRow{CanonicalID: h.CanonicalID, ApplyURL: h.ApplyURL, Score: h.Score})
			if !view.Paid {
				continue
			}
			score := h.Score
			rows = append(rows, matchResponseRow{CanonicalID: h.CanonicalID, Slug: h.Slug, Title: h.Title,
				Company: h.Company, Reasons: h.Reasons, Score: &score, ApplyURL: h.ApplyURL})
		}
		if !view.Paid {
			// The free tier shows its shortlist — the stored matches it
			// unlocks — not this run's hits filtered by it: a run whose hits
			// all rank below the shortlist would otherwise show nothing.
			for _, sr := range view.Rows {
				row := matchResponseRow{CanonicalID: sr.OpportunityID, Slug: sr.Slug, Title: sr.Title, Company: sr.Company}
				if view.ShowFitScore() {
					score := sr.Score
					row.Score = &score
				}
				if view.ShowDirectApply() {
					row.ApplyURL = sr.ApplyURL
				}
				rows = append(rows, row)
			}
		}
		resp := matchResponse{
			OK: true, CandidateID: res.CandidateID, MatchBatchID: res.MatchBatchID, Matches: rows,
		}
		if !view.Paid {
			locked := view.LockedCount
			resp.LockedCount = &locked
		}
		// Side effects are owned by the service, not the request: the
		// domain event goes to the durable events queue and the alert to
		// the outbox or the notification client (timeouts on the clients).
		dispatchMatchesReady(ctx, deps, res.CandidateID, res.MatchBatchID, eventRows, res.Matches)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// dispatchMatchesReady runs publishMatchesReady in Frame's worker pool on
// the service context, so neither a client disconnect nor the response
// waits on it. When the pool refuses the job (full or stopping) the side
// effects are dropped, logged and counted rather than run on the request:
// the event is a notification, and the next match run re-sends it.
func dispatchMatchesReady(ctx context.Context, deps MatchDeps, candidateID, batchID string,
	eventRows []eventsv1.MatchRow, hits []SearchHit,
) {
	if deps.Svc == nil || deps.ServiceCtx == nil {
		publishMatchesReady(ctx, deps, candidateID, batchID, eventRows, hits)
		return
	}
	job := workerpool.NewJob(func(jobCtx context.Context, _ workerpool.JobResultPipe[struct{}]) error {
		publishMatchesReady(jobCtx, deps, candidateID, batchID, eventRows, hits)
		return nil
	})
	if err := frame.SubmitJob(deps.ServiceCtx, deps.Svc, job); err != nil {
		telemetry.RecordMatchSideEffectsDropped()
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).
			Warn("match: worker pool refused matches-ready side effects; dropped")
	}
}

// publishMatchesReady emits MatchesReadyV1 and, when the candidate wants
// alerts, dispatches one. Best-effort: failures are logged.
func publishMatchesReady(ctx context.Context, deps MatchDeps, candidateID, batchID string,
	eventRows []eventsv1.MatchRow, hits []SearchHit,
) {
	if ctx.Err() != nil {
		return
	}
	log := util.Log(ctx).WithField("candidate_id", candidateID)
	if deps.Svc != nil {
		env := eventsv1.NewEnvelope(eventsv1.TopicCandidateMatchesReady, eventsv1.MatchesReadyV1{
			CandidateID: candidateID, MatchBatchID: batchID, Matches: eventRows,
		})
		if err := deps.Svc.EventsManager().Emit(ctx, eventsv1.TopicCandidateMatchesReady, env); err != nil {
			log.WithError(err).Debug("match: domain event emit failed")
		}
	}
	// The dispatcher decides by tier: a paid candidate's alert (only with
	// match_alerts on), a free one's delayed teaser.
	if deps.Alerts == nil {
		return
	}
	alert := alerts.Alert{CandidateID: candidateID, BatchID: batchID}
	for _, h := range hits {
		alert.Matches = append(alert.Matches, alerts.Match{
			CanonicalID: h.CanonicalID, Title: h.Title, Company: h.Company,
			ApplyURL: h.ApplyURL, Slug: h.Slug, Score: h.Score,
		})
	}
	if err := deps.Alerts.Send(ctx, alert); err != nil {
		log.WithError(err).Warn("match: match alert failed")
	}
}

// candidateIDFromAuth returns the candidate id if CandidateAuth has run.
func candidateIDFromAuth(ctx context.Context) (string, bool) {
	return httpmw.CandidateFromContextOptional(ctx)
}
