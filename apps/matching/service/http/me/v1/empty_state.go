package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// ---- GET /me/matches/empty-state, POST /me/matches/widen ----
//
// A seeker with no match at or above the floor sees an honest empty state:
// whether we will email them when one fits (and after what delay), and the
// ways to see more roles that would actually produce matches above the
// floor right now. Below-floor listings are never shown as matches.

type emptyStateAlerts struct {
	// Email is true when we will email the seeker their first match.
	Email bool `json:"email"`
	// DelayHours is how long after it is found (free tier: the alert delay).
	DelayHours int `json:"delay_hours"`
}

type emptyStateResp struct {
	Empty       bool                `json:"empty"`
	Alerts      emptyStateAlerts    `json:"alerts"`
	Suggestions []matching.Widening `json:"suggestions"`
}

// matchSeeker is what both endpoints need about the signed-in seeker.
type matchSeeker struct {
	matchKey  string
	profileID string
	paid      bool
	index     *matching.CandidateIndex
	seeker    *matching.SeekerProfile
	embedding []float32
}

func loadMatchSeeker(ctx context.Context, d *Deps) (*matchSeeker, int, string, string) {
	profileID := httpmw.ProfileIDFromContext(ctx)
	if d.DB == nil || d.IndexStore == nil || d.KNN == nil || d.Matches == nil {
		return nil, http.StatusServiceUnavailable, "matching_unavailable", "match pipeline not configured"
	}
	matchKey, _, _, err := resolveMatchIdentity(ctx, d.DB, profileID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, http.StatusNotFound, "not_found", "profile not found"
	}
	if err != nil {
		util.Log(ctx).WithError(err).Warn("matches/empty-state: identity lookup failed")
		return nil, http.StatusBadGateway, "profile_lookup_failed", "could not load your profile"
	}
	paid, err := d.FreeTier.Paid(ctx, profileID)
	if err != nil {
		return nil, http.StatusBadGateway, "tier_lookup_failed", "could not load your plan"
	}
	ms := &matchSeeker{matchKey: matchKey, profileID: profileID, paid: paid}
	idx, err := loadMatchIndex(ctx, d.IndexStore, profileID, matchKey)
	if err != nil && !errors.Is(err, matching.ErrNotFound) {
		return nil, http.StatusBadGateway, "index_lookup_failed", "could not load your match profile"
	}
	if idx != nil && len(idx.Embedding) > 0 {
		ms.index = idx
		ms.seeker, ms.embedding = seekerForRefresh(ctx, d, idx.Embedding, profileID, matchKey)
	}
	return ms, 0, "", ""
}

func (d *Deps) shortlistFloor() float64 { return matching.ShortlistFloor(d.DefaultMinScore) }

func suggestWidenings(ctx context.Context, d *Deps, ms *matchSeeker) ([]matching.Widening, error) {
	if ms.index == nil || !ms.seeker.Known() {
		return nil, nil
	}
	// Count exactly what a refresh would show: the same retrieval filters as
	// MatchInvoke and the higher of the write floor (index min score, show
	// floor) and the shortlist floor. Refresh runs no reranker (it passes no
	// query text), so the effective score is the fit score.
	cal := matching.DefaultFitCalibration()
	floor := max(cal.ShowFloor, effectiveMinScore(ms.index.MinScore, d.DefaultMinScore), d.shortlistFloor())
	return matching.SuggestWidenings(ctx, matching.WidenInput{
		Seeker: ms.seeker, Embedding: ms.embedding, Kinds: ms.index.Kinds,
		Countries: ms.index.Countries, HardCountries: d.HardCountries,
		Since:  time.Now().UTC().Add(-90 * 24 * time.Hour),
		Recall: d.SemanticRecall, MaxDistance: d.MaxDistance, Floor: floor,
	}, d.KNN, d.Titles, cal)
}

// emptyStateTTL bounds how often one seeker's empty state is recomputed
// (a retrieval plus a few title-embedding batches).
const emptyStateTTL = 2 * time.Minute

type emptyStateEntry struct {
	resp emptyStateResp
	at   time.Time
}

// emptyStateCache keeps each seeker's last empty state for emptyStateTTL;
// a widening drops the entry.
var emptyStateCache = struct {
	sync.Mutex
	m map[string]emptyStateEntry
}{m: map[string]emptyStateEntry{}}

func cachedEmptyState(key string) (emptyStateResp, bool) {
	emptyStateCache.Lock()
	defer emptyStateCache.Unlock()
	e, ok := emptyStateCache.m[key]
	if !ok || time.Since(e.at) > emptyStateTTL {
		return emptyStateResp{}, false
	}
	return e.resp, true
}

func storeEmptyState(key string, resp emptyStateResp) {
	emptyStateCache.Lock()
	defer emptyStateCache.Unlock()
	if len(emptyStateCache.m) > 10000 {
		for k, e := range emptyStateCache.m {
			if time.Since(e.at) > emptyStateTTL {
				delete(emptyStateCache.m, k)
			}
		}
	}
	emptyStateCache.m[key] = emptyStateEntry{resp: resp, at: time.Now()}
}

func dropEmptyState(key string) {
	emptyStateCache.Lock()
	defer emptyStateCache.Unlock()
	delete(emptyStateCache.m, key)
}

// EmptyStateHandler serves GET /me/matches/empty-state.
func EmptyStateHandler(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		ms, code, kind, msg := loadMatchSeeker(ctx, d)
		if ms == nil {
			httpmw.ProblemJSON(w, code, kind, msg)
			return
		}
		sl, err := d.Matches.FreeShortlist(ctx, ms.matchKey, 1, 0, d.shortlistFloor())
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		if len(sl.Rows) > 0 {
			dropEmptyState(ms.matchKey)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(emptyStateResp{Suggestions: []matching.Widening{}})
			return
		}
		if cached, ok := cachedEmptyState(ms.matchKey); ok {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cached)
			return
		}
		resp := emptyStateResp{Empty: true, Suggestions: []matching.Widening{}}
		{
			// The shortlist is empty again: the first-match email is owed
			// anew, so the promise below is one fan-out will keep.
			if err := candidatestore.ReleaseFirstMatchAlert(ctx, d.DB, ms.matchKey); err != nil {
				ProblemFromError(w, err)
				return
			}
			email, err := candidatestore.FirstMatchAlertOwed(ctx, d.DB, ms.matchKey)
			if err != nil {
				ProblemFromError(w, err)
				return
			}
			resp.Alerts.Email = email
			if !ms.paid {
				resp.Alerts.DelayHours = d.FreeTier.Lim().AlertDelayHours
			}
			sugg, err := suggestWidenings(ctx, d, ms)
			if err != nil {
				// Suggestions are optional: the empty state still renders.
				util.Log(ctx).WithError(err).Warn("matches/empty-state: widening suggestions unavailable")
			} else if sugg != nil {
				if !ms.paid {
					// The free tier never learns how many roles lie beyond what
					// it would see: counts stop at the visible shortlist.
					most := d.FreeTier.Lim().VisibleMatches
					for i := range sugg {
						if sugg[i].Count > most {
							sugg[i].Count, sugg[i].CountCapped = most, true
						}
					}
				}
				resp.Suggestions = sugg
			}
		}
		storeEmptyState(ms.matchKey, resp)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

type widenReq struct {
	Kind string `json:"kind"`
}

// WidenHandler serves POST /me/matches/widen {"kind": "..."}: it applies one
// offered widening to the seeker's preferences and runs matching again. A
// kind that would not add matches right now is refused (409), so a tap never
// widens preferences for nothing.
func WidenHandler(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var body widenReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil || strings.TrimSpace(body.Kind) == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_body", `expected {"kind": "..."}`)
			return
		}
		ms, code, kind, msg := loadMatchSeeker(ctx, d)
		if ms == nil {
			httpmw.ProblemJSON(w, code, kind, msg)
			return
		}
		sugg, err := suggestWidenings(ctx, d, ms)
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		var offer *matching.Widening
		for i := range sugg {
			if sugg[i].Kind == body.Kind {
				offer = &sugg[i]
			}
		}
		if offer == nil {
			httpmw.ProblemJSON(w, http.StatusConflict, "not_available", "this option would not show more matches right now")
			return
		}
		if err := applyWidening(ctx, d, ms, *offer); err != nil {
			ProblemFromError(w, err)
			return
		}
		dropEmptyState(ms.matchKey)
		// Re-rank with the widened profile. Not counted against the daily
		// refresh budget: the option was offered because it adds matches.
		seeker, embedding := seekerForRefresh(ctx, d, ms.index.Embedding, ms.profileID, ms.matchKey)
		gapKey := strings.TrimSpace(ms.index.CandidateID)
		if gapKey == "" {
			gapKey = ms.matchKey
		}
		res, err := matching.MatchInvoke(ctx, matching.InvokeInput{
			CandidateID: gapKey, Embedding: embedding, Seeker: seeker,
			Countries: ms.index.Countries, Kinds: ms.index.Kinds, SalaryFloorUSD: ms.index.SalaryFloorUSD,
			Since:    time.Now().UTC().Add(-90 * 24 * time.Hour),
			MinScore: effectiveMinScore(ms.index.MinScore, d.DefaultMinScore),
			Reason:   matching.InvokeWiden, SemanticRecall: d.SemanticRecall, MaxDistance: d.MaxDistance,
		}, matching.InvokeDeps{GapFill: matching.GapFillDeps{
			KNN: d.KNN, Store: d.Matches, EventLog: d.MatchEvents,
			Reranker: d.Reranker, Weights: d.Weights, Titles: d.Titles,
		}})
		rematched := err == nil
		if err != nil {
			// The preference is saved; the next refresh or fan-out uses it.
			util.Log(ctx).WithError(err).WithField("kind", offer.Kind).
				Warn("matches/widen: re-match failed after saving the preference")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "kind": offer.Kind, "rematched": rematched, "reason": res.Reason})
	}
}

// applyWidening records the choice in the seeker's preferences, where the
// profile page shows it and every later match run uses it.
func applyWidening(ctx context.Context, d *Deps, ms *matchSeeker, w matching.Widening) error {
	switch w.Kind {
	case matching.WidenRemote, matching.WidenOnsite:
		return candidatestore.SetRemotePreference(ctx, d.DB, ms.matchKey, "flexible")
	case matching.WidenNearby:
		if err := candidatestore.AddPreferredCountries(ctx, d.DB, ms.matchKey, w.Countries); err != nil {
			return err
		}
		// The fan-out SQL filters candidates by the index countries when set.
		if len(ms.index.Countries) > 0 {
			countries := uniqueNonEmpty(append(append([]string{}, ms.index.Countries...), w.Countries...)...)
			return d.IndexStore.UpsertFilters(ctx, ms.index.CandidateID, matching.IndexFilters{
				Countries: countries, Kinds: ms.index.Kinds, SalaryFloorUSD: ms.index.SalaryFloorUSD, RemoteOnly: ms.index.RemoteOnly,
			})
		}
		return nil
	case matching.WidenLevelBelow:
		return candidatestore.AddSeniorityWiden(ctx, d.DB, ms.matchKey, candidatestore.WidenBelow)
	case matching.WidenLevelAbove:
		return candidatestore.AddSeniorityWiden(ctx, d.DB, ms.matchKey, candidatestore.WidenAbove)
	}
	return errors.New("unknown widening")
}
