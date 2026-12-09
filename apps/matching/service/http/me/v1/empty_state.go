package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/cache"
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
	// AvoidCountries is the location nudge in force (countries whose
	// on-site roles the seeker's "wrong location" votes keep out), offered
	// with a Reset (DELETE /me/location-nudge).
	AvoidCountries []string `json:"avoid_countries,omitempty"`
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

// EmptyStateCacheName is the Frame cache (frame.WithCache) holding each
// seeker's last empty state for emptyStateTTL; a widening drops the entry.
const EmptyStateCacheName = "matching-empty-state"

// EmptyStateCache keeps computed empty states in a Frame cache: Valkey when
// configured (shared by every replica, so a widening on one drops it for
// all), else Frame's bounded in-memory cache. A nil cache, or a cache
// error, only means the empty state is recomputed.
type EmptyStateCache struct {
	c cache.Cache[string, emptyStateResp]
}

// NewEmptyStateCache reads the named cache from the service's cache manager;
// nil when it is not registered.
func NewEmptyStateCache(m cache.Manager, name string) *EmptyStateCache {
	if m == nil {
		return nil
	}
	c, ok := cache.GetCache[string, emptyStateResp](m, name, func(k string) string { return "matching:empty-state:" + k })
	if !ok {
		return nil
	}
	return &EmptyStateCache{c: c}
}

func (e *EmptyStateCache) get(ctx context.Context, key string) (emptyStateResp, bool) {
	if e == nil {
		return emptyStateResp{}, false
	}
	v, ok, err := e.c.Get(ctx, key)
	if err != nil {
		util.Log(ctx).WithError(err).Debug("matches/empty-state: cache read failed")
		return emptyStateResp{}, false
	}
	return v, ok
}

func (e *EmptyStateCache) put(ctx context.Context, key string, resp emptyStateResp) {
	if e == nil {
		return
	}
	if err := e.c.Set(ctx, key, resp, emptyStateTTL); err != nil {
		util.Log(ctx).WithError(err).Debug("matches/empty-state: cache write failed")
	}
}

func (e *EmptyStateCache) drop(ctx context.Context, key string) {
	if e == nil {
		return
	}
	if err := e.c.Delete(ctx, key); err != nil {
		util.Log(ctx).WithError(err).Warn("matches/empty-state: cache drop failed")
	}
}

// emptyStateAfterFirstRead, when set (tests only), runs between the
// handler's first shortlist read and the first-match mark: the window a
// concurrent fan-out can write the first match in.
var emptyStateAfterFirstRead func(ctx context.Context, matchKey string)

// alertQuiet is how long a claimed first-match alert may still be on its
// way: the free tier's alert delay, none for paid.
func (d *Deps) alertQuiet(paid bool) time.Duration {
	if paid {
		return 0
	}
	return time.Duration(d.FreeTier.Lim().AlertDelayHours) * time.Hour
}

// shortlistWindow is how much of the shortlist the seeker sees: the free
// tier's visible count, or 0 (all of it) for a paid seeker.
func (d *Deps) shortlistWindow(ctx context.Context, key string) (int, error) {
	paid, err := d.FreeTier.Paid(ctx, key)
	if err != nil {
		return 0, err
	}
	if paid {
		return 0, nil
	}
	return max(d.FreeTier.Lim().VisibleMatches, 1), nil
}

// settleFirstMatch drops the first-match promise once the shortlist has a
// match (after a refresh or widening that may have written one).
func (d *Deps) settleFirstMatch(ctx context.Context, matchKey string) {
	if d.DB == nil || d.Matches == nil {
		return
	}
	window, err := d.shortlistWindow(ctx, matchKey)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("matches: plan lookup failed; first-match promise left as is")
		return
	}
	if err := candidatestore.SettleFirstMatchPromise(ctx, d.DB, d.Matches, matchKey, window, d.shortlistFloor()); err != nil {
		util.Log(ctx).WithError(err).Warn("matches: could not settle the first-match promise")
	}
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
		// Unpaid: only the visible window counts (a rejected match keeps its
		// slot, so a locked one never moves up into view).
		window := 0
		if !ms.paid {
			window = max(d.FreeTier.Lim().VisibleMatches, 1)
		}
		hasMatch := func() (bool, error) {
			return d.Matches.HasShownMatch(ctx, ms.matchKey, window, d.shortlistFloor())
		}
		notEmpty := func() {
			d.EmptyStates.drop(ctx, ms.matchKey)
			// They have a match: an earlier empty-state promise is moot.
			if err := candidatestore.ClearFirstMatchOwed(ctx, d.DB, ms.matchKey); err != nil {
				util.Log(ctx).WithError(err).Warn("matches/empty-state: could not clear the first-match promise")
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(emptyStateResp{Suggestions: []matching.Widening{}})
		}
		found, err := hasMatch()
		if emptyStateAfterFirstRead != nil {
			emptyStateAfterFirstRead(ctx, ms.matchKey)
		}
		if err != nil {
			ProblemFromError(w, err)
			return
		}
		if found {
			notEmpty()
			return
		}
		// The shortlist is empty: we owe them an email for their first
		// match. Only seekers who see this promise are owed one.
		quiet := d.alertQuiet(ms.paid)
		if err := candidatestore.MarkFirstMatchOwed(ctx, d.DB, ms.matchKey, quiet); err != nil {
			ProblemFromError(w, err)
			return
		}
		// A fan-out that wrote their first match between the read above and
		// the mark saw nothing owed and sent no email: look again, so the
		// promise is only made while the shortlist is still empty (a fan-out
		// after the mark sees it and keeps it).
		if found, err = hasMatch(); err != nil {
			ProblemFromError(w, err)
			return
		} else if found {
			notEmpty()
			return
		}
		if cached, ok := d.EmptyStates.get(ctx, ms.matchKey); ok {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cached)
			return
		}
		resp := emptyStateResp{Empty: true, Suggestions: []matching.Widening{}}
		{
			email, err := candidatestore.FirstMatchEmailPending(ctx, d.DB, ms.matchKey, quiet)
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
		if ms.seeker != nil && len(ms.seeker.AvoidCountries) > 0 {
			resp.AvoidCountries = ms.seeker.AvoidCountries
		} else if ms.seeker == nil {
			if p, err := candidatestore.LoadSeekerProfile(ctx, d.DB, ms.matchKey); err == nil && p != nil && len(p.AvoidCountries) > 0 {
				resp.AvoidCountries = p.AvoidCountries
			}
		}
		d.EmptyStates.put(ctx, ms.matchKey, resp)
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
		d.EmptyStates.drop(ctx, ms.matchKey)
		if !ms.paid {
			// No automatic matching for free seekers: the preference is
			// saved (background matching for the teaser uses it), nothing
			// is matched now.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "kind": offer.Kind, "rematched": false, "subscription_required": true})
			return
		}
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
		if rematched {
			d.settleFirstMatch(ctx, ms.matchKey)
		}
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
