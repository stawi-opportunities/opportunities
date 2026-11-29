//go:build integration

package jobqueue_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The greenfield crawl schema (models + capability SQL, as the setup Job
// builds it): job_ingest_events is an append-only ledger and canonical
// opportunities require an apply URL.
func TestPostgresPipelineMigration(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)

	var triggers int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_trigger
		WHERE tgrelid = 'job_ingest_events'::regclass
		  AND tgname IN ('job_ingest_events_append_only','job_ingest_events_no_truncate')`).Scan(&triggers))
	require.Equal(t, 2, triggers, "append-only triggers should exist")

	_, err := db.ExecContext(ctx, `INSERT INTO job_ingest_events
		(event_id,ingest_id,variant_id,source_id,event_type,attempt) VALUES ('e1','i1','v1','s1','enqueued',0)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE job_ingest_events SET event_type='changed' WHERE event_id='e1'`)
	require.Error(t, err, "append-only ledger must reject updates")

	_, err = db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id,slug,kind,title,apply_url) VALUES ('o1','role','job','Role','')`)
	require.Error(t, err, "canonical opportunities must require apply_url")
}
