package matching

import (
	"context"
	"fmt"
)

// MatchSummary is how many current matches background matching holds for a
// seeker: Matches at or above the shortlist floor, Strong at or above the
// alert floor. A free seeker's dashboard shows these counts (never the
// jobs) to say what subscribing unlocks.
type MatchSummary struct {
	Matches int `json:"matches"`
	Strong  int `json:"strong"`
}

// MatchSummary counts the candidate's current matches (not overflow,
// dismissed or retired) on live listings (active, not hidden, deadline not
// passed). Alerted matches count too. Like the free shortlist's locked count
// it does not read match feedback.
func (s *Store) MatchSummary(ctx context.Context, candidateID string, minScore, strongScore float64) (MatchSummary, error) {
	var out MatchSummary
	err := s.db.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE m.score >= $2),
       count(*) FILTER (WHERE m.score >= $3)
FROM candidate_matches m
JOIN opportunities o ON o.canonical_id = m.opportunity_id
  AND COALESCE(o.status, 'active') = 'active'
  AND COALESCE(o.hidden, false) = false
  AND (o.deadline IS NULL OR o.deadline > now())
WHERE m.candidate_id = $1
  AND m.status NOT IN ('overflow', 'dismissed', 'retired')`,
		candidateID, minScore, AlertFloor(strongScore)).Scan(&out.Matches, &out.Strong)
	if err != nil {
		return MatchSummary{}, fmt.Errorf("matching: match summary: %w", err)
	}
	return out, nil
}
