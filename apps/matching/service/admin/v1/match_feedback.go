package v1

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// FeedbackAdminStore is the admin read surface of match feedback
// (*matching.FeedbackStore).
type FeedbackAdminStore interface {
	Metrics(ctx context.Context, since time.Time, shortlistFloor float64) (matching.FeedbackMetrics, error)
	ExportLabels(ctx context.Context, since time.Time, fn func(candidateID string, labels []matching.FeedbackLabel) error) error
}

// SeekerLoader loads a candidate's seeker profile (candidatestore.LoadSeekerProfile).
type SeekerLoader func(ctx context.Context, candidateID string) (*matching.SeekerProfile, error)

// MatchFeedbackAdminDeps bundles the admin feedback handlers' inputs.
type MatchFeedbackAdminDeps struct {
	Store FeedbackAdminStore
	// Seekers loads features for the eval export.
	Seekers SeekerLoader
	// ShortlistFloor is the floor a match must reach to be shown.
	ShortlistFloor float64
	Now            func() time.Time
}

func (d MatchFeedbackAdminDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// windowDays reads ?days= (1..365, default def).
func windowDays(r *http.Request, def int) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("days"))
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 365 {
		return 0, false
	}
	return n, true
}

// MatchFeedbackMetricsHandler serves GET /_admin/matches/feedback/metrics
// ?days=30: vote counts, the feedback rate (shortlist matches that got a
// vote) and the not-for-me rate by reason.
func MatchFeedbackMetricsHandler(deps MatchFeedbackAdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		days, ok := windowDays(r, 30)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_days", "days must be 1..365")
			return
		}
		m, err := deps.Store.Metrics(r.Context(), deps.now().Add(-time.Duration(days)*24*time.Hour), deps.ShortlistFloor)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/matches/feedback/metrics: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "metrics_failed", "could not compute feedback metrics")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m)
	}
}

// MatchFeedbackExportHandler serves GET /_admin/matches/feedback/export
// ?days=180[&salt=…]: newline-delimited JSON, one matching.FeedbackEvalCase
// per seeker who voted — seeker features (no personal details) plus listing
// ids and labels — for `make eval-matching` (EVAL_FEEDBACK_CASES). The case
// id is an HMAC of the candidate id under salt; without a salt a random one
// is used, so two exports cannot be linked. Seekers without a profile are
// skipped.
func MatchFeedbackExportHandler(deps MatchFeedbackAdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		days, ok := windowDays(r, 180)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_days", "days must be 1..365")
			return
		}
		salt := []byte(r.URL.Query().Get("salt"))
		if len(salt) == 0 {
			salt = make([]byte, 32)
			if _, err := rand.Read(salt); err != nil {
				httpmw.ProblemJSON(w, http.StatusInternalServerError, "salt_failed", "could not create an export salt")
				return
			}
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="feedback-cases.jsonl"`)
		enc := json.NewEncoder(w)
		cases, skipped := 0, 0
		err := deps.Store.ExportLabels(ctx, deps.now().Add(-time.Duration(days)*24*time.Hour),
			func(candidateID string, labels []matching.FeedbackLabel) error {
				p, err := deps.Seekers(ctx, candidateID)
				if err != nil {
					// One unreadable profile does not stop the export; the
					// log says why the case is missing.
					util.Log(ctx).WithError(err).Warn("_admin/matches/feedback/export: seeker profile unavailable; case skipped")
					skipped++
					return nil
				}
				if !p.Known() {
					skipped++
					return nil
				}
				cases++
				return enc.Encode(matching.FeedbackEvalCase{
					CaseID: EvalCaseID(salt, candidateID), Features: matching.EvalFeaturesOf(p), Labels: labels,
				})
			})
		log := util.Log(ctx).WithField("cases", cases).WithField("skipped", skipped)
		if err != nil {
			// Headers are gone once a line is written: the truncated body
			// is all the caller can get; the log says why.
			log.WithError(err).Error("_admin/matches/feedback/export: failed")
			if cases == 0 {
				httpmw.ProblemJSON(w, http.StatusBadGateway, "export_failed", "could not export feedback")
			}
			return
		}
		log.Info("_admin/matches/feedback/export: done")
	}
}

// EvalCaseID is the anonymous id of a seeker in an eval export.
func EvalCaseID(salt []byte, candidateID string) string {
	mac := hmac.New(sha256.New, salt)
	_, _ = mac.Write([]byte(candidateID))
	return "fb-" + hex.EncodeToString(mac.Sum(nil)[:8])
}

// SupplyGapLister computes the supply-gap report (matching.SupplyGaps).
type SupplyGapLister func(ctx context.Context, opt matching.SupplyGapOptions) ([]matching.SupplyGap, error)

// SupplyGapsDeps bundles the supply-gap handler's inputs.
type SupplyGapsDeps struct {
	Gaps SupplyGapLister
	// ShortlistFloor is the floor a match must reach to be shown.
	ShortlistFloor float64
}

type supplyGapsResp struct {
	Thin   int                  `json:"thin_below"`
	Floor  float64              `json:"floor"`
	Groups []matching.SupplyGap `json:"groups"`
}

// SupplyGapsHandler serves GET /_admin/matches/supply-gaps
// ?thin=3&min_seekers=1&limit=200: seekers with an empty or thin shortlist,
// grouped by occupation and country, worst first. Sourcing reads it to see
// where listings are missing. No seeker is named.
func SupplyGapsHandler(deps SupplyGapsDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		intParam := func(name string, def, lo, hi int) (int, bool) {
			raw := strings.TrimSpace(q.Get(name))
			if raw == "" {
				return def, true
			}
			n, err := strconv.Atoi(raw)
			if err != nil || n < lo || n > hi {
				return 0, false
			}
			return n, true
		}
		thin, ok1 := intParam("thin", 3, 1, 50)
		minSeekers, ok2 := intParam("min_seekers", 1, 1, 10000)
		limit, ok3 := intParam("limit", 200, 1, 2000)
		if !ok1 || !ok2 || !ok3 {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_params", "thin 1..50, min_seekers 1..10000, limit 1..2000")
			return
		}
		groups, err := deps.Gaps(r.Context(), matching.SupplyGapOptions{
			Floor: deps.ShortlistFloor, Thin: thin, MinSeekers: minSeekers, Limit: limit,
		})
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/matches/supply-gaps: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "supply_gaps_failed", "could not compute supply gaps")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(supplyGapsResp{Thin: thin, Floor: deps.ShortlistFloor, Groups: groups})
	}
}
