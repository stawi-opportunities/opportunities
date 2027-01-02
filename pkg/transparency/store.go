package transparency

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
)

// Store persists daily snapshots in public_transparency_snapshots and reads
// the latest one. Writes are upserts on the unique snapshot_date index, so
// overlapping or retried schedule fires are idempotent without database locks.
type Store struct {
	db *sql.DB
}

// NewStore wraps a *sql.DB.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// Save upserts snap's day row. The payload is the already-suppressed public
// snapshot; raw suppressed values are never written.
func (s *Store) Save(ctx context.Context, snap Snapshot) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("transparency: store unavailable")
	}
	payload, err := json.Marshal(snap)
	if err != nil {
		return fmt.Errorf("transparency: marshal snapshot: %w", err)
	}
	const q = `
INSERT INTO public_transparency_snapshots
  (id, snapshot_date, generated_at, window_days, suppression_threshold, payload, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, now(), now())
ON CONFLICT (snapshot_date) DO UPDATE
SET generated_at = EXCLUDED.generated_at,
    window_days = EXCLUDED.window_days,
    suppression_threshold = EXCLUDED.suppression_threshold,
    payload = EXCLUDED.payload,
    updated_at = now()`
	if _, err := s.db.ExecContext(ctx, q,
		util.IDString(), snap.SnapshotDate, snap.GeneratedAt, snap.WindowDays,
		snap.SuppressionThreshold, string(payload)); err != nil {
		return fmt.Errorf("transparency: save snapshot %s: %w", snap.SnapshotDate, err)
	}
	return nil
}

// Latest returns the most recent persisted snapshot, or found=false when no
// snapshot has been published yet.
func (s *Store) Latest(ctx context.Context) (Snapshot, bool, error) {
	var out Snapshot
	if s == nil || s.db == nil {
		return out, false, fmt.Errorf("transparency: store unavailable")
	}
	var payload []byte
	err := s.db.QueryRowContext(ctx, `
SELECT payload
FROM public_transparency_snapshots
ORDER BY snapshot_date DESC, generated_at DESC
LIMIT 1`).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, fmt.Errorf("transparency: latest snapshot: %w", err)
	}
	if err := json.Unmarshal(payload, &out); err != nil {
		return out, false, fmt.Errorf("transparency: decode latest snapshot: %w", err)
	}
	return out, true, nil
}

// Service computes, suppresses and stores the daily snapshot and reads the
// latest published one.
type Service struct {
	DB         *sql.DB
	Store      *Store
	Now        func() time.Time
	WindowDays int
	Threshold  int64
}

// NewService builds the transparency service over the product database.
func NewService(db *sql.DB) *Service {
	return &Service{
		DB:         db,
		Store:      NewStore(db),
		Now:        time.Now,
		WindowDays: DefaultWindowDays,
		Threshold:  DefaultSuppressionThreshold,
	}
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) windowDays() int {
	if s != nil && s.WindowDays > 0 {
		return s.WindowDays
	}
	return DefaultWindowDays
}

func (s *Service) threshold() int64 {
	if s != nil && s.Threshold > 0 {
		return s.Threshold
	}
	return DefaultSuppressionThreshold
}

// Refresh computes the current snapshot, applies suppression, upserts today's
// row and returns the published snapshot. One synchronous pass per Trustage
// fire; no goroutines, tickers or database locks.
func (s *Service) Refresh(ctx context.Context) (Snapshot, error) {
	if s == nil || s.DB == nil {
		return Snapshot{}, fmt.Errorf("transparency: service unavailable")
	}
	now := s.now()
	windowDays := s.windowDays()
	since := now.Add(-time.Duration(windowDays) * 24 * time.Hour)
	raw, err := Aggregate(ctx, s.DB, since, now)
	if err != nil {
		return Snapshot{}, err
	}
	snap := BuildSnapshot(raw, now.Format("2006-01-02"), now, windowDays, s.threshold())
	if err := s.Store.Save(ctx, snap); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// Latest returns the published snapshot, or found=false when none exists.
func (s *Service) Latest(ctx context.Context) (Snapshot, bool, error) {
	if s == nil || s.Store == nil {
		return Snapshot{}, false, fmt.Errorf("transparency: service unavailable")
	}
	return s.Store.Latest(ctx)
}
