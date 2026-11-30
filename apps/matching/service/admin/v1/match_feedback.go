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
// ?days=180: newline-delimited JSON, one matching.FeedbackEvalCase per seeker
// who voted — seeker features (no personal details) plus listing ids and
// labels — for `make eval-matching` (EVAL_FEEDBACK_CASES).
//
// Privacy:
//   - The case id is an HMAC of the candidate id under the salt sent in the
//     X-Export-Salt header (never the query string, which access logs
//     keep); without one a random salt is used, so two exports cannot be
//     linked.
//   - small-group suppression: a case is written only when at least
//     matching.MinGroupSize exported seekers share its occupation and home
//     country (the features most likely to single someone out); smaller
//     groups are suppressed and counted in X-Export-Suppressed.
//
// Seekers without a usable profile are skipped.
func MatchFeedbackExportHandler(deps MatchFeedbackAdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		days, ok := windowDays(r, 180)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_days", "days must be 1..365")
			return
		}
		if r.URL.Query().Has("salt") {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "salt_in_query", "send the salt in the X-Export-Salt header, not the URL")
			return
		}
		salt := []byte(r.Header.Get("X-Export-Salt"))
		if len(salt) == 0 {
			salt = make([]byte, 32)
			if _, err := rand.Read(salt); err != nil {
				httpmw.ProblemJSON(w, http.StatusInternalServerError, "salt_failed", "could not create an export salt")
				return
			}
		}
		var all []matching.FeedbackEvalCase
		skipped := 0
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
				all = append(all, matching.FeedbackEvalCase{
					CaseID: EvalCaseID(salt, candidateID), Features: matching.EvalFeaturesOf(p), Labels: labels,
				})
				return nil
			})
		if err != nil {
			util.Log(ctx).WithError(err).Error("_admin/matches/feedback/export: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "export_failed", "could not export feedback")
			return
		}
		kept, suppressed := matching.SuppressSmallGroups(all, matching.MinGroupSize)
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="feedback-cases.jsonl"`)
		w.Header().Set("X-Export-Cases", strconv.Itoa(len(kept)))
		w.Header().Set("X-Export-Suppressed", strconv.Itoa(suppressed))
		enc := json.NewEncoder(w)
		for _, c := range kept {
			if err := enc.Encode(c); err != nil {
				util.Log(ctx).WithError(err).Warn("_admin/matches/feedback/export: write failed")
				return
			}
		}
		util.Log(ctx).WithField("cases", len(kept)).WithField("suppressed", suppressed).WithField("skipped", skipped).
			Info("_admin/matches/feedback/export: done")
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
// ?thin=3&min_seekers=5&limit=200: seekers with an empty or thin shortlist,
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
		// Groups smaller than matching.MinGroupSize are never reported.
		minSeekers, ok2 := intParam("min_seekers", matching.MinGroupSize, matching.MinGroupSize, 10000)
		limit, ok3 := intParam("limit", 200, 1, 2000)
		if !ok1 || !ok2 || !ok3 {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_params", "thin 1..50, min_seekers 5..10000, limit 1..2000")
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

// FeedbackSweepDeps bundles the feedback sweep's inputs.
type FeedbackSweepDeps struct {
	// ExpireAvoid clears lapsed location nudges and returns the seekers'
	// match keys (matching.FeedbackStore.ExpireAvoid).
	ExpireAvoid func(ctx context.Context, limit int) ([]string, error)
	// DirtyAvoid returns seekers whose nudge changed but whose matches do
	// not yet follow it (matching.FeedbackStore.DirtyAvoidKeys): a rematch
	// that failed. Nil skips the repair.
	DirtyAvoid func(ctx context.Context, settle time.Duration, limit int) ([]string, error)
	// Rematch matches one seeker again (me/v1 Deps.RematchAfterNudge).
	Rematch func(ctx context.Context, key string) error
	// ClearOldReasonText applies the reason-text retention
	// (matching.FeedbackStore.ClearOldReasonText).
	ClearOldReasonText func(ctx context.Context, limit int) (int, error)
	// Limit caps the seekers per step (default 500).
	Limit int
}

type feedbackSweepResp struct {
	Expired           int `json:"expired"`
	Repaired          int `json:"repaired"`
	Rematched         int `json:"rematched"`
	RematchFailed     int `json:"rematch_failed"`
	ReasonTextCleared int `json:"reason_text_cleared"`
}

// FeedbackSweepHandler serves POST /_admin/matches/feedback/sweep (Trustage,
// hourly; definitions/trustage/matches-feedback-sweep.json):
//
//   - location nudges whose votes have left the window are cleared and the
//     seekers matched again, so on-site roles the nudge kept out come back;
//   - seekers whose nudge changed but whose matches never followed (a
//     failed rematch: the profile stays marked until one succeeds) are
//     matched again;
//   - "other" reason text older than matching.ReasonTextRetention is
//     cleared (the vote stays). This runs first and does not depend on the
//     other steps.
//
// Every step runs even when another failed; any failure answers 502 (with
// the counts and the failed steps) so Trustage retries.
//
// A seeker whose rematch fails stays marked and is retried next hour.
func FeedbackSweepHandler(deps FeedbackSweepDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		limit := deps.Limit
		if limit <= 0 {
			limit = 500
		}
		var (
			resp   feedbackSweepResp
			failed []string
		)
		// The retention runs first and on its own: a large rematch backlog
		// or a failed nudge step never holds it back.
		if deps.ClearOldReasonText != nil {
			n, err := deps.ClearOldReasonText(ctx, limit)
			resp.ReasonTextCleared = n
			if err != nil {
				log.WithError(err).Error("_admin/matches/feedback/sweep: reason text retention failed")
				failed = append(failed, "reason_text")
			}
		}
		var keys []string
		if deps.ExpireAvoid != nil {
			expired, err := deps.ExpireAvoid(ctx, limit)
			if err != nil {
				log.WithError(err).Error("_admin/matches/feedback/sweep: expire nudges failed")
				failed = append(failed, "expire")
			}
			keys = expired
			resp.Expired = len(expired)
		}
		if deps.DirtyAvoid != nil {
			// Seekers whose nudge changed at least 10 minutes ago (a vote's
			// rematch runs on the worker pool within seconds) and whose
			// matches still do not follow it.
			dirty, err := deps.DirtyAvoid(ctx, 10*time.Minute, limit)
			if err != nil {
				log.WithError(err).Error("_admin/matches/feedback/sweep: dirty nudges lookup failed")
				failed = append(failed, "repair")
			}
			seen := map[string]bool{}
			for _, k := range keys {
				seen[k] = true
			}
			for _, k := range dirty {
				if !seen[k] {
					keys = append(keys, k)
					resp.Repaired++
				}
			}
		}
		for _, k := range keys {
			if ctx.Err() != nil || deps.Rematch == nil {
				break
			}
			if err := deps.Rematch(ctx, k); err != nil {
				log.WithError(err).WithField("candidate_id", k).Warn("_admin/matches/feedback/sweep: rematch failed")
				resp.RematchFailed++
				continue
			}
			resp.Rematched++
		}
		log = log.WithField("expired", resp.Expired).WithField("repaired", resp.Repaired).
			WithField("rematched", resp.Rematched).WithField("rematch_failed", resp.RematchFailed).
			WithField("reason_text_cleared", resp.ReasonTextCleared)
		if len(failed) > 0 {
			// The steps that could run did; the status lets Trustage retry.
			log.WithField("failed_steps", failed).Error("_admin/matches/feedback/sweep: incomplete")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(struct {
				feedbackSweepResp
				Failed []string `json:"failed"`
			}{resp, failed})
			return
		}
		log.Info("_admin/matches/feedback/sweep: done")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}
