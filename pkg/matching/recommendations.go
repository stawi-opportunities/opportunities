package matching

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Discovery policy defaults and caps. The effective active-job limit is
// stored per candidate on candidate_profiles.active_job_limit; the server cap
// is configuration (ACTIVE_JOB_LIMIT_MAX), not a database value.
const (
	DefaultActiveJobLimit    = 1
	MinActiveJobLimit        = 1
	DefaultActiveJobLimitMax = 5
)

// Recommendation statuses. A pending row is the one recommendation awaiting
// the candidate's decision; it holds the single pending slot.
const (
	RecommendationPending    = "pending"
	RecommendationProgressed = "progressed"
	RecommendationReleased   = "released"
	RecommendationExpired    = "expired"
)

// NormalizeActiveJobLimitMax makes an out-of-range configured cap usable:
// the server cap is at least 1.
func NormalizeActiveJobLimitMax(v int) int {
	if v < MinActiveJobLimit {
		return MinActiveJobLimit
	}
	return v
}

// NormalizeActiveJobLimit makes a stored or requested limit at least 1.
func NormalizeActiveJobLimit(v int) int {
	if v < MinActiveJobLimit {
		return DefaultActiveJobLimit
	}
	return v
}

const activeJobTerminalStatusSQL = `('dismissed','accepted','rejected','withdrawn')`
const activeJobTerminalSeekerStageSQL = `('hired','rejected')`

// activeJobsCountSQL counts distinct open jobs the candidate has saved or has
// a non-terminal application for. A job with a terminal application is not
// active even if it is still starred; closed, hidden and expired listings do
// not occupy a slot.
var activeJobsCountSQL = `
WITH jobs AS (
  SELECT s.opportunity_id
    FROM candidate_saved_jobs s
   WHERE s.candidate_id = $1
  UNION
  SELECT a.opportunity_id
    FROM applications a
   WHERE a.candidate_id = $1
     AND a.status NOT IN ` + activeJobTerminalStatusSQL + `
     AND COALESCE(a.seeker_stage, '') NOT IN ` + activeJobTerminalSeekerStageSQL + `
)
SELECT count(*)
  FROM jobs j
  JOIN opportunities o ON o.canonical_id = j.opportunity_id AND ` + OpenListingSQL("o") + `
 WHERE NOT EXISTS (
   SELECT 1 FROM applications ta
    WHERE ta.candidate_id = $1
      AND ta.opportunity_id = j.opportunity_id
      AND (ta.status IN ` + activeJobTerminalStatusSQL + `
           OR COALESCE(ta.seeker_stage, '') IN ` + activeJobTerminalSeekerStageSQL + `)
 )`

var activeInterviewOrOfferSQL = `
SELECT EXISTS (
  SELECT 1 FROM applications a
    JOIN opportunities o ON o.canonical_id = a.opportunity_id AND ` + OpenListingSQL("o") + `
   WHERE a.candidate_id = $1
     AND (a.status IN ('interview','offer')
          OR COALESCE(a.seeker_stage, '') IN ('interview','offer'))
)`

func activeJobLimitQuery() string {
	return `SELECT COALESCE(active_job_limit, 1) FROM candidate_profiles WHERE ` +
		domain.CandidateKeyWhere + ` ` + domain.CandidateKeyPick
}

func expireClosedPendingSQL() string {
	return `
UPDATE candidate_recommendations r
   SET status = CASE WHEN ` + terminalApplicationExistsSQL("r", "r.candidate_id", "r.opportunity_id") + `
                     THEN '` + RecommendationReleased + `' ELSE '` + RecommendationExpired + `' END,
       release_reason = CASE WHEN ` + terminalApplicationExistsSQL("r", "r.candidate_id", "r.opportunity_id") + `
                             THEN 'terminal_outcome' ELSE 'job_closed' END,
       responded_at = now(),
       updated_at = now()
 WHERE r.candidate_id = $1
   AND r.status = '` + RecommendationPending + `'
   AND r.opportunity_id <> ''
   AND (
     (
       NOT EXISTS (
         SELECT 1 FROM opportunities o
          WHERE o.canonical_id = r.opportunity_id AND ` + OpenListingSQL("o") + `
       )
     )
     OR ` + terminalApplicationExistsSQL("r", "r.candidate_id", "r.opportunity_id") + `
   )`
}

func terminalApplicationExistsSQL(alias, candidateExpr, opportunityExpr string) string {
	return `EXISTS (
     SELECT 1 FROM applications ta
      WHERE ta.candidate_id = ` + candidateExpr + `
        AND ta.opportunity_id = ` + opportunityExpr + `
        AND (ta.status IN ` + activeJobTerminalStatusSQL + `
             OR COALESCE(ta.seeker_stage, '') IN ` + activeJobTerminalSeekerStageSQL + `)
   )`
}

// ActiveJobLimit reads the candidate's active-job limit (default 1 when no
// profile row exists).
func (s *Store) ActiveJobLimit(ctx context.Context, candidateID string) (int, error) {
	if s == nil || s.db == nil {
		return DefaultActiveJobLimit, errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return DefaultActiveJobLimit, nil
	}
	var limit int
	err := s.db.QueryRowContext(ctx, activeJobLimitQuery(), candidateID).Scan(&limit)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultActiveJobLimit, nil
	}
	if err != nil {
		return 0, fmt.Errorf("matching: active job limit: %w", err)
	}
	return NormalizeActiveJobLimit(limit), nil
}

// SetActiveJobLimit stores the candidate's active-job limit. Lowering it
// never touches saved jobs or applications; it only pauses new discovery
// until the active count falls below the new limit.
func (s *Store) SetActiveJobLimit(ctx context.Context, candidateID string, limit int) error {
	if s == nil || s.db == nil {
		return errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return ErrNotFound
	}
	res, err := s.db.ExecContext(ctx, `UPDATE candidate_profiles
		SET active_job_limit = $2, updated_at = now()
		WHERE `+domain.CandidateKeyWhere, candidateID, limit)
	if err != nil {
		return fmt.Errorf("matching: set active job limit: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("matching: set active job limit rows: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ActiveJobsCount reports how many jobs currently occupy the candidate's
// active-job slots.
func (s *Store) ActiveJobsCount(ctx context.Context, candidateID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return 0, nil
	}
	var n int
	if err := s.db.QueryRowContext(ctx, activeJobsCountSQL, candidateID).Scan(&n); err != nil {
		return 0, fmt.Errorf("matching: active jobs count: %w", err)
	}
	return n, nil
}

func activeJobsCountTx(ctx context.Context, tx *sql.Tx, candidateID string) (int, error) {
	var n int
	if err := tx.QueryRowContext(ctx, activeJobsCountSQL, candidateID).Scan(&n); err != nil {
		return 0, fmt.Errorf("matching: active jobs count: %w", err)
	}
	return n, nil
}

func activeJobLimitTx(ctx context.Context, tx *sql.Tx, candidateID string) (int, error) {
	var limit int
	err := tx.QueryRowContext(ctx, activeJobLimitQuery(), candidateID).Scan(&limit)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultActiveJobLimit, nil
	}
	if err != nil {
		return 0, fmt.Errorf("matching: active job limit: %w", err)
	}
	return NormalizeActiveJobLimit(limit), nil
}

func hasActiveInterviewOrOfferTx(ctx context.Context, tx *sql.Tx, candidateID string) (bool, error) {
	var active bool
	if err := tx.QueryRowContext(ctx, activeInterviewOrOfferSQL, candidateID).Scan(&active); err != nil {
		return false, fmt.Errorf("matching: active interview/offer: %w", err)
	}
	return active, nil
}

func lockDiscoveryTx(ctx context.Context, tx *sql.Tx, candidateID string) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('candidate_discovery:' || $1::text, 0))`, candidateID); err != nil {
		return fmt.Errorf("matching: lock discovery: %w", err)
	}
	return nil
}

func expireClosedPendingForCandidate(ctx context.Context, tx *sql.Tx, candidateID string) error {
	if _, err := tx.ExecContext(ctx, expireClosedPendingSQL(), candidateID); err != nil {
		return fmt.Errorf("matching: expire closed recommendations: %w", err)
	}
	return nil
}

func discoveryEligibleTx(ctx context.Context, tx *sql.Tx, candidateID string) (bool, error) {
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM candidate_recommendations WHERE candidate_id = $1 AND status = '`+RecommendationPending+`'
	)`, candidateID).Scan(&pending); err != nil {
		return false, fmt.Errorf("matching: pending recommendation: %w", err)
	}
	if pending {
		return false, nil
	}
	limit, err := activeJobLimitTx(ctx, tx, candidateID)
	if err != nil {
		return false, err
	}
	active, err := activeJobsCountTx(ctx, tx, candidateID)
	if err != nil {
		return false, err
	}
	if active >= limit {
		return false, nil
	}
	busy, err := hasActiveInterviewOrOfferTx(ctx, tx, candidateID)
	if err != nil {
		return false, err
	}
	return !busy, nil
}

func listingOpenTx(ctx context.Context, tx *sql.Tx, opportunityID string) (bool, error) {
	if opportunityID == "" {
		return true, nil
	}
	var open bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM opportunities o WHERE o.canonical_id = $1 AND `+OpenListingSQL("o")+`
	)`, opportunityID).Scan(&open)
	if err != nil {
		return false, fmt.Errorf("matching: listing open: %w", err)
	}
	return open, nil
}

// EligibleForDiscovery reports whether the candidate may receive another
// automated job recommendation right now: no pending recommendation, active
// jobs below the candidate's limit, and no active interview/offer.
func (s *Store) EligibleForDiscovery(ctx context.Context, candidateID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("matching: discovery eligibility begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockDiscoveryTx(ctx, tx, candidateID); err != nil {
		return false, err
	}
	if err := expireClosedPendingForCandidate(ctx, tx, candidateID); err != nil {
		return false, err
	}
	ok, err := discoveryEligibleTx(ctx, tx, candidateID)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("matching: discovery eligibility commit: %w", err)
	}
	return ok, nil
}

// ReserveRecommendation atomically claims the candidate's single pending
// recommendation slot when the active-job policy allows a new offer. The
// opportunity may be empty when reserving room for a delayed alert whose
// match is chosen at delivery; ConfirmRecommendation binds it to the job.
func (s *Store) ReserveRecommendation(ctx context.Context, candidateID, opportunityID, matchID, batchID string) (string, bool, error) {
	if s == nil || s.db == nil {
		return "", false, errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return "", false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, fmt.Errorf("matching: reserve recommendation begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockDiscoveryTx(ctx, tx, candidateID); err != nil {
		return "", false, err
	}
	if err := expireClosedPendingForCandidate(ctx, tx, candidateID); err != nil {
		return "", false, err
	}
	ok, err := discoveryEligibleTx(ctx, tx, candidateID)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	open, err := listingOpenTx(ctx, tx, opportunityID)
	if err != nil {
		return "", false, err
	}
	if !open {
		return "", false, nil
	}
	id, err := insertRecommendationTx(ctx, tx, candidateID, opportunityID, matchID, batchID)
	if err != nil {
		return "", false, err
	}
	if id == "" {
		return "", false, nil
	}
	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("matching: reserve recommendation commit: %w", err)
	}
	return id, true, nil
}

// EnsureRecommendation resumes an existing pending reservation when it is
// still valid, or creates a new one. It is used when delivering a queued
// alert (retries and alerts queued before this policy existed).
func (s *Store) EnsureRecommendation(ctx context.Context, existingID, candidateID, batchID string) (string, bool, error) {
	if s == nil || s.db == nil {
		return "", false, errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return "", false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, fmt.Errorf("matching: ensure recommendation begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockDiscoveryTx(ctx, tx, candidateID); err != nil {
		return "", false, err
	}
	if err := expireClosedPendingForCandidate(ctx, tx, candidateID); err != nil {
		return "", false, err
	}
	if existingID != "" {
		var found string
		err := tx.QueryRowContext(ctx, `SELECT id FROM candidate_recommendations
			WHERE id = $1 AND candidate_id = $2 AND status = '`+RecommendationPending+`'`, existingID, candidateID).Scan(&found)
		if err == nil {
			// Re-check active slots: a candidate who filled them while the
			// delayed alert waited must not receive it.
			eligible, eErr := eligibleForResumeTx(ctx, tx, candidateID, existingID)
			if eErr != nil {
				return "", false, eErr
			}
			if !eligible {
				return "", false, nil
			}
			if err := tx.Commit(); err != nil {
				return "", false, fmt.Errorf("matching: ensure recommendation commit: %w", err)
			}
			return found, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", false, fmt.Errorf("matching: ensure recommendation lookup: %w", err)
		}
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM candidate_recommendations WHERE candidate_id = $1 AND status = '`+RecommendationPending+`'
	)`, candidateID).Scan(&pending); err != nil {
		return "", false, fmt.Errorf("matching: pending recommendation: %w", err)
	}
	if pending {
		return "", false, nil
	}
	ok, err := discoveryEligibleTx(ctx, tx, candidateID)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	id, err := insertRecommendationTx(ctx, tx, candidateID, "", "", batchID)
	if err != nil {
		return "", false, err
	}
	if id == "" {
		return "", false, nil
	}
	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("matching: ensure recommendation commit: %w", err)
	}
	return id, true, nil
}

func eligibleForResumeTx(ctx context.Context, tx *sql.Tx, candidateID, recommendationID string) (bool, error) {
	limit, err := activeJobLimitTx(ctx, tx, candidateID)
	if err != nil {
		return false, err
	}
	active, err := activeJobsCountTx(ctx, tx, candidateID)
	if err != nil {
		return false, err
	}
	if active >= limit {
		return false, nil
	}
	busy, err := hasActiveInterviewOrOfferTx(ctx, tx, candidateID)
	if err != nil {
		return false, err
	}
	if busy {
		return false, nil
	}
	// A placeholder has no listing yet; one already attached must still be open.
	var oppID string
	if err := tx.QueryRowContext(ctx, `SELECT opportunity_id FROM candidate_recommendations WHERE id = $1 AND candidate_id = $2`,
		recommendationID, candidateID).Scan(&oppID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("matching: resume recommendation: %w", err)
	}
	return listingOpenTx(ctx, tx, oppID)
}

func insertRecommendationTx(ctx context.Context, tx *sql.Tx, candidateID, opportunityID, matchID, batchID string) (string, error) {
	rec := &CandidateRecommendationRecord{
		ID:            domain.NewID(),
		CandidateID:   candidateID,
		OpportunityID: opportunityID,
		MatchID:       matchID,
		BatchID:       batchID,
		Status:        RecommendationPending,
		OfferedAt:     time.Now().UTC(),
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO candidate_recommendations
  (id, candidate_id, opportunity_id, match_id, batch_id, status, offered_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $7)
ON CONFLICT DO NOTHING`,
		rec.ID, rec.CandidateID, rec.OpportunityID, rec.MatchID, rec.BatchID, rec.Status, rec.OfferedAt)
	if err != nil {
		return "", fmt.Errorf("matching: insert recommendation: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", fmt.Errorf("matching: insert recommendation rows: %w", err)
	}
	if n == 0 {
		return "", nil
	}
	return rec.ID, nil
}

// ConfirmRecommendation binds a pending reservation to the job chosen for
// delivery and re-checks the active-job policy. A false result means the
// reservation is no longer eligible and the caller must not send the alert.
func (s *Store) ConfirmRecommendation(ctx context.Context, id, candidateID, opportunityID, matchID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("matching: db is nil")
	}
	if strings.TrimSpace(id) == "" || strings.TrimSpace(candidateID) == "" {
		return false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("matching: confirm recommendation begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockDiscoveryTx(ctx, tx, candidateID); err != nil {
		return false, err
	}
	if err := expireClosedPendingForCandidate(ctx, tx, candidateID); err != nil {
		return false, err
	}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM candidate_recommendations WHERE id = $1 AND candidate_id = $2`,
		id, candidateID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("matching: confirm recommendation read: %w", err)
	}
	if status != RecommendationPending {
		return false, nil
	}
	eligible, err := eligibleForResumeTx(ctx, tx, candidateID, id)
	if err != nil {
		return false, err
	}
	if !eligible {
		return false, nil
	}
	open, err := listingOpenTx(ctx, tx, opportunityID)
	if err != nil {
		return false, err
	}
	if !open {
		return false, nil
	}
	res, err := tx.ExecContext(ctx, `UPDATE candidate_recommendations
		SET opportunity_id = $3, match_id = $4, offered_at = now(), updated_at = now()
		WHERE id = $1 AND candidate_id = $2 AND status = '`+RecommendationPending+`'`, id, candidateID, opportunityID, matchID)
	if err != nil {
		return false, fmt.Errorf("matching: confirm recommendation update: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("matching: confirm recommendation rows: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("matching: confirm recommendation commit: %w", err)
	}
	return true, nil
}

// ReleaseRecommendation moves one pending recommendation out of the pending
// slot. status defaults to released; reason records why.
func (s *Store) ReleaseRecommendation(ctx context.Context, id, status, reason string) error {
	if s == nil || s.db == nil {
		return errors.New("matching: db is nil")
	}
	if strings.TrimSpace(id) == "" {
		return nil
	}
	if status == "" || status == RecommendationPending {
		status = RecommendationReleased
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE candidate_recommendations
		SET status = $2, release_reason = $3, responded_at = COALESCE(responded_at, now()), updated_at = now()
		WHERE id = $1 AND status = '`+RecommendationPending+`'`, id, status, reason); err != nil {
		return fmt.Errorf("matching: release recommendation: %w", err)
	}
	return nil
}

// ReleasePendingForOpportunity clears the candidate's pending recommendation
// when they progress, release or finish the offered job (an empty
// opportunityID releases any pending recommendation for the candidate).
func (s *Store) ReleasePendingForOpportunity(ctx context.Context, candidateID, opportunityID, status, reason string) error {
	if s == nil || s.db == nil {
		return errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return nil
	}
	if status == "" || status == RecommendationPending {
		status = RecommendationReleased
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE candidate_recommendations
		SET status = $3, release_reason = $4, responded_at = COALESCE(responded_at, now()), updated_at = now()
		WHERE candidate_id = $1 AND status = '`+RecommendationPending+`'
		  AND ($2 = '' OR opportunity_id = $2)`, candidateID, opportunityID, status, reason); err != nil {
		return fmt.Errorf("matching: release pending recommendation: %w", err)
	}
	return nil
}

// PendingRecommendation returns the candidate's single pending recommendation
// (nil when none). A recommendation whose listing has closed is expired first.
func (s *Store) PendingRecommendation(ctx context.Context, candidateID string) (*CandidateRecommendationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("matching: db is nil")
	}
	if strings.TrimSpace(candidateID) == "" {
		return nil, nil
	}
	if _, err := s.db.ExecContext(ctx, expireClosedPendingSQL(), candidateID); err != nil {
		return nil, fmt.Errorf("matching: expire closed recommendations: %w", err)
	}
	var rec CandidateRecommendationRecord
	var responded sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT id, candidate_id, opportunity_id, match_id, batch_id, status,
       offered_at, responded_at, release_reason, created_at, updated_at
  FROM candidate_recommendations
 WHERE candidate_id = $1 AND status = '`+RecommendationPending+`'
 ORDER BY offered_at DESC
 LIMIT 1`, candidateID).Scan(
		&rec.ID, &rec.CandidateID, &rec.OpportunityID, &rec.MatchID, &rec.BatchID, &rec.Status,
		&rec.OfferedAt, &responded, &rec.ReleaseReason, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("matching: pending recommendation: %w", err)
	}
	if responded.Valid {
		t := responded.Time
		rec.RespondedAt = &t
	}
	return &rec, nil
}

// ExpireClosedRecommendations releases pending recommendations whose listing
// has closed or expired (the hourly alert loop calls this). It returns how
// many rows were moved out of pending.
func (s *Store) ExpireClosedRecommendations(ctx context.Context, limit int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("matching: db is nil")
	}
	if limit <= 0 {
		limit = 100
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE candidate_recommendations r
   SET status = CASE WHEN `+terminalApplicationExistsSQL("r", "r.candidate_id", "r.opportunity_id")+`
                     THEN '`+RecommendationReleased+`' ELSE '`+RecommendationExpired+`' END,
       release_reason = CASE WHEN `+terminalApplicationExistsSQL("r", "r.candidate_id", "r.opportunity_id")+`
                             THEN 'terminal_outcome' ELSE 'job_closed' END,
       responded_at = now(),
       updated_at = now()
 WHERE r.id IN (
   SELECT r2.id FROM candidate_recommendations r2
    WHERE r2.status = '`+RecommendationPending+`'
      AND r2.opportunity_id <> ''
      AND (
        NOT EXISTS (
          SELECT 1 FROM opportunities o
           WHERE o.canonical_id = r2.opportunity_id AND `+OpenListingSQL("o")+`
        )
        OR `+terminalApplicationExistsSQL("r2", "r2.candidate_id", "r2.opportunity_id")+`
      )
    ORDER BY r2.offered_at
    LIMIT $1
 )`, limit)
	if err != nil {
		return 0, fmt.Errorf("matching: expire closed recommendations: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("matching: expire closed recommendations rows: %w", err)
	}
	return n, nil
}
