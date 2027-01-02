package matching

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// DefaultFreeShortlistMinScore is the shortlist's quality floor when the
// caller configures none (MATCHING_MIN_SCORE unset or out of range).
const DefaultFreeShortlistMinScore = 0.70

// ShortlistFloor returns minScore when it is a usable 0–1 threshold, else
// DefaultFreeShortlistMinScore.
func ShortlistFloor(minScore float64) float64 {
	if minScore > 0 && minScore <= 1 {
		return minScore
	}
	return DefaultFreeShortlistMinScore
}

// FreeShortlistRow is one unlocked match, as the free tier shows it. Reason
// is always non-empty for a shown row (persisted fit.why, explanation
// summary, or the explicit safe fallback); FitExplanation is present when a
// structured explanation was persisted.
type FreeShortlistRow struct {
	OpportunityID  string
	Slug           string
	Title          string
	Company        string
	ApplyURL       string
	Score          float64
	Status         MatchStatus
	Reason         string
	FitExplanation *FitExplanation
}

// FreeShortlist is what an unpaid candidate may see of their matches.
type FreeShortlist struct {
	// Unlocked holds the opportunity ids of the top `visible` matches by
	// rank, including any the candidate marked "not for me" (those are not
	// shown, but they keep their slot: see FreeShortlist).
	Unlocked []string
	// Rows are the unlocked matches that are shown, best first: Unlocked
	// less the not-for-me ones.
	Rows []FreeShortlistRow
	// LockedCount is how many further active matches exist, capped at the
	// locked preview. It is all the free tier learns about them.
	LockedCount int
	// MinScore is the floor both Rows and LockedCount were computed at.
	MinScore float64
}

// Allows reports whether the match on opportunityID is unlocked.
func (f FreeShortlist) Allows(opportunityID string) bool {
	for _, id := range f.Unlocked {
		if id == opportunityID {
			return true
		}
	}
	return false
}

// FreeShortlist ranks the candidate's current matches the way the matches
// feed does (effective score COALESCE(rerank_score, score) desc, newest
// first, then opportunity id) and unlocks the first `visible`. candidateID
// is the match key (profile id) the matches are stored under.
//
// Current means: on a live listing (active, not hidden, deadline not
// passed), at or above minScore (ShortlistFloor), and found since the
// candidate's embedding last changed (candidate_match_indexes.embedded_at)
// — so after a new CV or new preferences, matches only the old profile
// produced no longer hold the free slots. A candidate without an index row
// keeps every match.
//
// Dismissed and not-for-me matches keep their slots: the visible set is the
// top `visible` by rank with them included, so hiding a match never moves a
// locked one up (no paywall leak), and undoing a vote restores exactly the
// same set. Hidden ones are simply not in Rows; when every unlocked match is
// hidden, Rows is empty and the shortlist reads as empty. Overflow rows take
// no slot. The locked count is the remaining non-dismissed current matches,
// capped at lockedPreview, at the same floor. Rejected locked matches are
// counted too: a count that dropped when a listing was rejected would tell
// the seeker that the listing they rejected (on its own page) is among
// their locked matches.
func (s *Store) FreeShortlist(ctx context.Context, candidateID string, visible, lockedPreview int, minScore float64) (FreeShortlist, error) {
	if visible < 0 {
		visible = 0
	}
	if lockedPreview < 0 {
		lockedPreview = 0
	}
	floor := ShortlistFloor(minScore)
	q := `
WITH ranked AS (
  SELECT m.opportunity_id, m.status, m.match_id, m.candidate_id,
         COALESCE(m.rerank_score, m.score) AS eff,
         COALESCE(o.slug, '') AS slug, COALESCE(o.title, '') AS title,
         COALESCE(o.issuing_entity, '') AS company, COALESCE(o.apply_url, '') AS apply_url,
         COALESCE(m.metadata->'fit'->>'why', '') AS why,
         COALESCE(m.metadata->'fit'->'explanation', '{}'::jsonb) AS fit_explanation,
         row_number() OVER (ORDER BY COALESCE(m.rerank_score, m.score) DESC, m.created_at DESC, m.opportunity_id ASC) AS rn,
         EXISTS (SELECT 1 FROM candidate_match_feedback f
                  WHERE f.candidate_id = $1 AND f.opportunity_id = m.opportunity_id
                    AND f.vote = '` + VoteNotForMe + `') AS nfm
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
    AND COALESCE(o.status, 'active') = 'active'
    AND COALESCE(o.hidden, false) = false
    AND ` + domain.DeadlineOpenSQL("o.deadline") + `
  LEFT JOIN candidate_match_indexes ci ON ci.candidate_id = m.candidate_id
  WHERE m.candidate_id = $1
    AND m.status NOT IN ('overflow', 'retired')
    AND COALESCE(m.rerank_score, m.score) >= $2
    AND (ci.embedded_at IS NULL OR m.last_matched_at >= ci.embedded_at)
)
SELECT r.opportunity_id, r.status, r.eff, r.slug, r.title, r.company, r.apply_url,
       r.why, r.fit_explanation, r.rn, r.nfm,
       (SELECT count(*) FROM ranked l WHERE l.rn > $3 AND l.status <> 'dismissed') AS locked,
       EXISTS (SELECT 1 FROM candidate_recommendations rec
                WHERE rec.candidate_id = r.candidate_id AND rec.status = '` + RecommendationPending + `'
                  AND (rec.match_id = r.match_id OR rec.opportunity_id = r.opportunity_id)) AS active_rec
FROM ranked r
WHERE r.rn <= GREATEST($3, 1)
ORDER BY r.rn`
	out := FreeShortlist{Unlocked: []string{}, Rows: []FreeShortlistRow{}, MinScore: floor}
	// The not-for-me flag reads candidate_match_feedback (candidate RLS).
	err := inCandidateTx(ctx, s.db, candidateID, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, candidateID, floor, visible)
		if err != nil {
			return fmt.Errorf("matching: free shortlist: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				r           FreeShortlistRow
				status      string
				why         string
				explanation []byte
				rn          int
				nfm         bool
				locked      int
				activeRec   bool
			)
			if err := rows.Scan(&r.OpportunityID, &status, &r.Score, &r.Slug, &r.Title, &r.Company, &r.ApplyURL,
				&why, &explanation, &rn, &nfm, &locked, &activeRec); err != nil {
				return fmt.Errorf("matching: free shortlist scan: %w", err)
			}
			out.LockedCount = locked
			if rn > visible {
				continue
			}
			out.Unlocked = append(out.Unlocked, r.OpportunityID)
			if nfm {
				continue // keeps its slot, not shown
			}
			r.Status = MatchStatus(status)
			r.FitExplanation = DecodeFitExplanation(explanation)
			if r.FitExplanation != nil {
				r.FitExplanation.WhyNow = FitWhyNowFor(FilterMatches, activeRec)
			}
			r.Reason = MatchReason(why, r.FitExplanation)
			out.Rows = append(out.Rows, r)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("matching: free shortlist rows: %w", err)
		}
		return nil
	})
	if err != nil {
		return FreeShortlist{}, err
	}
	if out.LockedCount > lockedPreview {
		out.LockedCount = lockedPreview
	}
	return out, nil
}

// HasShownMatch reports whether the candidate sees at least one match on
// their shortlist at the floor: a current match not marked "not for me"
// among the top `window` by rank (the free tier's visible count), or
// anywhere when window <= 0 (paid). Rejected matches keep their rank, so a
// free seeker whose every visible match is rejected has none shown.
func (s *Store) HasShownMatch(ctx context.Context, candidateID string, window int, minScore float64) (bool, error) {
	if window > 0 {
		sl, err := s.FreeShortlist(ctx, candidateID, window, 0, minScore)
		if err != nil {
			return false, err
		}
		return len(sl.Rows) > 0, nil
	}
	var shown bool
	q := `SELECT EXISTS (
  SELECT 1 FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
    AND COALESCE(o.status, 'active') = 'active'
    AND COALESCE(o.hidden, false) = false
    AND ` + domain.DeadlineOpenSQL("o.deadline") + `
  LEFT JOIN candidate_match_indexes ci ON ci.candidate_id = m.candidate_id
  WHERE m.candidate_id = $1
    AND m.status NOT IN ('overflow', 'retired')
    AND COALESCE(m.rerank_score, m.score) >= $2
    AND (ci.embedded_at IS NULL OR m.last_matched_at >= ci.embedded_at)` + notForMeFilter("$1", "m.opportunity_id") + `)`
	err := inCandidateTx(ctx, s.db, candidateID, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, q, candidateID, ShortlistFloor(minScore)).Scan(&shown)
	})
	if err != nil {
		return false, fmt.Errorf("matching: shown match: %w", err)
	}
	return shown, nil
}

// OnShortlist reports whether the match on opportunityID is on the
// candidate's shortlist at the floor: among the top `window` by rank (the
// free tier's visible count; rejected matches keep their slots), or anywhere
// on the current shortlist when window <= 0 (paid). Whether the candidate
// rejected this very listing is for the caller to check.
func (s *Store) OnShortlist(ctx context.Context, candidateID, opportunityID string, window int, minScore float64) (bool, error) {
	if window > 0 {
		sl, err := s.FreeShortlist(ctx, candidateID, window, 0, minScore)
		if err != nil {
			return false, err
		}
		return sl.Allows(opportunityID), nil
	}
	var on bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
    AND COALESCE(o.status, 'active') = 'active'
    AND COALESCE(o.hidden, false) = false
    AND `+domain.DeadlineOpenSQL("o.deadline")+`
  LEFT JOIN candidate_match_indexes ci ON ci.candidate_id = m.candidate_id
  WHERE m.candidate_id = $1 AND m.opportunity_id = $2
    AND m.status NOT IN ('overflow', 'retired')
    AND COALESCE(m.rerank_score, m.score) >= $3
    AND (ci.embedded_at IS NULL OR m.last_matched_at >= ci.embedded_at))`,
		candidateID, opportunityID, ShortlistFloor(minScore)).Scan(&on)
	if err != nil {
		return false, fmt.Errorf("matching: on shortlist: %w", err)
	}
	return on, nil
}
