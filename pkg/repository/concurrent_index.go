package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/tenancy"
	"gorm.io/gorm"
)

// SystemPrincipalService is the service name of the crawl-plane system
// principal; processes that run the crawl migration allowlist it with
// frame.WithSystemPrincipalAllowGlobal.
const SystemPrincipalService = "opportunities-crawler"

// IngestRunIndex serves the reconcile command's wait on its own crawl: the
// unfinished and dead job_ingest_queue rows of (source_id, crawl_run_id).
// Partial, so it stays small (processed rows are the bulk of the table).
const IngestRunIndex = "idx_job_ingest_queue_source_run_open"

const ingestRunIndexDDL = "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + IngestRunIndex +
	" ON job_ingest_queue (source_id, crawl_run_id)" +
	" WHERE status IN ('pending', 'retry', 'processing', 'dead')"

// ensureConcurrentIndexes builds indexes on hot crawl-plane tables with
// CREATE INDEX CONCURRENTLY, outside the migration transaction: built inside
// it, an index holds a SHARE lock on job_ingest_queue that blocks enqueue,
// claim and ack for the whole build. A valid index returns at once; an
// invalid one left by an interrupted concurrent build is dropped and rebuilt.
func ensureConcurrentIndexes(ctx context.Context, dbPool pool.Pool) error {
	// CONCURRENTLY cannot run in a transaction: run under a match-all system
	// principal so the statements are sent as they are, unbound.
	ctx = tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{
		ServiceName: SystemPrincipalService, Reason: "concurrent index build", AllowGlobal: true,
	})
	db := dbPool.DB(ctx, false)
	if db == nil {
		return errors.New("crawl migrate: no writable connection for index builds")
	}
	valid, exists, err := indexState(db, IngestRunIndex)
	if err != nil || valid {
		return err
	}
	if exists {
		if err := db.Exec("DROP INDEX CONCURRENTLY IF EXISTS " + IngestRunIndex).Error; err != nil {
			return fmt.Errorf("drop invalid %s: %w", IngestRunIndex, err)
		}
	}
	if err := db.Exec(ingestRunIndexDDL).Error; err != nil {
		return fmt.Errorf("create %s: %w", IngestRunIndex, err)
	}
	return nil
}

func indexState(db *gorm.DB, name string) (valid, exists bool, err error) {
	var states []bool
	if err := db.Raw(`SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid WHERE c.relname = ?`,
		name).Scan(&states).Error; err != nil {
		return false, false, fmt.Errorf("index state of %s: %w", name, err)
	}
	if len(states) == 0 {
		return false, false, nil
	}
	return states[0], true, nil
}
