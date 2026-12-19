package matching

import (
	"context"
	"fmt"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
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
// dismissed or retired, and made for the current profile: not before its
// latest embedding) on live listings (active, not hidden, deadline not
// passed). Matches uses the shortlist's effective score (the rerank score
// when there is one); Strong the raw fit, as alert claims do. Alerted
// matches count too. Like the free shortlist's locked count it does not read
// match feedback.
func (s *Store) MatchSummary(ctx context.Context, candidateID string, minScore, strongScore float64) (MatchSummary, error) {
	var out MatchSummary
	// Strong never sits below the shortlist floor, however the floors are set.
	strong := max(AlertFloor(strongScore), minScore)
	err := s.db.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE COALESCE(m.rerank_score, m.score) >= $2),
       count(*) FILTER (WHERE COALESCE(m.rerank_score, m.score) >= $2 AND m.score >= $3)
FROM candidate_matches m
JOIN opportunities o ON o.canonical_id = m.opportunity_id
  AND COALESCE(o.status, 'active') = 'active'
  AND COALESCE(o.hidden, false) = false
  AND `+domain.DeadlineOpenSQL("o.deadline")+`
LEFT JOIN candidate_match_indexes ci ON ci.candidate_id = m.candidate_id
WHERE m.candidate_id = $1
  AND m.status NOT IN ('overflow', 'dismissed', 'retired')
  AND (ci.embedded_at IS NULL OR m.last_matched_at >= ci.embedded_at)`,
		candidateID, minScore, strong).Scan(&out.Matches, &out.Strong)
	if err != nil {
		return MatchSummary{}, fmt.Errorf("matching: match summary: %w", err)
	}
	return out, nil
}
