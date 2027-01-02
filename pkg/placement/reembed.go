package placement

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// Re-embed outbox: a writer that changes a placement persona outside a
// rebuild (a data fixture) queues the candidate here, and the runtime
// worker rebuilds the persona and its match vector, so matching never keeps
// a vector built from text that is gone.

const (
	reembedLease      = 5 * time.Minute
	reembedAttempts   = 6
	reembedRetryBase  = time.Minute
	reembedRetryCap   = 6 * time.Hour
	reembedRetained   = 30 * 24 * time.Hour
	reembedBatchLimit = 50
)

var reembedOutbox = leasedoutbox.Table{
	Name:        matching.PlacementReembedOutboxRecord{}.TableName(),
	MaxAttempts: reembedAttempts,
}

// ErrNothingToEmbed tells the worker a candidate has no material to embed;
// the row is settled rather than retried.
var ErrNothingToEmbed = errors.New("placement: nothing to embed")

// EnqueueReembed queues one rebuild for candidateID and reason. Queuing the
// same pair again is a no-op.
func EnqueueReembed(db *gorm.DB, candidateID, reason string) error {
	err := db.Exec(`
INSERT INTO placement_reembed_outbox (id, candidate_id, dedupe_key, reason, status, next_attempt_at)
VALUES (?, ?, ?, ?, ?, now())
ON CONFLICT (dedupe_key) DO NOTHING`,
		xid.New().String(), candidateID, candidateID+"|"+reason, reason, leasedoutbox.Pending).Error
	if err != nil {
		return fmt.Errorf("placement: enqueue re-embed: %w", err)
	}
	return nil
}

// ReembedWorker drains the re-embed outbox.
type ReembedWorker struct {
	DB func(ctx context.Context, readOnly bool) *gorm.DB
	// Reembed rebuilds one candidate's persona and vector.
	Reembed func(ctx context.Context, candidateID string) error
}

// DrainDue rebuilds up to limit due candidates and returns how many it
// finished. Concurrent workers (replicas) never take the same row; a failed
// rebuild is retried with backoff.
func (w *ReembedWorker) DrainDue(ctx context.Context, limit int) (int, error) {
	if w == nil || w.DB == nil || w.Reembed == nil {
		return 0, nil
	}
	db := w.DB(ctx, false).WithContext(ctx)
	token := xid.New().String()
	var rows []matching.PlacementReembedOutboxRecord
	if err := reembedOutbox.Claim(db, token, reembedLease, limit, &rows); err != nil {
		return 0, err
	}
	done := 0
	for _, row := range rows {
		if ctx.Err() != nil {
			return done, nil
		}
		if err := reembedOutbox.Renew(db, row.ID, token, reembedLease); err != nil {
			continue // another worker reclaimed it
		}
		err := w.reembed(ctx, row.CandidateID)
		if err != nil && !errors.Is(err, ErrNothingToEmbed) {
			util.Log(ctx).WithError(err).WithField("candidate_id", row.CandidateID).
				Warn("placement: re-embed failed; will retry")
			_ = reembedOutbox.MarkFailed(db, row.ID, token,
				leasedoutbox.Backoff(reembedRetryBase, reembedRetryCap, row.Attempts), nil)
			continue
		}
		if mErr := reembedOutbox.MarkSent(db, row.ID, token, nil); mErr != nil {
			util.Log(ctx).WithError(mErr).WithField("id", row.ID).Warn("placement: re-embed mark sent failed")
			continue
		}
		done++
	}
	return done, nil
}

// reembed runs one rebuild; a panic is turned into an error so it is
// retried like a failure instead of stopping the service's background loops.
func (w *ReembedWorker) reembed(ctx context.Context, candidateID string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("placement: re-embed %s panicked: %v", candidateID, r)
		}
	}()
	return w.Reembed(ctx, candidateID)
}

// ReembedSummary is one re-embed sweep pass's outcome.
type ReembedSummary struct {
	Drained          int
	RetentionDeleted int64
}

const (
	// ReembedBatchLimit is the default maximum queued candidates one sweep
	// pass processes.
	ReembedBatchLimit = reembedBatchLimit
	reembedSweepMax   = 500
)

// Sweep runs one bounded re-embed outbox pass: drain up to limit due
// candidates and delete settled rows past retention. It is the
// Trustage-scheduled replacement for the old in-process loop. Overlapping
// passes are safe through the outbox leases; with no worker configuration it
// is a no-op.
func (w *ReembedWorker) Sweep(ctx context.Context, limit int) (ReembedSummary, error) {
	var sum ReembedSummary
	if w == nil || w.DB == nil || w.Reembed == nil {
		return sum, nil
	}
	if limit <= 0 {
		limit = reembedBatchLimit
	}
	if limit > reembedSweepMax {
		limit = reembedSweepMax
	}
	n, err := w.DrainDue(ctx, limit)
	sum.Drained = n
	if err != nil {
		return sum, err
	}
	res := w.DB(ctx, false).WithContext(ctx).Exec(
		`DELETE FROM placement_reembed_outbox WHERE status IN (?, ?) AND modified_at < now() - make_interval(secs => ?)`,
		leasedoutbox.Sent, leasedoutbox.Failed, reembedRetained.Seconds())
	if res.Error != nil {
		if ctx.Err() == nil {
			util.Log(ctx).WithError(res.Error).Warn("placement: re-embed outbox retention sweep failed")
		}
		return sum, nil
	}
	sum.RetentionDeleted = res.RowsAffected
	return sum, nil
}
