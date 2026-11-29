//go:build integration

package howtoapply_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

const backfillSchema = `
CREATE TABLE opportunities (canonical_id varchar(20) primary key, slug text unique not null, kind text not null, title text not null,
  description text, how_to_apply text, status text not null, hidden bool not null default false,
  first_seen_at timestamptz not null, attributes jsonb not null default '{}', updated_at timestamptz not null default now());`

// splitPeeler splits at "To apply"; titles starting with "bad" fail.
type splitPeeler struct{ calls atomic.Int32 }

func (p *splitPeeler) PeelHowToApply(_ context.Context, title, _, desc string) (string, string, error) {
	p.calls.Add(1)
	if strings.HasPrefix(title, "bad") {
		return "", "", errors.New("inference timeout")
	}
	i := strings.Index(desc, "To apply")
	if i < 0 {
		return desc, "", nil
	}
	return strings.TrimSpace(desc[:i]), strings.TrimSpace(desc[i:]), nil
}

var body = strings.Repeat("Build and run the platform services for our customers. ", 3)

func newBackfillDB(t *testing.T) *sql.DB {
	t.Helper()
	db := testhelpers.PostgresContainerNoMigrate(t, context.Background())
	_, err := db.Exec(backfillSchema)
	require.NoError(t, err)
	return db
}

func seed(t *testing.T, db *sql.DB, id, title, desc, how, attrs string, firstSeen time.Time) {
	t.Helper()
	if attrs == "" {
		attrs = "{}"
	}
	_, err := db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, how_to_apply, status, first_seen_at, attributes)
		VALUES ($1::text, $1::text, 'job', $2, $3, NULLIF($4,''), 'active', $5, $6::jsonb)`, id, title, desc, how, firstSeen, attrs)
	require.NoError(t, err)
}

func unpeeled(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM opportunities WHERE how_to_apply IS NULL AND COALESCE(attributes->>'how_to_apply_peel','') = ''`).Scan(&n))
	return n
}

// Rows with an empty how_to_apply are picked up, each tick stays within its
// limit, and rows already peeled (or marked none) are never peeled again.
func TestBackfill_BoundedTicksAndNoRepeel(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	base := time.Now().Add(-48 * time.Hour)
	for i := range 30 {
		seed(t, db, fmt.Sprintf("row-%02d", i), "Engineer", body+"To apply, email jobs@example.test.", "", "", base.Add(time.Duration(i)*time.Minute))
	}
	// Not candidates: already has how_to_apply, already marked, too short, hidden.
	seed(t, db, "has-how", "Engineer", body, "Email us", "", base)
	seed(t, db, "marked-none", "Engineer", body, "", `{"how_to_apply_peel":"none"}`, base)
	seed(t, db, "marked-ok", "Engineer", body, "", `{"how_to_apply_peel":"ok"}`, base)
	seed(t, db, "short", "Engineer", "Too short.", "", "", base)
	_, err := db.Exec(`UPDATE opportunities SET hidden=true WHERE canonical_id='row-00'`)
	require.NoError(t, err)

	peeler := &splitPeeler{}
	res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25})
	require.NoError(t, err)
	require.Equal(t, 25, res.Scanned, "a tick processes at most Limit rows")
	require.Equal(t, 25, res.Peeled)
	require.EqualValues(t, 25, peeler.calls.Load())

	res, err = howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25})
	require.NoError(t, err)
	require.Equal(t, 4, res.Peeled, "the rest of the 29 visible rows")

	res, err = howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25})
	require.NoError(t, err)
	require.Zero(t, res.Scanned, "nothing left to peel")
	require.EqualValues(t, 29, peeler.calls.Load(), "no row is peeled twice")

	var desc, how, mark string
	require.NoError(t, db.QueryRow(`SELECT description, how_to_apply, attributes->>'how_to_apply_peel' FROM opportunities WHERE canonical_id='row-05'`).Scan(&desc, &how, &mark))
	require.NotContains(t, desc, "jobs@example.test")
	require.Equal(t, "To apply, email jobs@example.test.", how)
	require.Equal(t, "ok", mark)
}

// The newest listings are peeled first: with inline peel off, a fresh listing
// shows its full description until the backfill reaches it.
func TestBackfill_NewestFirst(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seed(t, db, "old", "Engineer", body+"To apply, email old@example.test.", "", "", time.Now().Add(-30*24*time.Hour))
	seed(t, db, "new", "Engineer", body+"To apply, email new@example.test.", "", "", time.Now())

	_, err := howtoapply.Run(ctx, db, &splitPeeler{}, howtoapply.BackfillOptions{Limit: 1})
	require.NoError(t, err)
	var how sql.NullString
	require.NoError(t, db.QueryRow(`SELECT how_to_apply FROM opportunities WHERE canonical_id='new'`).Scan(&how))
	require.True(t, how.Valid, "the newest row is peeled first")
}

// Rows the model keeps failing on are set aside for a while, so they cannot
// fill every tick and starve the rows behind them.
func TestBackfill_FailingRowsDoNotBlockTheQueue(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	now := time.Now()
	for i := range 3 {
		seed(t, db, fmt.Sprintf("bad-%d", i), "bad listing", body+"To apply, write in.", "", "", now.Add(-time.Duration(i)*time.Minute))
	}
	seed(t, db, "good-1", "Engineer", body+"To apply, email a@example.test.", "", "", now.Add(-time.Hour))
	seed(t, db, "good-2", "Engineer", body+"To apply, email b@example.test.", "", "", now.Add(-2*time.Hour))

	peeler := &splitPeeler{}
	res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 3})
	require.NoError(t, err)
	require.Equal(t, 3, res.Failed)

	res, err = howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 3})
	require.NoError(t, err)
	require.Equal(t, 2, res.Peeled, "the next tick reaches the rows behind the failures")
	require.Zero(t, res.Failed)
	require.Equal(t, 3, unpeeled(t, db), "failed rows stay unpeeled, to be retried later")

	// After the cool-off the failed rows are retried.
	_, err = db.Exec(`UPDATE opportunities SET attributes = attributes || jsonb_build_object('how_to_apply_peel_failed_at', to_char((now() - interval '2 hours') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')) WHERE canonical_id LIKE 'bad-%'`)
	require.NoError(t, err)
	res, err = howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 3})
	require.NoError(t, err)
	require.Equal(t, 3, res.Scanned)
}
