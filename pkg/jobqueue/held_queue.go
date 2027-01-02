package jobqueue

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Held queues, as the held-listing gauges label them.
const (
	// HeldQueuePosts is free posts waiting for a moderator (the admin
	// "Posts to review" queue).
	HeldQueuePosts = "posts"
	// HeldQueueCrawled is crawled listings held for review (suspected
	// scams or discriminatory ads).
	HeldQueueCrawled = "crawled"
)

// heldPredicate is a listing held for review; HeldQueueIndex and the
// held_at trigger repeat it.
const heldPredicate = `hidden AND hidden_reason LIKE 'held:%'`

// HeldQueueIndex serves HeldQueueStats: a partial index on the held
// listings only, built CONCURRENTLY by the matching setup Job.
const HeldQueueIndex = "opportunities_held_at_idx"

// HeldQueueIndexDDL builds HeldQueueIndex.
const HeldQueueIndexDDL = `CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + HeldQueueIndex +
	` ON opportunities (source_id, held_at) WHERE ` + heldPredicate

// SupersededHeldQueueIndex is the earlier held-listing index (on
// created_at), dropped by the matching setup Job.
const SupersededHeldQueueIndex = "opportunities_held_idx"

// heldAtFunctionDDL is the trigger function. Replacing a function takes no
// lock on the table.
const heldAtFunctionDDL = `CREATE OR REPLACE FUNCTION opportunities_held_at() RETURNS trigger AS $body$
BEGIN
	IF NEW.hidden AND NEW.hidden_reason LIKE 'held:%' THEN
		IF TG_OP = 'UPDATE' AND OLD.hidden AND OLD.hidden_reason LIKE 'held:%' THEN
			NEW.held_at := COALESCE(OLD.held_at, NEW.held_at, now());
		ELSE
			NEW.held_at := now();
		END IF;
	ELSE
		NEW.held_at := NULL;
	END IF;
	RETURN NEW;
END;
$body$ LANGUAGE plpgsql`

// heldAtTriggerName is the trigger on opportunities.
const heldAtTriggerName = "opportunities_held_at"

// heldAtTriggerDDL creates the trigger. Creating a trigger locks the table
// against writes, so EnsureHeldAt creates it only when it is missing (OR
// REPLACE: a concurrent setup Job that created it first is no error).
const heldAtTriggerDDL = `CREATE OR REPLACE TRIGGER ` + heldAtTriggerName + `
	BEFORE INSERT OR UPDATE OF hidden, hidden_reason, held_at ON opportunities
	FOR EACH ROW EXECUTE FUNCTION opportunities_held_at()`

// HeldAtBackfillBatch bounds one backfill statement.
const HeldAtBackfillBatch = 500

// heldAtBackfillSQL gives up to HeldAtBackfillBatch listings held before
// held_at existed their creation time (a post is held when it is created).
// The subquery matches HeldQueueIndex (held rows with a NULL held_at), so
// after the index build it reads the index, not the catalog. Idempotent.
const heldAtBackfillSQL = `UPDATE opportunities SET held_at = created_at WHERE canonical_id IN (
	SELECT canonical_id FROM opportunities WHERE ` + heldPredicate + ` AND held_at IS NULL LIMIT ?)`

// EnsureHeldAt keeps opportunities.held_at (OpportunityRecord.HeldAt) with
// a trigger, which gorm cannot express: a row that turns held gets now();
// one that stays held keeps its time (or, before it had one, the time
// written with the update, which is how BackfillHeldAt fills existing
// holds); one that is not held has none. The trigger fires only when a
// write names hidden, hidden_reason or held_at, the only columns that
// change it.
//
// The function is replaced on every run (no table lock). The trigger is
// created only when missing, in its own short transaction that gives up
// after 5s waiting for the table lock (a busy table fails the setup Job,
// to be retried, instead of queueing every write behind it). Setup only
// (and test databases built by AutoMigrate).
func EnsureHeldAt(db *gorm.DB) error {
	if err := db.Exec(heldAtFunctionDDL).Error; err != nil {
		return fmt.Errorf("held_at: trigger function: %w", err)
	}
	var exists bool
	if err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_trigger
		WHERE tgname = ? AND tgrelid = 'opportunities'::regclass AND NOT tgisinternal)`, heldAtTriggerName).
		Scan(&exists).Error; err != nil {
		return fmt.Errorf("held_at: look up trigger: %w", err)
	}
	if exists {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL lock_timeout = '5s'`).Error; err != nil {
			return fmt.Errorf("held_at: lock timeout: %w", err)
		}
		if err := tx.Exec(heldAtTriggerDDL).Error; err != nil {
			return fmt.Errorf("held_at: trigger: %w", err)
		}
		return nil
	})
}

// BackfillHeldAt fills held_at on listings held before it existed, in
// statements of HeldAtBackfillBatch rows, each its own short transaction,
// so no lock on the catalog is held for the whole pass. Run it after the
// trigger (EnsureHeldAt) and HeldQueueIndex exist. Idempotent.
func BackfillHeldAt(ctx context.Context, db *gorm.DB) error {
	db = db.WithContext(ctx)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res := db.Exec(heldAtBackfillSQL, HeldAtBackfillBatch)
		if res.Error != nil {
			return fmt.Errorf("held_at: backfill: %w", res.Error)
		}
		if res.RowsAffected < HeldAtBackfillBatch {
			return nil
		}
	}
}

// HeldQueueStat is one held queue: how many listings wait in it and when
// the one waiting longest was held.
type HeldQueueStat struct {
	Queue  string
	Count  int64
	Oldest time.Time
}

// heldQueues are the held queues and how each is told apart.
var heldQueues = []struct{ queue, where string }{
	{HeldQueuePosts, "source_id = ?"},
	{HeldQueueCrawled, "source_id IS DISTINCT FROM ?"},
}

// HeldQueueStats reads every non-empty held queue (an empty one is absent):
// a count and the oldest held_at of each, both on HeldQueueIndex.
func HeldQueueStats(ctx context.Context, db *gorm.DB) ([]HeldQueueStat, error) {
	db = db.WithContext(ctx)
	out := make([]HeldQueueStat, 0, len(heldQueues))
	for _, q := range heldQueues {
		var n int64
		if err := db.Table("opportunities").Where(heldPredicate).Where(q.where, EmployerSourceID).
			Count(&n).Error; err != nil {
			return nil, fmt.Errorf("held queue %s: count: %w", q.queue, err)
		}
		if n == 0 {
			continue
		}
		var oldest []time.Time
		if err := db.Table("opportunities").Where(heldPredicate).Where(q.where, EmployerSourceID).
			Where("held_at IS NOT NULL").Order("held_at").Limit(1).Pluck("held_at", &oldest).Error; err != nil {
			return nil, fmt.Errorf("held queue %s: oldest: %w", q.queue, err)
		}
		st := HeldQueueStat{Queue: q.queue, Count: n}
		if len(oldest) == 1 {
			st.Oldest = oldest[0].UTC()
		}
		out = append(out, st)
	}
	return out, nil
}
