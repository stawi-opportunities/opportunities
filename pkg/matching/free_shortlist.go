package matching

import (
	"context"
	"database/sql"
	"fmt"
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

// FreeShortlistRow is one unlocked match, as the free tier shows it.
type FreeShortlistRow struct {
	OpportunityID string
	Slug          string
	Title         string
	Company       string
	ApplyURL      string
	Score         float64
	Status        MatchStatus
}

// FreeShortlist is what an unpaid candidate may see of their matches.
type FreeShortlist struct {
	// Unlocked holds the opportunity ids of the matches shown in full.
	Unlocked []string
	// Rows are the unlocked matches themselves, best first.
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
// A dismissed match keeps its slot, so dismissing never reveals a locked
// match; overflow rows take none. A listing the candidate marked "not for
// me" takes no slot and is not counted as locked: the vote is a refinement
// of what they want, so the next match moves up and fills the slot. The
// locked count is the remaining non-dismissed current matches, capped at
// lockedPreview, at the same floor.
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
  SELECT m.opportunity_id, m.status,
         COALESCE(m.rerank_score, m.score) AS eff,
         COALESCE(o.slug, '') AS slug, COALESCE(o.title, '') AS title,
         COALESCE(o.issuing_entity, '') AS company, COALESCE(o.apply_url, '') AS apply_url,
         row_number() OVER (ORDER BY COALESCE(m.rerank_score, m.score) DESC, m.created_at DESC, m.opportunity_id ASC) AS rn
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
    AND COALESCE(o.status, 'active') = 'active'
    AND COALESCE(o.hidden, false) = false
    AND (o.deadline IS NULL OR o.deadline > now())
  LEFT JOIN candidate_match_indexes ci ON ci.candidate_id = m.candidate_id
  WHERE m.candidate_id = $1
    AND m.status NOT IN ('overflow', 'retired')
    AND COALESCE(m.rerank_score, m.score) >= $2
    AND (ci.embedded_at IS NULL OR m.last_matched_at >= ci.embedded_at)` + notForMeFilter("$1", "m.opportunity_id") + `
)
SELECT opportunity_id, status, eff, slug, title, company, apply_url, rn,
       (SELECT count(*) FROM ranked l WHERE l.rn > $3 AND l.status <> 'dismissed') AS locked
FROM ranked
WHERE rn <= GREATEST($3, 1)
ORDER BY rn`
	out := FreeShortlist{Unlocked: []string{}, Rows: []FreeShortlistRow{}, MinScore: floor}
	// The not-for-me filter reads candidate_match_feedback (candidate RLS).
	err := inCandidateTx(ctx, s.db, candidateID, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, candidateID, floor, visible)
		if err != nil {
			return fmt.Errorf("matching: free shortlist: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				r      FreeShortlistRow
				status string
				rn     int
				locked int
			)
			if err := rows.Scan(&r.OpportunityID, &status, &r.Score, &r.Slug, &r.Title, &r.Company, &r.ApplyURL, &rn, &locked); err != nil {
				return fmt.Errorf("matching: free shortlist scan: %w", err)
			}
			out.LockedCount = locked
			if rn > visible {
				continue
			}
			r.Status = MatchStatus(status)
			out.Unlocked = append(out.Unlocked, r.OpportunityID)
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
