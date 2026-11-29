//go:build integration

package howtoapply

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The backlog index is declared on the opportunities model: AutoMigrate
// builds it, and FetchBatch's query (backlogPredicate) is served by it.
func TestBacklogIndexFromModelServesFetchBatch(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunitySourceRecord{}))

	var valid []bool
	require.NoError(t, g.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relname = ?`, BacklogIndexName).Scan(&valid).Error)
	require.Equal(t, []bool{true}, valid)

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
