package placement

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/background"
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

// drainOnce drains due rows and sweeps settled ones; a panic is logged and
// the loop carries on, so it can never take the other background loops
// (match alerts) down with it.
func (w *ReembedWorker) drainOnce(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			util.Log(ctx).WithField("panic", fmt.Sprint(r)).Error("placement: re-embed drain panicked")
		}
	}()
	for {
		n, err := w.DrainDue(ctx, reembedBatchLimit)
		if err != nil && ctx.Err() == nil {
			util.Log(ctx).WithError(err).Warn("placement: re-embed outbox drain failed")
		}
		if err != nil || n < reembedBatchLimit {
			break
		}
	}
	if err := w.DB(ctx, false).WithContext(ctx).Exec(
		`DELETE FROM placement_reembed_outbox WHERE status IN (?, ?) AND modified_at < now() - make_interval(secs => ?)`,
		leasedoutbox.Sent, leasedoutbox.Failed, reembedRetained.Seconds()).Error; err != nil && ctx.Err() == nil {
		util.Log(ctx).WithError(err).Warn("placement: re-embed outbox retention sweep failed")
	}
}

// Loop drains the outbox every interval and drops settled rows after 30
// days. Register it through background.Option.
func (w *ReembedWorker) Loop(interval time.Duration) background.Loop {
	return background.Loop{Name: "placement-reembed-outbox", Run: func(ctx context.Context) error {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			w.drainOnce(ctx)
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
			}
		}
	}}
}
