package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// ---- GET /me/location-nudge, DELETE /me/location-nudge ----
//
// The location nudge (two "not for me: wrong location" votes on on-site
// listings in one country) is shown to the seeker as "Fewer on-site roles
// in X" with a Reset. Countries the seeker states are never in it.

type locationNudgeResp struct {
	// Countries are ISO-2 codes the nudge applies to ([] when none).
	Countries []string `json:"countries"`
	// Until is when it lapses unless new votes renew it.
	Until *time.Time `json:"until,omitempty"`
	// Rematched (DELETE only) says the shortlist was matched again.
	Rematched *bool `json:"rematched,omitempty"`
}

// effectiveAvoid is the stored list less the countries the seeker states.
func effectiveAvoid(ctx context.Context, d *Deps, key string, stored []string) []string {
	if len(stored) == 0 {
		return []string{}
	}
	p, err := candidatestore.LoadSeekerProfile(ctx, d.DB, key)
	if err != nil || p == nil {
		if err != nil {
			util.Log(ctx).WithError(err).Warn("location-nudge: seeker profile unavailable; showing the stored list")
		}
		return stored
	}
	out := candidatestore.AvoidableCountries(p, stored)
	if out == nil {
		out = []string{}
	}
	return out
}

// LocationNudgeHandler serves GET (read) and DELETE (reset) /me/location-nudge.
func LocationNudgeHandler(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if d.Feedback == nil || d.DB == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "nudge_unavailable", "location nudge not configured")
			return
		}
		profileID := httpmw.ProfileIDFromContext(ctx)
		switch r.Method {
		case http.MethodGet:
			st, err := d.Feedback.AvoidState(ctx, profileID)
			if errors.Is(err, matching.ErrNoProfile) {
				writeNudge(w, locationNudgeResp{Countries: []string{}})
				return
			}
			if err != nil {
				util.Log(ctx).WithError(err).Error("location-nudge: read failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "nudge_read_failed", "could not load your location preference")
				return
			}
			resp := locationNudgeResp{Countries: effectiveAvoid(ctx, d, profileID, st.Countries)}
			if len(resp.Countries) > 0 {
				resp.Until = st.Until
			}
			writeNudge(w, resp)
		case http.MethodDelete:
			before, err := d.Feedback.ResetAvoid(ctx, profileID)
			if errors.Is(err, matching.ErrNoProfile) {
				writeNudge(w, locationNudgeResp{Countries: []string{}})
				return
			}
			if err != nil {
				util.Log(ctx).WithError(err).Error("location-nudge: reset failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "nudge_reset_failed", "could not reset your location preference")
				return
			}
			rematched := true
			if len(before) > 0 {
				if err := d.RematchAfterNudge(ctx, profileID); err != nil {
					// The reset is saved and the profile is marked: the
					// hourly feedback sweep re-applies it.
					util.Log(ctx).WithError(err).Warn("location-nudge: re-match failed after the reset")
					rematched = false
				}
			}
			writeNudge(w, locationNudgeResp{Countries: []string{}, Rematched: &rematched})
		default:
			w.Header().Set("Allow", "GET, DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or DELETE")
		}
	}
}

func writeNudge(w http.ResponseWriter, resp locationNudgeResp) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// RematchAfterNudge matches a seeker again after their location nudge
// changed (key: profile id or match key): matches on on-site listings in a
// now avoided country are retired, the ones a removed country had retired
// come back, and a gap-fill run (not counted against the refresh budget)
// finds listings the old list kept out. The empty-state cache is dropped.
func (d *Deps) RematchAfterNudge(ctx context.Context, key string) error {
	if d.DB == nil || d.Matches == nil {
		return errors.New("matching: rematch not configured")
	}
	matchKey, _, _, err := resolveMatchIdentity(ctx, d.DB, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("rematch: identity: %w", err)
	}
	defer d.EmptyStates.drop(ctx, matchKey)
	seeker, err := candidatestore.LoadSeekerProfile(ctx, d.DB, matchKey)
	if err != nil {
		return fmt.Errorf("rematch: seeker: %w", err)
	}
	// The stored list is read and claimed optimistically inside the apply, so
	// concurrent rematches apply lists in order; stated countries are left
	// out as everywhere else.
	effective := func(stored []string) []string {
		if seeker == nil {
			return stored
		}
		return candidatestore.AvoidableCountries(seeker, stored)
	}
	retired, restored, mark, err := d.Matches.ApplyAvoidToMatches(ctx, matchKey, effective)
	if err != nil {
		return fmt.Errorf("rematch: %w", err)
	}
	// The dirty mark is cleared only once every step has succeeded; a
	// failed gap-fill leaves it, and the hourly sweep runs this again.
	done := func() error {
		if mark == nil {
			return nil
		}
		return d.Matches.ClearAvoidDirty(ctx, matchKey, *mark)
	}
	log := util.Log(ctx).WithField("candidate_id", matchKey).WithField("retired", retired).WithField("restored", restored)
	idx, err := loadMatchIndex(ctx, d.IndexStore, key, matchKey)
	if errors.Is(err, matching.ErrNotFound) || (err == nil && len(idx.Embedding) == 0) {
		log.Info("location-nudge: matches updated (no match index to re-rank)")
		return done()
	}
	if err != nil {
		return fmt.Errorf("rematch: index: %w", err)
	}
	if d.KNN == nil {
		return done()
	}
	// No automatic matching for free seekers (owner decision 2026-12-09):
	// their matches are updated above, nothing new is matched.
	paid, err := d.FreeTier.Paid(ctx, key)
	if err != nil {
		return fmt.Errorf("rematch: tier: %w", err)
	}
	if !paid {
		log.Info("location-nudge: matches updated (free seeker: no re-match)")
		return done()
	}
	ranked, embedding := seekerForRefresh(ctx, d, idx.Embedding, key, matchKey)
	gapKey := strings.TrimSpace(idx.CandidateID)
	if gapKey == "" {
		gapKey = matchKey
	}
	if _, err := matching.MatchInvoke(ctx, matching.InvokeInput{
		CandidateID: gapKey, Embedding: embedding, Seeker: ranked,
		Countries: idx.Countries, Kinds: idx.Kinds, SalaryFloorUSD: idx.SalaryFloorUSD,
		Since:    time.Now().UTC().Add(-90 * 24 * time.Hour),
		MinScore: effectiveMinScore(idx.MinScore, d.DefaultMinScore),
		Reason:   matching.InvokeNudge, SemanticRecall: d.SemanticRecall, MaxDistance: d.MaxDistance,
	}, matching.InvokeDeps{GapFill: matching.GapFillDeps{
		KNN: d.KNN, Store: d.Matches, EventLog: d.MatchEvents,
		Reranker: d.Reranker, Weights: d.Weights, Titles: d.Titles,
	}}); err != nil {
		return fmt.Errorf("rematch: invoke: %w", err)
	}
	d.settleFirstMatch(ctx, matchKey)
	log.Info("location-nudge: seeker matched again")
	return done()
}
