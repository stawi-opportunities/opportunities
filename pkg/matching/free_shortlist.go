package matching

import (
	"context"
	"fmt"

	"github.com/lib/pq"
)

// FreeShortlistMinScore is the quality floor of the shortlist: the same
// floor the dashboard's matches feed never goes below.
const FreeShortlistMinScore = 0.70

// FreeShortlist is what an unpaid candidate may see of their matches.
type FreeShortlist struct {
	// Unlocked holds the opportunity ids of the matches shown in full.
	Unlocked []string
	// LockedCount is how many further active matches exist, capped at the
	// locked preview. It is all the free tier learns about them.
	LockedCount int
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

// FreeShortlist ranks the candidate's matches the way the matches feed does
// (effective score COALESCE(rerank_score, score) desc, newest first, then
// opportunity id) over live listings at or above FreeShortlistMinScore, and
// unlocks the first `visible`. A dismissed match keeps its slot, so
// dismissing never reveals a locked match; overflow rows take none. The
// locked count is the remaining non-dismissed matches, capped at
// lockedPreview.
func (s *Store) FreeShortlist(ctx context.Context, candidateID string, visible, lockedPreview int) (FreeShortlist, error) {
	if visible < 0 {
		visible = 0
	}
	if lockedPreview < 0 {
		lockedPreview = 0
	}
	const q = `
WITH ranked AS (
  SELECT m.opportunity_id, m.status,
         row_number() OVER (ORDER BY COALESCE(m.rerank_score, m.score) DESC, m.created_at DESC, m.opportunity_id ASC) AS rn
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
    AND COALESCE(o.status, 'active') = 'active'
    AND COALESCE(o.hidden, false) = false
  WHERE m.candidate_id = $1
    AND m.status <> 'overflow'
    AND COALESCE(m.rerank_score, m.score) >= $2
)
SELECT COALESCE(array_agg(opportunity_id ORDER BY rn) FILTER (WHERE rn <= $3), '{}'),
       count(*) FILTER (WHERE rn > $3 AND status <> 'dismissed')
FROM ranked`
	var (
		unlocked pq.StringArray
		locked   int
	)
	if err := s.db.QueryRowContext(ctx, q, candidateID, FreeShortlistMinScore, visible).Scan(&unlocked, &locked); err != nil {
		return FreeShortlist{}, fmt.Errorf("matching: free shortlist: %w", err)
	}
	if locked > lockedPreview {
		locked = lockedPreview
	}
	return FreeShortlist{Unlocked: []string(unlocked), LockedCount: locked}, nil
}
