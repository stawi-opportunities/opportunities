package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rs/xid"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
	"github.com/stawi-opportunities/opportunities/pkg/profilecontacts"
)

// Deps bundles all dependencies injected into the handler set.
type Deps struct {
	DB               *sql.DB
	Matches          *matching.Store
	MatchEvents      *matching.EventLog
	Rules            *matching.RulesStore
	IndexStore       *matching.IndexStore
	KNN              *matching.KNN
	Reranker         matching.Reranker
	Weights          matching.Weights
	Debouncer        matching.Debouncer
	IdempotencyStore *applications.IdempotencyStore
	// DailyCap enforces plan daily generation limits during gap-fill.
	// Kept for other paths; refresh uses InvokeCounter instead.
	DailyCap matching.DailyCapQuery
	// InvokeCounter optional daily budget for user_refresh MatchInvoke.
	InvokeCounter matching.InvokeCounter
	// DefaultMinScore floors on-demand gap-fill when the index has no
	// per-candidate threshold (MATCHING_MIN_SCORE). 0 → 0.70.
	DefaultMinScore float64
	// AlertMinScore is the alert floor (MATCHING_ALERT_MIN_SCORE): a match at
	// or above it is "strong" in the match summary.
	AlertMinScore float64
	// Semantic-first reverse-KNN knobs (MATCHING_SEMANTIC_* / MATCHING_HARD_GEO).
	// Zero SemanticRecall / MaxDistance → package defaults (250 / 0.90).
	SemanticRecall int
	MaxDistance    float64
	HardCountries  bool
	// Contacts creates standalone ProfileService contacts for CV details.
	// Checkout/notify use only profile-attached identity contacts (not these).
	Contacts profilecontacts.Directory
	// Placement rebuilds persona + embedding when the match index has no vector
	// (CV upload may have completed structure but embed lagged/failed).
	Placement *placement.Service
	// Titles compares seeker and listing titles (occupation gate); nil
	// ranks by profile similarity alone.
	Titles matching.TitleSimilarity
	// FreeTier limits what an unpaid candidate sees of their matches (nil
	// fails closed: everyone gets the free tier).
	FreeTier *freetier.Gate
	// EmptyStates caches computed empty states (NewEmptyStateCache); nil
	// recomputes every time.
	EmptyStates *EmptyStateCache
	// Feedback reads and resets the location nudge (match feedback); nil
	// leaves /me/location-nudge unavailable (503).
	Feedback *matching.FeedbackStore
	// PhoneChannels is which phone channels can deliver; Settings shows the
	// others as coming soon (messages go to email meanwhile).
	PhoneChannels notify.PhoneChannels

	Now   func() time.Time
	NewID func() string
}

// effectiveMinScore returns a usable 0–1 threshold.
func effectiveMinScore(indexScore, defaultScore float64) float64 {
	if indexScore > 0 && indexScore <= 1 {
		return indexScore
	}
	if defaultScore > 0 && defaultScore <= 1 {
		return defaultScore
	}
	return 0.70
}

func (d *Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Deps) newID() string {
	if d.NewID != nil {
		return d.NewID()
	}
	return xid.New().String()
}

// ---- GET /api/me ----

type meResp struct {
	CandidateID      string `json:"candidate_id"`
	AutoApplyEnabled bool   `json:"autoapply_enabled"`
}

func meHandler(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		auto := false
		if d.Rules != nil {
			if rr, err := d.Rules.Get(r.Context(), cand); err == nil {
				auto = rr.Document.Autoapply.Enabled
			}
		}
		// Profile-level auto_apply (set on paid Pro/Managed activation)
		// is the entitlement gate; rules toggle is the user preference.
		if !auto && d.DB != nil {
			var profileAuto bool
			if err := d.DB.QueryRowContext(r.Context(),
				`SELECT COALESCE(auto_apply, false) FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, cand,
			).Scan(&profileAuto); err == nil {
				auto = profileAuto
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(meResp{CandidateID: cand, AutoApplyEnabled: auto})
	}
}

// ---- GET /api/me/matches ----

type matchResp struct {
	MatchID        string                   `json:"match_id"`
	OpportunityID  string                   `json:"opportunity_id"`
	ApplyURL       string                   `json:"apply_url,omitempty"`
	Status         string                   `json:"status"`
	Score          *float64                 `json:"score,omitempty"`
	RerankScore    *float64                 `json:"rerank_score,omitempty"`
	Reason         string                   `json:"reason,omitempty"`
	FitExplanation *matching.FitExplanation `json:"fit_explanation,omitempty"`
	ViewedAt       *time.Time               `json:"viewed_at,omitempty"`
	DismissedAt    *time.Time               `json:"dismissed_at,omitempty"`
	AppliedAt      *time.Time               `json:"applied_at,omitempty"`
	Metadata       map[string]any           `json:"metadata,omitempty"`
	CreatedAt      time.Time                `json:"created_at"`

	// Ended: the job has closed; there is nothing left to apply to.
	Ended bool `json:"ended,omitempty"`
}

// toMatchResp renders a match the view may see: without the fit score or
// the apply URL when the free tier withholds them, and without the apply URL
// once the job has ended. Every visible, open match carries a grounded
// reason (persisted fit.why/explanation, else the explicit fallback).
func toMatchResp(m matching.Match, view freetier.View) matchResp {
	out := matchResp{
		MatchID: m.MatchID, OpportunityID: m.OpportunityID,
		Status: string(m.Status), Ended: m.Ended,
		ViewedAt: m.ViewedAt, DismissedAt: m.DismissedAt, AppliedAt: m.AppliedAt,
		Metadata: m.Metadata, CreatedAt: m.CreatedAt,
	}
	if !m.Ended {
		why, exp := matching.FitFromMetadata(m.Metadata)
		out.FitExplanation = exp
		out.Reason = matching.MatchReason(why, exp)
	}
	if view.ShowFitScore() {
		score := m.Score
		out.Score, out.RerankScore = &score, m.RerankScore
	}
	if view.ShowDirectApply() && !m.Ended {
		out.ApplyURL = m.ApplyURL
	}
	return out
}

// matchView resolves what the authenticated candidate may see; on failure it
// writes the problem and returns false.
func matchView(w http.ResponseWriter, r *http.Request, d *Deps, cand string) (freetier.View, bool) {
	view, err := d.FreeTier.View(r.Context(), cand, cand)
	if err != nil {
		util.Log(r.Context()).WithError(err).WithField("candidate_id", cand).Error("me/matches: free tier lookup failed")
		httpmw.ProblemJSON(w, http.StatusBadGateway, "tier_lookup_failed", "could not load your plan")
		return freetier.View{}, false
	}
	return view, true
}

// loadVisibleMatch is loadOwnedMatch limited to the matches the view may
// see: a locked match answers like a missing one.
func loadVisibleMatch(ctx context.Context, d *Deps, view freetier.View, candidateID, matchID string) (*matching.Match, error) {
	m, err := loadOwnedMatch(ctx, d, candidateID, matchID)
	if err != nil {
		return nil, err
	}
	// A retired match answers like a missing one.
	if !view.Allows(m.OpportunityID) || m.Status == matching.StatusRetired {
		return nil, matching.ErrNotFound
	}
	return m, nil
}

func listMatches(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		view, ok := matchView(w, r, d, cand)
		if !ok {
			return
		}
		statuses := parseStatuses(r.URL.Query().Get("status"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		params := matching.ListByCandidateParams{
			CandidateID: cand,
			Statuses:    statuses,
			Cursor:      r.URL.Query().Get("cursor"),
			Limit:       limit,
		}
		if !view.Paid {
			// Only the unlocked matches are read, in one page: a cursor would
			// carry a score.
			params.OnlyOpportunities, params.Cursor, params.Limit = view.Unlocked(), "", 200
		}
		page, err := d.Matches.ListByCandidate(r.Context(), params)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		items := make([]matchResp, 0, len(page.Items))
		for _, m := range page.Items {
			if view.Allows(m.OpportunityID) {
				items = append(items, toMatchResp(m, view))
			}
		}
		body := map[string]any{"items": items, "next_cursor": page.NextCursor, "has_more": page.HasMore}
		if !view.Paid {
			body["next_cursor"], body["has_more"] = "", false
			body["locked_count"] = view.LockedCount
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
}

func parseStatuses(raw string) []matching.MatchStatus {
	if raw == "" {
		return nil
	}
	out := []matching.MatchStatus{}
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, matching.MatchStatus(s))
		}
	}
	return out
}

// ---- GET /api/me/matches/{match_id} ----

func getMatch(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		view, ok := matchView(w, r, d, cand)
		if !ok {
			return
		}
		id := r.PathValue("match_id")
		m, err := loadVisibleMatch(r.Context(), d, view, cand, id)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toMatchResp(*m, view))
	}
}

// loadOwnedMatch resolves the match by ID and verifies candidate
// ownership. Returns matching.ErrNotFound if the row doesn't exist or
// is owned by someone else.
func loadOwnedMatch(ctx context.Context, d *Deps, candidateID, matchID string) (*matching.Match, error) {
	row := d.DB.QueryRowContext(ctx, `
SELECT match_id, candidate_id, opportunity_id,
       COALESCE((SELECT o.apply_url FROM opportunities o WHERE o.canonical_id=candidate_matches.opportunity_id), ''),
       `+matching.ListingClosedSQL("candidate_matches.opportunity_id")+`,
       status, score, rerank_score,
       reranker_used, viewed_at, applied_at, dismissed_at,
       COALESCE(last_event_id,''), metadata, created_at, updated_at
FROM candidate_matches
WHERE match_id = $1 AND candidate_id = $2
`, matchID, candidateID)
	var (
		m         matching.Match
		status    string
		rerank    sql.NullFloat64
		viewedAt  sql.NullTime
		appliedAt sql.NullTime
		dismAt    sql.NullTime
		mdRaw     []byte
	)
	if err := row.Scan(&m.MatchID, &m.CandidateID, &m.OpportunityID, &m.ApplyURL, &m.Ended, &status,
		&m.Score, &rerank, &m.RerankerUsed,
		&viewedAt, &appliedAt, &dismAt, &m.LastEventID, &mdRaw,
		&m.CreatedAt, &m.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, matching.ErrNotFound
		}
		return nil, err
	}
	m.Status = matching.MatchStatus(status)
	if rerank.Valid {
		v := rerank.Float64
		m.RerankScore = &v
	}
	if viewedAt.Valid {
		t := viewedAt.Time
		m.ViewedAt = &t
	}
	if appliedAt.Valid {
		t := appliedAt.Time
		m.AppliedAt = &t
	}
	if dismAt.Valid {
		t := dismAt.Time
		m.DismissedAt = &t
	}
	if len(mdRaw) > 0 {
		_ = json.Unmarshal(mdRaw, &m.Metadata)
	}
	return &m, nil
}

// ---- POST /api/me/matches/{match_id}/dismiss ----

// DismissMatchHandler is the exported form used for the gateway-visible
// /me/matches/{match_id}/dismiss alias in main.
func DismissMatchHandler(d *Deps) http.HandlerFunc {
	return dismissMatch(d)
}

func dismissMatch(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		view, ok := matchView(w, r, d, cand)
		if !ok {
			return
		}
		id := r.PathValue("match_id")
		m, err := loadVisibleMatch(r.Context(), d, view, cand, id)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		// Idempotent: if already dismissed, return the row unchanged.
		if m.Status == matching.StatusDismissed {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toMatchResp(*m, view))
			return
		}
		_, err = d.DB.ExecContext(r.Context(),
			`UPDATE candidate_matches
			    SET status = 'dismissed', dismissed_at = now(), updated_at = now()
			  WHERE match_id = $1 AND candidate_id = $2`, id, cand)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		rel := d.Matches
		if rel == nil {
			rel = matching.NewStore(d.DB)
		}
		if err := rel.ReleasePendingForOpportunity(r.Context(), cand, m.OpportunityID, matching.RecommendationReleased, "dismissed"); err != nil {
			util.Log(r.Context()).WithError(err).WithField("candidate_id", cand).
				Warn("me/matches: release pending recommendation failed")
		}
		evtID := d.newID()
		_ = d.MatchEvents.WriteMatchEvent(r.Context(), matching.MatchEvent{
			EventID:       evtID,
			OccurredAt:    d.now(),
			CandidateID:   cand,
			OpportunityID: m.OpportunityID,
			Kind:          matching.EventKindDismissed,
			Path:          matching.PathCandidateChange,
			Score:         m.Score,
			Data:          map[string]any{"match_id": id, "source": "user"},
		})
		// Re-read so the response reflects the new state.
		m2, err := loadOwnedMatch(r.Context(), d, cand, id)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toMatchResp(*m2, view))
	}
}

// ---- POST /api/me/matches/{match_id}/view ----

func viewMatch(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		view, ok := matchView(w, r, d, cand)
		if !ok {
			return
		}
		id := r.PathValue("match_id")
		m, err := loadVisibleMatch(r.Context(), d, view, cand, id)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		_, _ = d.DB.ExecContext(r.Context(),
			`UPDATE candidate_matches
			    SET viewed_at = COALESCE(viewed_at, now()), updated_at = now()
			  WHERE match_id = $1 AND candidate_id = $2 AND status <> 'retired'`, id, cand)
		// engagement_events beacon
		evtID := d.newID()
		_, _ = d.DB.ExecContext(r.Context(), `
INSERT INTO engagement_events (event_id, occurred_at, candidate_id, opportunity_id, kind, source, data)
VALUES ($1, now(), $2, $3, 'view', 'extension', $4::jsonb)
ON CONFLICT (event_id, occurred_at) DO NOTHING
`, evtID, cand, m.OpportunityID, []byte(`{"match_id":"`+id+`"}`))
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---- GET /api/me/rules ----

func getRules(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		rr, err := d.Rules.Get(r.Context(), cand)
		if err != nil {
			if errors.Is(err, matching.ErrNotFound) {
				// Default rules until the candidate explicitly PUTs.
				def := applications.DefaultRules()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(def)
				return
			}
			ProblemFromError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rr.Document)
	}
}

// ---- PUT /api/me/rules ----

func putRules(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		const maxBodyBytes = 64 * 1024
		data, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "bad_input", "unreadable body")
			return
		}
		if int64(len(data)) > maxBodyBytes {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "bad_input", "body too large")
			return
		}
		rules, err := applications.ParseRules(data)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_rules", err.Error())
			return
		}
		// Auto-apply requires a paid Pro/Managed entitlement on the profile.
		if rules.Autoapply.Enabled && d.DB != nil {
			var autoOK bool
			_ = d.DB.QueryRowContext(r.Context(),
				`SELECT COALESCE(auto_apply, false) FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, cand,
			).Scan(&autoOK)
			if !autoOK {
				httpmw.ProblemJSON(w, http.StatusPaymentRequired, "autoapply_not_entitled",
					"auto-apply requires a Pro or Managed subscription")
				return
			}
		}
		rr, err := d.Rules.Upsert(r.Context(), cand, rules)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		// Best-effort Path C trigger, for subscribers only: free seekers get
		// no automatic matching (owner decision 2026-12-09). Errors logged
		// but not propagated — the rules write succeeded and the change is
		// committed. A failed tier lookup skips the rematch.
		paid, perr := d.FreeTier.Paid(r.Context(), cand)
		if perr != nil {
			util.Log(r.Context()).WithError(perr).Warn("rules: tier lookup failed; no rematch")
		}
		if perr == nil && paid && d.IndexStore != nil && d.Debouncer != nil && d.KNN != nil {
			if idx, ierr := d.IndexStore.Get(r.Context(), cand); ierr == nil {
				seeker, embedding := seekerForRefresh(r.Context(), d, idx.Embedding, cand)
				_, _ = matching.RunCandidateChange(r.Context(), matching.CandidateChange{
					CandidateID:    cand,
					Embedding:      embedding,
					Seeker:         seeker,
					Countries:      idx.Countries,
					Kinds:          idx.Kinds,
					SalaryFloorUSD: idx.SalaryFloorUSD,
					MinScore:       rules.MinScore,
					TriggeredBy:    "rules_changed",
				}, matching.CandidateChangeDeps{
					Debouncer: d.Debouncer,
					GapFill: matching.GapFillDeps{
						KNN: d.KNN, Store: d.Matches, EventLog: d.MatchEvents,
						Reranker: d.Reranker, Weights: d.Weights, Titles: d.Titles,
					},
				})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rr.Document)
	}
}

// ---- POST /api/me/matches/refresh (and /me/matches/refresh) ----
// On-demand gap-fill for a paid active candidate so the dashboard can
// collect matches immediately after payment / CV upload without waiting
// for the Monday Trustage digest.

// RefreshMatchesHandler is the exported form used for the gateway-visible
// /me/matches/refresh alias in main.
func RefreshMatchesHandler(d *Deps) http.HandlerFunc {
	return refreshMatches(d)
}

func refreshMatches(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		// JWT sub is platform profile_id. Match index / matches may be keyed
		// by product candidate id or profile_id (legacy dual-key era).
		profileID := httpmw.ProfileIDFromContext(ctx)
		if d.DB == nil || d.IndexStore == nil || d.KNN == nil || d.Matches == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "matching_unavailable", "match pipeline not configured")
			return
		}

		matchKey, sub, planID, err := resolveMatchIdentity(ctx, d.DB, profileID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "profile not found")
				return
			}
			ProblemFromError(w, err)
			return
		}
		paid, err := d.FreeTier.Paid(ctx, profileID)
		if err != nil {
			util.Log(ctx).WithError(err).Error("matches/refresh: tier lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "tier_lookup_failed", "could not load your plan")
			return
		}

		idx, err := loadMatchIndex(ctx, d.IndexStore, profileID, matchKey)
		if err != nil && !errors.Is(err, matching.ErrNotFound) {
			ProblemFromError(w, err)
			return
		}
		if idx == nil || len(idx.Embedding) == 0 {
			// Build embedding now from stored CV/placement — do not 409 if we
			// have material. Async embed after upload can lag or fail quietly.
			built, bErr := ensureMatchEmbedding(ctx, d, profileID, matchKey)
			if built != nil && len(built.Embedding) > 0 {
				idx = built
			} else if bErr != nil {
				// Surface real failures — never collapse system errors into no_embedding.
				util.Log(ctx).WithError(bErr).WithField("profile_id", profileID).
					WithField("match_key", matchKey).
					Warn("matches/refresh: ensure embedding failed")
				if errors.Is(bErr, errNoMatchMaterial) {
					httpmw.ProblemJSON(w, http.StatusConflict, "no_embedding",
						noMatchMaterialDetail)
					return
				}
				httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "embedding_unavailable",
					"could not build match embedding from your CV right now — try again in a moment")
				return
			}
		}
		if idx == nil || len(idx.Embedding) == 0 {
			httpmw.ProblemJSON(w, http.StatusConflict, "no_embedding",
				noMatchMaterialDetail)
			return
		}
		if !paid {
			// Free seekers get no automatic matching (owner decision
			// 2026-12-09): they search jobs themselves. The match vector is
			// kept current above (new listings are still matched to it in the
			// background, for the single delayed teaser), but nothing is
			// matched on request.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                    true,
				"matches_written":       0,
				"subscription_required": true,
			})
			return
		}
		// Prefer the index's stored candidate key for match writes.
		gapKey := strings.TrimSpace(idx.CandidateID)
		if gapKey == "" {
			gapKey = matchKey
		}

		ent := billing.EntitlementsForProfile(sub, planID)
		since := time.Now().UTC().Add(-30 * 24 * time.Hour)
		minScore := effectiveMinScore(idx.MinScore, d.DefaultMinScore)
		if minScore < 0.70 && d.DefaultMinScore >= 0.70 {
			minScore = d.DefaultMinScore
		}

		seeker, embedding := seekerForRefresh(ctx, d, idx.Embedding, profileID, matchKey)
		res, runErr := matching.MatchInvoke(ctx, matching.InvokeInput{
			CandidateID:    gapKey,
			Embedding:      embedding,
			Seeker:         seeker,
			Countries:      idx.Countries,
			Kinds:          idx.Kinds,
			SalaryFloorUSD: idx.SalaryFloorUSD,
			Since:          since,
			MinScore:       minScore,
			Reason:         matching.InvokeUserRefresh,
			InvokeLimit:    ent.InvokeDailyLimit,
			SemanticRecall: d.SemanticRecall,
			MaxDistance:    d.MaxDistance,
			HardCountries:  d.HardCountries,
		}, matching.InvokeDeps{
			GapFill: matching.GapFillDeps{
				KNN:      d.KNN,
				Store:    d.Matches,
				EventLog: d.MatchEvents,
				Reranker: d.Reranker,
				Weights:  d.Weights,
				Titles:   d.Titles,
			},
			Invokes: d.InvokeCounter,
		})
		if runErr != nil {
			ProblemFromError(w, runErr)
			return
		}
		if res.MatchesWritten > 0 {
			d.settleFirstMatch(ctx, matchKey)
		}
		written, above := res.MatchesWritten, res.ScoredAboveMin
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                    true,
			"matches_written":       written,
			"opps_scanned":          res.OppsScanned,
			"scored_above_min":      above,
			"run_id":                res.RunID,
			"min_score":             minScore,
			"reason":                res.Reason,
			"invoke_limit":          ent.InvokeDailyLimit,
			"subscription_required": false,
		})
	}
}

// seekerForRefresh ranks a refresh with the current seeker profile
// (candidatestore.SeekerForMatch).
func seekerForRefresh(ctx context.Context, d *Deps, stored []float32, keys ...string) (*matching.SeekerProfile, []float32) {
	var emb candidatestore.Embedder
	if d.Placement != nil && d.Placement.Embedder != nil {
		emb = d.Placement.Embedder
	}
	return candidatestore.SeekerForMatch(ctx, d.DB, emb, stored, uniqueNonEmpty(keys...)...)
}

// resolveMatchIdentity maps the JWT sub (profile_id) to the job-seeker's
// match key and subscription. Same rule as the repository resolver behind
// the /billing and /me/subscription handlers: profile_id first, then a
// legacy row whose id is the profile id; the match key is
// domain.MatchKeyFor — the profile_id matches and the index are stored
// under, never the product-local id.
func resolveMatchIdentity(ctx context.Context, db *sql.DB, profileID string) (matchKey, sub, planID string, err error) {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return "", "", "", sql.ErrNoRows
	}
	var id, pid string
	err = db.QueryRowContext(ctx, `
SELECT id, COALESCE(profile_id,''), COALESCE(subscription,''), COALESCE(plan_id,'')
  FROM candidate_profiles
 WHERE `+domain.CandidateKeyWhere+`
 `+domain.CandidateKeyPick, profileID).Scan(&id, &pid, &sub, &planID)
	if err != nil {
		return "", "", "", err
	}
	return domain.MatchKeyFor(id, pid), sub, planID, nil
}

// loadMatchIndex tries profile_id then candidate id (dual-key safety).
func loadMatchIndex(ctx context.Context, store *matching.IndexStore, profileID, candidateID string) (*matching.CandidateIndex, error) {
	if store == nil {
		return nil, matching.ErrNotFound
	}
	seen := map[string]struct{}{}
	for _, key := range []string{candidateID, profileID} {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		idx, err := store.Get(ctx, key)
		if err == nil && idx != nil && len(idx.Embedding) > 0 {
			return idx, nil
		}
		if err != nil && !errors.Is(err, matching.ErrNotFound) {
			return nil, err
		}
		// Keep a non-empty row without embedding in case ensure fails later.
		if err == nil && idx != nil {
			return idx, nil
		}
	}
	return nil, matching.ErrNotFound
}

// errNoMatchMaterial means the profile has no CV/role text to embed (user action).
var errNoMatchMaterial = errors.New("no CV or target role to embed")

// noMatchMaterialDetail is the 409 no_embedding detail: a job title alone is
// enough to match on (ensureMatchEmbedding), so a CV is one way, not the way.
const noMatchMaterialDetail = "tell us the job you want (for example Cook, Driver or Security Guard) under Dashboard → CV and preferences, or add a CV, then try again"

// ReembedCandidate rebuilds a candidate's placement persona and match
// vector from the seeker's own stored data, even when a vector exists. It
// backs the placement re-embed outbox.
//
// It never feeds generated text back in as a CV: qualifications come only
// from real CV text (never the persona summary or the no-CV placeholder),
// and preferences from the onboarding draft and profile columns. With
// neither a CV nor a target role there is nothing to embed: the candidate's
// match-index row is removed, so a vector built from text that is gone stops
// matching, and placement.ErrNothingToEmbed is returned.
func ReembedCandidate(ctx context.Context, d *Deps, candidateID string) error {
	if d == nil || d.Placement == nil {
		return errors.New("matching: placement service not configured")
	}
	fields, err := loadPlacementFieldsForReembed(ctx, d, candidateID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(fields.ExtraInfo) == "" && strings.TrimSpace(fields.TargetJobTitle) == "" {
		if d.DB != nil {
			if _, dErr := d.DB.ExecContext(ctx,
				`DELETE FROM candidate_match_indexes WHERE candidate_id = $1`, candidateID); dErr != nil {
				return fmt.Errorf("matching: clear stale vector %s: %w", candidateID, dErr)
			}
		}
		return placement.ErrNothingToEmbed
	}
	if _, err := d.Placement.Rebuild(ctx, placement.RebuildInput{
		CandidateID: candidateID,
		Fields:      fields,
		StrictEmbed: true,
	}); err != nil {
		return fmt.Errorf("matching: re-embed %s: %w", candidateID, err)
	}
	return nil
}

// draftFields mirrors the onboarding draft's chat fields (JSON names).
type draftFields struct {
	TargetJobTitle     string   `json:"target_job_title"`
	ExperienceLevel    string   `json:"experience_level"`
	JobSearchStatus    string   `json:"job_search_status"`
	SalaryMin          *float64 `json:"salary_min"`
	SalaryMax          *float64 `json:"salary_max"`
	SalaryExpectation  string   `json:"salary_expectation"`
	Currency           string   `json:"currency"`
	PreferredRegions   []string `json:"preferred_regions"`
	PreferredCountries []string `json:"preferred_countries"`
	PreferredTimezones []string `json:"preferred_timezones"`
	PreferredLanguages []string `json:"preferred_languages"`
	JobTypes           []string `json:"job_types"`
	WorkModes          []string `json:"work_modes"`
	Country            string   `json:"country"`
	LinkedIn           string   `json:"linkedin"`
	ExtraInfo          string   `json:"extra_info"`
}

// loadPlacementFieldsForReembed gathers the seeker's own data: CV text from
// placement qualifications or the draft (only when it reads as a CV), then
// preferences from the draft, then profile columns for what is still empty.
func loadPlacementFieldsForReembed(ctx context.Context, d *Deps, candidateID string) (placement.Fields, error) {
	var f placement.Fields
	if d.Placement.Store != nil {
		doc, err := d.Placement.Store.Get(ctx, candidateID)
		if err != nil {
			return f, fmt.Errorf("matching: load placement %s: %w", candidateID, err)
		}
		if doc != nil {
			q := strings.TrimSpace(strings.TrimPrefix(doc.QualificationsText, "## Qualifications"))
			if placement.LooksLikeCV(q) {
				f.ExtraInfo = q
			}
		}
	}
	if d.DB == nil {
		return f, nil
	}
	var raw []byte
	err := d.DB.QueryRowContext(ctx, `SELECT onboarding_draft->'fields' FROM candidate_profiles
		WHERE id = $1 OR profile_id = $1 LIMIT 1`, candidateID).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("matching: load draft %s: %w", candidateID, err)
	}
	var df draftFields
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &df)
	}
	if f.ExtraInfo == "" && placement.LooksLikeCV(df.ExtraInfo) {
		f.ExtraInfo = strings.TrimSpace(df.ExtraInfo)
	}
	f.TargetJobTitle, f.ExperienceLevel, f.JobSearchStatus = df.TargetJobTitle, df.ExperienceLevel, df.JobSearchStatus
	f.SalaryMin, f.SalaryMax, f.SalaryExpectation, f.Currency = df.SalaryMin, df.SalaryMax, df.SalaryExpectation, df.Currency
	f.PreferredRegions, f.PreferredCountries = df.PreferredRegions, df.PreferredCountries
	f.PreferredTimezones, f.PreferredLanguages = df.PreferredTimezones, df.PreferredLanguages
	f.JobTypes, f.WorkModes, f.Country, f.LinkedIn = df.JobTypes, df.WorkModes, df.Country, df.LinkedIn

	pf, _, err := candidatestore.GetProfileFields(ctx, d.DB, candidateID)
	if err != nil && !errors.Is(err, candidatestore.ErrProfileNotFound) {
		return f, fmt.Errorf("matching: load profile %s: %w", candidateID, err)
	}
	seeker := &candidatestore.ProfileFields{}
	if pf != nil {
		cp := *pf
		seeker = &cp
		if f.TargetJobTitle == "" {
			f.TargetJobTitle = firstNonEmpty(pf.TargetJobTitle, pf.CurrentTitle)
		}
		if f.ExperienceLevel == "" {
			f.ExperienceLevel = firstNonEmpty(pf.ExperienceLevel, pf.Seniority)
		}
		if len(f.PreferredCountries) == 0 {
			f.PreferredCountries = append([]string(nil), pf.Countries...)
		}
		if len(f.PreferredRegions) == 0 {
			f.PreferredRegions = append([]string(nil), pf.Regions...)
		}
	}
	// The vector is the seeker match query (#268), the same embedding upload
	// and refresh write; the draft fills what the profile columns lack.
	if seeker.TargetJobTitle == "" {
		seeker.TargetJobTitle = f.TargetJobTitle
	}
	if seeker.ExperienceLevel == "" {
		seeker.ExperienceLevel = f.ExperienceLevel
	}
	if len(seeker.Countries) == 0 {
		seeker.Countries = append([]string(nil), f.PreferredCountries...)
	}
	f.MatchQuery = candidatestore.SeekerProfileFromFields(seeker).QueryText()
	return f, nil
}

// ensureMatchEmbedding rebuilds placement persona + vector when missing.
// Uses CV/placement text already on the profile.
// Returns errNoMatchMaterial when the user has nothing to embed; other errors
// are system failures (embedder down, placement misconfigured, index write).
func ensureMatchEmbedding(ctx context.Context, d *Deps, profileID, matchKey string) (*matching.CandidateIndex, error) {
	if d == nil {
		return nil, errors.New("matching deps not configured")
	}
	fields, err := loadPlacementFieldsForMatch(ctx, d, profileID, matchKey)
	if err != nil {
		return nil, err
	}
	// Need at least CV corpus or a target role to embed. Checked before the
	// placement dependency: a user with nothing to embed must be told to
	// upload a CV (409) even while the embedder is unavailable.
	if strings.TrimSpace(fields.ExtraInfo) == "" && strings.TrimSpace(fields.TargetJobTitle) == "" {
		return nil, errNoMatchMaterial
	}
	if d.Placement == nil {
		return nil, errors.New("placement service not configured")
	}
	// Rebuild under both keys when they differ so subsequent lookups hit.
	// StrictEmbed surfaces embedder/index failures instead of soft-failing.
	keys := uniqueNonEmpty(matchKey, profileID)
	for _, key := range keys {
		if _, rErr := d.Placement.Rebuild(ctx, placement.RebuildInput{
			CandidateID: key,
			Fields:      fields,
			StrictEmbed: true,
		}); rErr != nil {
			return nil, rErr
		}
	}
	idx, lErr := loadMatchIndex(ctx, d.IndexStore, profileID, matchKey)
	if lErr != nil && !errors.Is(lErr, matching.ErrNotFound) {
		return nil, lErr
	}
	if idx == nil || len(idx.Embedding) == 0 {
		return nil, errors.New("embedding missing after strict rebuild")
	}
	return idx, nil
}

func loadPlacementFieldsForMatch(ctx context.Context, d *Deps, profileID, matchKey string) (placement.Fields, error) {
	var f placement.Fields
	// Prefer stored placement qualifications (full CV corpus).
	if d.Placement != nil && d.Placement.Store != nil {
		for _, key := range uniqueNonEmpty(matchKey, profileID) {
			doc, err := d.Placement.Store.Get(ctx, key)
			if err != nil || doc == nil {
				continue
			}
			q := strings.TrimSpace(strings.TrimPrefix(doc.QualificationsText, "## Qualifications"))
			q = strings.TrimSpace(q)
			// Never the persona summary or the no-CV placeholder: fed back
			// as ExtraInfo they would be stored as the seeker's CV.
			if q != "" && !placement.IsGeneratedText(q) {
				f.ExtraInfo = q
			}
			if f.ExtraInfo != "" {
				break
			}
		}
	}
	// Overlay structured profile-fields (role, countries, skills as ExtraInfo fallback).
	if d.DB != nil {
		for _, key := range uniqueNonEmpty(matchKey, profileID) {
			pf, _, err := candidatestore.GetProfileFields(ctx, d.DB, key)
			if err != nil || pf == nil {
				continue
			}
			if f.TargetJobTitle == "" {
				f.TargetJobTitle = firstNonEmpty(pf.TargetJobTitle, pf.CurrentTitle)
			}
			if f.ExperienceLevel == "" {
				f.ExperienceLevel = firstNonEmpty(pf.ExperienceLevel, pf.Seniority)
			}
			if len(f.PreferredCountries) == 0 {
				f.PreferredCountries = append([]string(nil), pf.Countries...)
			}
			if len(f.PreferredRegions) == 0 {
				f.PreferredRegions = append([]string(nil), pf.Regions...)
			}
			if len(f.JobTypes) == 0 && len(pf.PreferredRoles) > 0 {
				f.JobTypes = append([]string(nil), pf.PreferredRoles...)
			}
			f.MatchQuery = candidatestore.SeekerProfileFromFields(pf).QueryText()
			if f.ExtraInfo == "" {
				// Synthesize a short corpus from skills/title when no CV text.
				var parts []string
				if t := firstNonEmpty(pf.CurrentTitle, pf.TargetJobTitle); t != "" {
					parts = append(parts, t)
				}
				if len(pf.StrongSkills) > 0 {
					parts = append(parts, "skills: "+strings.Join(pf.StrongSkills, ", "))
				} else if len(pf.Skills) > 0 {
					parts = append(parts, "skills: "+strings.Join(pf.Skills, ", "))
				}
				if b := strings.TrimSpace(pf.Bio); b != "" {
					parts = append(parts, b)
				}
				if len(parts) > 0 {
					f.ExtraInfo = strings.Join(parts, ". ")
				}
			}
			break
		}
	}
	return f, nil
}

func uniqueNonEmpty(vals ...string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// ---- GET/PUT /api/me/notifications (and /me/notifications) ----

type notificationPrefsResp struct {
	EmailDigest string `json:"email_digest"`
	// MatchAlerts is the setting in effect (domain.MatchAlertsOn): on for a
	// subscriber until they turn it off.
	MatchAlerts     bool `json:"match_alerts"`
	WeeklySummary   bool `json:"weekly_summary"`
	MarketingEmails bool `json:"marketing_emails"`
	// WhatsApp and SMS are the "messages on your phone" channels.
	// ChannelsChosen is false until the seeker sets them; until then they
	// report what happens today (messageChannels).
	WhatsApp       bool `json:"whatsapp"`
	SMS            bool `json:"sms"`
	ChannelsChosen bool `json:"channels_chosen"`
	// WhatsAppAvailable / SMSAvailable are false while the channel cannot
	// deliver: Settings shows it as coming soon and messages go to email.
	WhatsAppAvailable bool `json:"whatsapp_available"`
	SMSAvailable      bool `json:"sms_available"`
}

// notificationPrefsReq is the PUT body. WhatsApp and SMS are sent together
// or not at all: a client that omits both leaves the choice as it is.
type notificationPrefsReq struct {
	EmailDigest string `json:"email_digest"`
	// MatchAlerts left out keeps the setting as it is.
	MatchAlerts     *bool `json:"match_alerts"`
	WeeklySummary   bool  `json:"weekly_summary"`
	MarketingEmails bool  `json:"marketing_emails"`
	WhatsApp        *bool `json:"whatsapp"`
	SMS             *bool `json:"sms"`
}

// messageChannels is what the seeker's phone messages do: their choice once
// made, otherwise service-notification's default (WhatsApp, then SMS when
// WhatsApp cannot be used), or WhatsApp only for an onboarding WhatsApp
// opt-in (notify.DecideRoute).
func messageChannels(chosen, whatsapp, sms bool) (bool, bool) {
	if chosen {
		return whatsapp, sms
	}
	return true, !whatsapp
}

// defaultNotificationPrefs is a new account's settings (not subscribed, so
// match alerts are off: domain.MatchAlertsOn).
func defaultNotificationPrefs(live notify.PhoneChannels) notificationPrefsResp {
	wa, sms := messageChannels(false, false, false)
	return notificationPrefsResp{
		EmailDigest: matching.DigestWeekly, MatchAlerts: false, WeeklySummary: true,
		WhatsApp: wa, SMS: sms,
		WhatsAppAvailable: live.WhatsApp, SMSAvailable: live.SMS,
	}
}

// NotificationsHandler serves GET+PUT for gateway-visible /me/notifications.
func NotificationsHandler(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			getNotifications(d)(w, r)
		case http.MethodPut:
			putNotifications(d)(w, r)
		default:
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PUT")
		}
	}
}

func getNotifications(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		if d.DB == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		var (
			digest         string
			matchAl        bool
			weekly         bool
			market         bool
			whatsapp, sms  bool
			channelsChosen bool
		)
		err := d.DB.QueryRowContext(r.Context(), `
SELECT COALESCE(email_digest, 'weekly'),
       `+domain.MatchAlertsOnSQL+`,
       COALESCE(weekly_summary, true),
       COALESCE(marketing_emails, false),
       COALESCE(comm_whatsapp, false),
       COALESCE(comm_sms, false),
       message_channels_chosen_at IS NOT NULL
FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, cand).
			Scan(&digest, &matchAl, &weekly, &market, &whatsapp, &sms, &channelsChosen)
		if errors.Is(err, sql.ErrNoRows) {
			// New account defaults — still return a valid prefs object.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(defaultNotificationPrefs(d.PhoneChannels))
			return
		}
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		whatsapp, sms = messageChannels(channelsChosen, whatsapp, sms)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(notificationPrefsResp{
			EmailDigest:     matching.NormalizeDigestCadence(digest),
			MatchAlerts:     matchAl,
			WeeklySummary:   weekly,
			MarketingEmails: market,
			WhatsApp:        whatsapp,
			SMS:             sms,
			ChannelsChosen:  channelsChosen,

			WhatsAppAvailable: d.PhoneChannels.WhatsApp,
			SMSAvailable:      d.PhoneChannels.SMS,
		})
	}
}

func putNotifications(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		if d.DB == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		var body notificationPrefsReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "invalid notification preferences body")
			return
		}
		if (body.WhatsApp == nil) != (body.SMS == nil) {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_channels", "send whatsapp and sms together")
			return
		}
		digest := matching.NormalizeDigestCadence(body.EmailDigest)
		setChannels := body.WhatsApp != nil
		var whatsapp, sms bool
		if setChannels {
			whatsapp, sms = *body.WhatsApp, *body.SMS
		}
		var (
			outWA, outSMS, chosen, matchAlerts bool
		)
		// match_alerts is recorded as the seeker's choice only when it is
		// sent and differs from the setting in effect, or they chose before.
		// The page sends it only when the seeker flips the switch; an older
		// client sends the value it shows, so saving the other settings must
		// not turn a subscriber's default into a choice (nor a free seeker's
		// off into one that outlives a subscription).
		setAlerts := body.MatchAlerts != nil
		var alertsOn bool
		if setAlerts {
			alertsOn = *body.MatchAlerts
		}
		alertsChoice := `($9 AND (match_alerts_chosen_at IS NOT NULL OR $3 <> ` + domain.MatchAlertsOnSQL + `))`
		err := d.DB.QueryRowContext(r.Context(), `
UPDATE candidate_profiles SET
  email_digest = $2,
  match_alerts = CASE WHEN `+alertsChoice+` THEN $3 ELSE match_alerts END,
  match_alerts_chosen_at = CASE WHEN `+alertsChoice+` THEN NOW() ELSE match_alerts_chosen_at END,
  weekly_summary = $4,
  marketing_emails = $5,
  comm_whatsapp = CASE WHEN $6 THEN $7 ELSE comm_whatsapp END,
  comm_sms = CASE WHEN $6 THEN $8 ELSE comm_sms END,
  message_channels_chosen_at = CASE WHEN $6 THEN NOW() ELSE message_channels_chosen_at END,
  updated_at = NOW()
WHERE `+domain.CandidateKeyWhere+`
RETURNING comm_whatsapp, comm_sms, message_channels_chosen_at IS NOT NULL, `+domain.MatchAlertsOnSQL,
			cand, digest, alertsOn, body.WeeklySummary, body.MarketingEmails, setChannels, whatsapp, sms, setAlerts).
			Scan(&outWA, &outSMS, &chosen, &matchAlerts)
		if errors.Is(err, sql.ErrNoRows) {
			httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "profile not found")
			return
		}
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		outWA, outSMS = messageChannels(chosen, outWA, outSMS)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":               true,
			"email_digest":     digest,
			"match_alerts":     matchAlerts,
			"weekly_summary":   body.WeeklySummary,
			"marketing_emails": body.MarketingEmails,
			"whatsapp":         outWA,
			"sms":              outSMS,
			"channels_chosen":  chosen,

			"whatsapp_available": d.PhoneChannels.WhatsApp,
			"sms_available":      d.PhoneChannels.SMS,
		})
	}
}

// ---- GET+PUT /api/me/profile-fields ----

// ProfileFieldsHandler serves gateway-visible /me/profile-fields (GET+PUT).
func ProfileFieldsHandler(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			profileFields(d)(w, r)
		case http.MethodPut:
			putProfileFields(d)(w, r)
		default:
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PUT")
		}
	}
}

func profileFields(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		if d.DB == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		pf, etag, err := candidatestore.GetProfileFields(r.Context(), d.DB, cand)
		if errors.Is(err, candidatestore.ErrProfileNotFound) {
			// A new seeker: nothing saved yet, which is not an error.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(candidatestore.ProfileFields{CandidateID: cand})
			return
		}
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		if inm := r.Header.Get("If-None-Match"); inm != "" && inm == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		// Resolve contact objects from stored ids (no plaintext on the row).
		out := map[string]any{}
		b, _ := json.Marshal(pf)
		_ = json.Unmarshal(b, &out)
		if len(pf.CVContactIDs) > 0 && d.Contacts != nil {
			if found, missing, rErr := d.Contacts.Resolve(r.Context(), pf.CVContactIDs); rErr == nil {
				if len(found) > 0 {
					out["platform_contacts"] = found
				}
				if len(missing) > 0 {
					out["missing_contact_ids"] = missing
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		_ = json.NewEncoder(w).Encode(out)
	}
}

func putProfileFields(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cand := httpmw.CandidateFromContext(r.Context())
		if d.DB == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "invalid profile-fields body")
			return
		}
		var contacts struct {
			ContactDetails []string `json:"contact_details"`
		}
		if err := json.Unmarshal(raw, &contacts); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "invalid profile-fields body")
			return
		}
		// Transient contact_details → CreateContact + store IDs only.
		ensureCVBodyContacts(r.Context(), d, cand, &candidatestore.ProfileFields{ContactDetails: contacts.ContactDetails})
		// Only the fields the body sends change (UpdateProfileFields).
		if _, err := candidatestore.UpdateProfileFields(r.Context(), d.DB, cand, raw); err != nil {
			switch {
			case errors.Is(err, candidatestore.ErrProfileNotFound):
				httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "profile not found")
			case errors.Is(err, candidatestore.ErrInvalidProfileFields):
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "invalid profile-fields body")
			case errors.Is(err, candidatestore.ErrProfileChanged):
				httpmw.ProblemJSON(w, http.StatusConflict, "conflict", "your profile changed while saving; try again")
			default:
				ProblemFromError(w, err)
			}
			return
		}
		pf, etag, err := candidatestore.GetProfileFields(r.Context(), d.DB, cand)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		out := map[string]any{"ok": true}
		b, _ := json.Marshal(pf)
		_ = json.Unmarshal(b, &out)
		_ = json.NewEncoder(w).Encode(out)
	}
}

func ensureCVBodyContacts(
	ctx context.Context,
	d *Deps,
	candidateID string,
	body *candidatestore.ProfileFields,
) {
	if d == nil || d.Contacts == nil || body == nil {
		return
	}
	details := profilecontacts.CollectDetails(body.ContactDetails)
	known, _ := candidatestore.GetCVContactIDs(ctx, d.DB, candidateID)
	if len(details) == 0 && len(known) == 0 {
		return
	}
	refs, _ := d.Contacts.EnsureDetails(ctx, details, known)
	if ids := profilecontacts.IDs(refs); len(ids) > 0 && d.DB != nil {
		_ = candidatestore.PutCVContactIDs(ctx, d.DB, candidateID, ids)
	}
}
