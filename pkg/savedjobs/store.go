// Package savedjobs is the read+write surface for candidate-starred
// opportunities. Backed by the candidate_saved_jobs PostgreSQL table. Sibling
// to pkg/matching/store.go; same raw-sql style for the same reason —
// the queries are aggregate-shaped and don't fit BaseRepository.
package savedjobs

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
)

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// Star marks (candidate, opportunity) as saved. Idempotent: starring
// the same pair twice returns nil with no error.
func (s *Store) Star(ctx context.Context, candidateID, opportunityID string) error {
	const q = `
INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id)
VALUES ($1, $2)
ON CONFLICT (candidate_id, opportunity_id) DO NOTHING
`
	if _, err := s.db.ExecContext(ctx, q, candidateID, opportunityID); err != nil {
		return fmt.Errorf("savedjobs: star: %w", err)
	}
	return nil
}

// StarCapped saves (candidate, opportunity) unless the candidate already
// holds limit saved jobs; it reports whether the pair is saved. Re-starring a
// saved pair always succeeds. A per-candidate transaction lock serialises
// concurrent stars, so the cap holds under races.
func (s *Store) StarCapped(ctx context.Context, candidateID, opportunityID string, limit int) (saved bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("savedjobs: star: begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = dataguard.ClaimSQL(ctx, tx, "candidate_saved_jobs:"+candidateID); err != nil {
		return false, fmt.Errorf("savedjobs: star: claim: %w", err)
	}
	var exists bool
	var count int
	if err = tx.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM candidate_saved_jobs WHERE candidate_id = $1 AND opportunity_id = $2),
       (SELECT count(*) FROM candidate_saved_jobs WHERE candidate_id = $1)`,
		candidateID, opportunityID).Scan(&exists, &count); err != nil {
		return false, fmt.Errorf("savedjobs: star: count: %w", err)
	}
	if !exists {
		if count >= limit {
			return false, tx.Commit()
		}
		if _, err = tx.ExecContext(ctx, `
INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ($1, $2)
ON CONFLICT (candidate_id, opportunity_id) DO NOTHING`, candidateID, opportunityID); err != nil {
			return false, fmt.Errorf("savedjobs: star: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("savedjobs: star: commit: %w", err)
	}
	return true, nil
}

// Unstar removes the (candidate, opportunity) pair. Idempotent: a
// pair that was never starred returns nil.
func (s *Store) Unstar(ctx context.Context, candidateID, opportunityID string) error {
	const q = `DELETE FROM candidate_saved_jobs WHERE candidate_id = $1 AND opportunity_id = $2`
	if _, err := s.db.ExecContext(ctx, q, candidateID, opportunityID); err != nil {
		return fmt.Errorf("savedjobs: unstar: %w", err)
	}
	return nil
}

// ListByCandidate returns the opportunity IDs the candidate has
// starred, most-recent first. Caller joins these against the
// opportunities table to materialise the snapshot — this package
// only knows the star list.
func (s *Store) ListByCandidate(ctx context.Context, candidateID string) ([]string, error) {
	const q = `
SELECT opportunity_id
FROM candidate_saved_jobs
WHERE candidate_id = $1
ORDER BY created_at DESC, opportunity_id
`
	rows, err := s.db.QueryContext(ctx, q, candidateID)
	if err != nil {
		return nil, fmt.Errorf("savedjobs: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0, 16)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("savedjobs: scan: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("savedjobs: rows: %w", err)
	}
	return out, nil
}
