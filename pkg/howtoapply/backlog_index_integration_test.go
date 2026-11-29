//go:build integration

package howtoapply

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The backlog index builds CONCURRENTLY (outside a transaction), is
// idempotent, replaces an invalid leftover, and serves FetchBatch's query.
func TestEnsureBacklogIndex(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	_, err := db.Exec(`CREATE TABLE opportunities (canonical_id varchar(20) primary key, slug text, kind text not null, title text not null,
		description text, how_to_apply text, description_raw text, status text not null, hidden bool not null default false,
		first_seen_at timestamptz not null, attributes jsonb not null default '{}', updated_at timestamptz not null default now())`)
	require.NoError(t, err)

	require.NoError(t, EnsureBacklogIndex(ctx, db))
	require.NoError(t, EnsureBacklogIndex(ctx, db), "idempotent")
	require.True(t, indexValid(t, db))

	// A CONCURRENTLY build that died part-way leaves the index invalid.
	_, err = db.Exec(`UPDATE pg_index SET indisvalid = false WHERE indexrelid = $1::regclass`, BacklogIndexName)
	require.NoError(t, err)
	require.False(t, indexValid(t, db))
	require.NoError(t, EnsureBacklogIndex(ctx, db))
	require.True(t, indexValid(t, db), "an invalid index is rebuilt")

	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(ctx, `SET enable_seqscan = off`)
	require.NoError(t, err)
	rows, err := conn.QueryContext(ctx, `EXPLAIN `+fetchQuery(false), 25, 80)
	require.NoError(t, err)
	var plan []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, rows.Err())
	require.Contains(t, strings.Join(plan, "\n"), BacklogIndexName, "FetchBatch uses the backlog index")
}

func indexValid(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var ok bool
	require.NoError(t, db.QueryRow(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = $1`, BacklogIndexName).Scan(&ok))
	return ok
}
