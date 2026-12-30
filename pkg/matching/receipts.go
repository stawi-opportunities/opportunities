package matching

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Match alerts are precise: one excellent match beats several the seeker
// will not look at, and job discovery is one job per notification. An alert
// names only matches at or above the alert floor, a paid one at most
// PaidAlertMaxMatches (one), a free one at most FreeAlertMaxMatches (one),
// and never one already alerted. An alert with nothing qualifying is not sent.
const (
	// DefaultAlertMinScore is the alert floor when MATCHING_ALERT_MIN_SCORE is
	// unset. On DefaultFitCalibration a fit of 0.85 needs both the title and
	// the semantic similarity at 85% of the way from "unlikely" to "near
	// certain" (title >= ~0.89, semantic >= ~0.59), and it equals
	// OneLevelFactor: a listing one level off the seeker reaches it only with
	// both signals saturated, a step-down role (StepDownFactor) never does,
	// and an unknown location (x0.9) needs both near the top anchors. The
	// shortlist floor (MATCHING_MIN_SCORE, 0.70) stays where it is.
	DefaultAlertMinScore = 0.85
	// PaidAlertMaxMatches caps a paid alert at one job: job discovery is
	// one job per notification, with progression-gated follow-up. Digests
	// use the same cap so they never become a backlog blast.
	PaidAlertMaxMatches = 1
	// FreeAlertMaxMatches caps a free alert.
	FreeAlertMaxMatches = 1
	// AlertReceiptChannel is the receipt channel every match alert records
	// under, whichever channel delivered it (service-notification picks it
	// from the contact). "email" is its historic name: digest receipts
	// written before the alert paths shared it keep counting.
	AlertReceiptChannel = "email"
)

// AlertFloor returns minScore when it is a usable 0–1 threshold, else
// DefaultAlertMinScore.
func AlertFloor(minScore float64) float64 {
	if minScore > 0 && minScore <= 1 {
		return minScore
	}
	return DefaultAlertMinScore
}

// ListTopUnseenMatchesForDigest returns the highest-scoring current matches
// (not overflow, dismissed or retired) on live listings, scoring at least minScore (AlertFloor) whose listing
// has no receipt for channel (default AlertReceiptChannel). limit <= 0 is
// PaidAlertMaxMatches.
func (s *Store) ListTopUnseenMatchesForDigest(ctx context.Context, candidateID, channel string, minScore float64, limit int) ([]DigestMatch, error) {
	if limit <= 0 {
		limit = PaidAlertMaxMatches
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		channel = AlertReceiptChannel
	}
	// Listings the candidate marked "not for me" are left out. The votes are
	// read first, on their own, so a failure there is reported as
	// ErrFeedbackLookup (the digest is held back: fail closed).
	hidden, err := NewFeedbackStore(s.db).HiddenOpportunityIDs(ctx, candidateID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFeedbackLookup, err)
	}
	skip := make([]string, 0, len(hidden))
	for id := range hidden {
		skip = append(skip, id)
	}
	q := `
SELECT m.match_id,
       m.opportunity_id,
       COALESCE(o.apply_url, ''),
       m.score,
       COALESCE(o.title, ''),
       COALESCE(o.issuing_entity, ''),
       COALESCE(o.slug, '')
FROM candidate_matches m
JOIN opportunities o ON o.canonical_id = m.opportunity_id
  AND COALESCE(o.status, 'active') = 'active'
  AND COALESCE(o.hidden, false) = false
  AND ` + domain.DeadlineOpenSQL("o.deadline") + `
WHERE m.candidate_id = $1
  AND m.status NOT IN ('overflow', 'dismissed', 'retired')
  AND NOT EXISTS (
    SELECT 1 FROM match_notification_receipts r
     WHERE r.candidate_id = m.candidate_id
       AND r.opportunity_id = m.opportunity_id
       AND r.channel = $2
  )
  AND m.opportunity_id <> ALL($4)
  AND m.score >= $5
ORDER BY m.score DESC, m.created_at DESC
LIMIT $3`
	rows, err := s.db.QueryContext(ctx, q, candidateID, channel, limit, pq.StringArray(skip), AlertFloor(minScore))
	if err != nil {
		return nil, fmt.Errorf("matching: list unseen digest matches: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]DigestMatch, 0, limit)
	for rows.Next() {
		var d DigestMatch
		if err := rows.Scan(&d.MatchID, &d.OpportunityID, &d.ApplyURL, &d.Score, &d.Title, &d.Company, &d.Slug); err != nil {
			return nil, fmt.Errorf("matching: scan unseen digest match: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("matching: list unseen digest matches: %w", err)
	}
	return out, nil
}

// ClaimAlertMatches records an alert receipt for the best of
// opportunityIDs the candidate has not been alerted to and returns them as
// stored (listing title, company, slug and apply link, the match score), best
// first: at most limit, each a current match (not overflow, dismissed or
// retired) scoring at least minScore (AlertFloor) on a live listing. The
// receipt is written before the send, so two alerts racing for one match
// (fan-out redelivery, a manual match, the digest) name it once: the primary
// key (candidate, match, channel) lets one insert win. A failed send gives
// the claim back with ReleaseAlertMatches.
func (s *Store) ClaimAlertMatches(ctx context.Context, candidateID string, opportunityIDs []string, minScore float64, limit int) ([]DigestMatch, error) {
	if limit <= 0 || len(opportunityIDs) == 0 {
		return []DigestMatch{}, nil
	}
	q := `
WITH pick AS (
  SELECT m.match_id, m.opportunity_id, m.score, m.created_at,
         COALESCE(o.apply_url, '') AS apply_url, COALESCE(o.title, '') AS title,
         COALESCE(o.issuing_entity, '') AS company, COALESCE(o.slug, '') AS slug
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
    AND COALESCE(o.status, 'active') = 'active'
    AND COALESCE(o.hidden, false) = false
    AND ` + domain.DeadlineOpenSQL("o.deadline") + `
  WHERE m.candidate_id = $1
    AND m.opportunity_id = ANY($2)
    AND m.status NOT IN ('overflow', 'dismissed', 'retired')
    AND m.score >= $3
    AND NOT EXISTS (
      SELECT 1 FROM match_notification_receipts r
       WHERE r.candidate_id = m.candidate_id
         AND r.opportunity_id = m.opportunity_id
         AND r.channel = $4
    )
  ORDER BY m.score DESC, m.created_at DESC, m.opportunity_id
  LIMIT $5
), claimed AS (
  INSERT INTO match_notification_receipts (candidate_id, match_id, opportunity_id, channel, sent_at)
  SELECT $1, match_id, opportunity_id, $4, now() FROM pick
  ON CONFLICT (candidate_id, match_id, channel) DO NOTHING
  RETURNING opportunity_id
)
SELECT p.match_id, p.opportunity_id, p.apply_url, p.score, p.title, p.company, p.slug
FROM pick p JOIN claimed c ON c.opportunity_id = p.opportunity_id
ORDER BY p.score DESC, p.created_at DESC, p.opportunity_id`
	rows, err := s.db.QueryContext(ctx, q, candidateID, pq.StringArray(opportunityIDs), AlertFloor(minScore), AlertReceiptChannel, limit)
	if err != nil {
		return nil, fmt.Errorf("matching: claim alert matches: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]DigestMatch, 0, limit)
	for rows.Next() {
		var d DigestMatch
		if err := rows.Scan(&d.MatchID, &d.OpportunityID, &d.ApplyURL, &d.Score, &d.Title, &d.Company, &d.Slug); err != nil {
			return nil, fmt.Errorf("matching: claim alert matches: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("matching: claim alert matches: %w", err)
	}
	return out, nil
}

// ClaimTeaserMatch claims, like ClaimAlertMatches, the candidate's best
// unalerted current match scoring at least minScore (AlertFloor) on a live
// listing, found (created) no later than foundBefore and not in skip: the
// one match a free teaser names. ok is false when none qualifies.
func (s *Store) ClaimTeaserMatch(ctx context.Context, candidateID string, minScore float64, foundBefore time.Time, skip []string) (DigestMatch, bool, error) {
	if skip == nil {
		skip = []string{}
	}
	q := `
WITH pick AS (
  SELECT m.match_id, m.opportunity_id, m.score,
         COALESCE(o.apply_url, '') AS apply_url, COALESCE(o.title, '') AS title,
         COALESCE(o.issuing_entity, '') AS company, COALESCE(o.slug, '') AS slug
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
    AND COALESCE(o.status, 'active') = 'active'
    AND COALESCE(o.hidden, false) = false
    AND ` + domain.DeadlineOpenSQL("o.deadline") + `
  WHERE m.candidate_id = $1
    AND m.status NOT IN ('overflow', 'dismissed', 'retired')
    AND m.score >= $2
    AND m.created_at <= $3
    AND m.opportunity_id <> ALL($4)
    AND NOT EXISTS (
      SELECT 1 FROM match_notification_receipts r
       WHERE r.candidate_id = m.candidate_id
         AND r.opportunity_id = m.opportunity_id
         AND r.channel = $5
    )
  ORDER BY m.score DESC, m.created_at DESC, m.opportunity_id
  LIMIT 1
), claimed AS (
  INSERT INTO match_notification_receipts (candidate_id, match_id, opportunity_id, channel, sent_at)
  SELECT $1, match_id, opportunity_id, $5, now() FROM pick
  ON CONFLICT (candidate_id, match_id, channel) DO NOTHING
  RETURNING opportunity_id
)
SELECT p.match_id, p.opportunity_id, p.apply_url, p.score, p.title, p.company, p.slug
FROM pick p JOIN claimed c ON c.opportunity_id = p.opportunity_id`
	var d DigestMatch
	err := s.db.QueryRowContext(ctx, q, candidateID, AlertFloor(minScore), foundBefore, pq.StringArray(skip), AlertReceiptChannel).
		Scan(&d.MatchID, &d.OpportunityID, &d.ApplyURL, &d.Score, &d.Title, &d.Company, &d.Slug)
	if errors.Is(err, sql.ErrNoRows) {
		return DigestMatch{}, false, nil
	}
	if err != nil {
		return DigestMatch{}, false, fmt.Errorf("matching: claim teaser match: %w", err)
	}
	return d, true, nil
}

// ReleaseAlertMatches removes the alert receipts of opportunityIDs, giving
// back a claim whose send failed so a retry can name them.
func (s *Store) ReleaseAlertMatches(ctx context.Context, candidateID string, opportunityIDs []string) error {
	if len(opportunityIDs) == 0 {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `
DELETE FROM match_notification_receipts
 WHERE candidate_id = $1 AND opportunity_id = ANY($2) AND channel = $3`,
		candidateID, pq.StringArray(opportunityIDs), AlertReceiptChannel); err != nil {
		return fmt.Errorf("matching: release alert matches: %w", err)
	}
	return nil
}

// CountStrongMatches counts the candidate's current matches scoring at least
// minScore (AlertFloor) on live listings that no alert has named yet, other
// than exclude: the "more strong matches" a free teaser tells the seeker
// about. Like the free
// shortlist's locked count it does not read match feedback, so rejecting a
// listing never reveals whether it was a match.
func (s *Store) CountStrongMatches(ctx context.Context, candidateID string, minScore float64, exclude []string) (int, error) {
	if exclude == nil {
		exclude = []string{}
	}
	var n int
	err := s.db.QueryRowContext(ctx, `
SELECT count(*)
FROM candidate_matches m
JOIN opportunities o ON o.canonical_id = m.opportunity_id
  AND COALESCE(o.status, 'active') = 'active'
  AND COALESCE(o.hidden, false) = false
  AND `+domain.DeadlineOpenSQL("o.deadline")+`
WHERE m.candidate_id = $1
  AND m.status NOT IN ('overflow', 'dismissed', 'retired')
  AND m.score >= $2
  AND m.opportunity_id <> ALL($3)
  AND NOT EXISTS (
    SELECT 1 FROM match_notification_receipts r
     WHERE r.candidate_id = m.candidate_id
       AND r.opportunity_id = m.opportunity_id
       AND r.channel = $4
  )`,
		candidateID, AlertFloor(minScore), pq.StringArray(exclude), AlertReceiptChannel).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("matching: count strong matches: %w", err)
	}
	return n, nil
}
