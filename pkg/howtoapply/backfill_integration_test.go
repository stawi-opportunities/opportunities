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
  description text, how_to_apply text, description_raw text, status text not null, hidden bool not null default false,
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
	seedRaw(t, db, id, title, desc, how, "", attrs, firstSeen)
}

func seedRaw(t *testing.T, db *sql.DB, id, title, desc, how, raw, attrs string, firstSeen time.Time) {
	t.Helper()
	if attrs == "" {
		attrs = "{}"
	}
	_, err := db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, how_to_apply, description_raw, status, first_seen_at, attributes)
		VALUES ($1::text, $1::text, 'job', $2, $3, NULLIF($4,''), NULLIF($5,''), 'active', $6, $7::jsonb)`, id, title, desc, how, raw, firstSeen, attrs)
	require.NoError(t, err)
}

func peelState(t *testing.T, db *sql.DB, id string) (desc, how, raw, mark, attempts string) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT COALESCE(description,''), COALESCE(how_to_apply,''), COALESCE(description_raw,''),
		COALESCE(attributes->>'how_to_apply_peel',''), COALESCE(attributes->>'how_to_apply_peel_attempts','')
		FROM opportunities WHERE canonical_id=$1`, id).Scan(&desc, &how, &raw, &mark, &attempts))
	return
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

const placeholder = "<p>Full details for this listing are being prepared and will appear shortly.</p>"

// A held listing is peeled from its private raw text: the peel publishes the
// public part and clears the raw copy.
func TestBackfill_PeelsHeldRowsFromTheRawText(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "held", "Engineer", placeholder, "", body+"To apply, email jobs@example.test.", `{"how_to_apply_peel":"pending"}`, time.Now())

	res, err := howtoapply.Run(ctx, db, &splitPeeler{}, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err)
	require.Equal(t, 1, res.Peeled)
	desc, how, raw, mark, _ := peelState(t, db, "held")
	require.Equal(t, strings.TrimSpace(body), desc)
	require.Equal(t, "To apply, email jobs@example.test.", how)
	require.Empty(t, raw)
	require.Equal(t, "ok", mark)
}

// Edited rows (stale) are re-peeled before new listings, whatever their age.
func TestBackfill_EditedRowsFirst(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	now := time.Now()
	seedRaw(t, db, "edited-old", "Engineer", strings.TrimSpace(body), "Email old@example.test", body+"To apply, email new@example.test.",
		`{"how_to_apply_peel":"stale"}`, now.Add(-90*24*time.Hour))
	for i := range 3 {
		seedRaw(t, db, fmt.Sprintf("new-%d", i), "Engineer", placeholder, "", body+"To apply, write in.", `{"how_to_apply_peel":"pending"}`, now.Add(-time.Duration(i)*time.Minute))
	}

	_, err := howtoapply.Run(ctx, db, &splitPeeler{}, howtoapply.BackfillOptions{Limit: 1})
	require.NoError(t, err)
	_, how, raw, mark, _ := peelState(t, db, "edited-old")
	require.Equal(t, "To apply, email new@example.test.", how, "the edit is re-peeled first")
	require.Empty(t, raw)
	require.Equal(t, "ok", mark)
	require.Equal(t, 3, pendingCount(t, db))
}

func pendingCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM opportunities WHERE attributes->>'how_to_apply_peel'='pending'`).Scan(&n))
	return n
}

// A row that keeps failing is given up after MaxAttempts and leaves the
// backlog; a held row keeps its placeholder.
func TestBackfill_GivesUpAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "bad", "bad listing", placeholder, "", body+"To apply, write in.", `{"how_to_apply_peel":"pending"}`, time.Now())
	peeler := &splitPeeler{}
	expireCooldown := func() {
		_, err := db.Exec(`UPDATE opportunities SET attributes = attributes - 'how_to_apply_peel_failed_at'`)
		require.NoError(t, err)
	}
	for i := 1; i <= 3; i++ {
		res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 5, MaxAttempts: 3})
		require.NoError(t, err)
		require.Equal(t, 1, res.Failed, "attempt %d", i)
		expireCooldown()
	}
	desc, _, raw, mark, attempts := peelState(t, db, "bad")
	require.Equal(t, "failed", mark)
	require.Equal(t, "3", attempts)
	require.Equal(t, placeholder, desc, "a held row stays held")
	require.NotEmpty(t, raw)

	res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 5, MaxAttempts: 3})
	require.NoError(t, err)
	require.Zero(t, res.Scanned, "a given-up row is not retried")
	require.EqualValues(t, 3, peeler.calls.Load())
}

// editingPeeler simulates a recrawl storing a newer edit while the model runs.
type editingPeeler struct {
	splitPeeler
	db *sql.DB
}

func (p *editingPeeler) PeelHowToApply(ctx context.Context, title, kind, desc string) (string, string, error) {
	if _, err := p.db.ExecContext(ctx, `UPDATE opportunities SET description_raw = description_raw || ' Updated.'`); err != nil {
		return "", "", err
	}
	return p.splitPeeler.PeelHowToApply(ctx, title, kind, desc)
}

// A peel result for text that a recrawl replaced meanwhile is dropped; the
// newer text stays queued.
func TestBackfill_DoesNotOverwriteANewerEdit(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "held", "Engineer", placeholder, "", body+"To apply, email jobs@example.test.", `{"how_to_apply_peel":"pending"}`, time.Now())

	_, err := howtoapply.Run(ctx, db, &editingPeeler{db: db}, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err)
	desc, how, raw, mark, _ := peelState(t, db, "held")
	require.Equal(t, placeholder, desc)
	require.Empty(t, how)
	require.Contains(t, raw, "Updated.")
	require.Equal(t, "pending", mark)
}

func TestCountBacklog(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	now := time.Now()
	seedRaw(t, db, "p1", "Engineer", placeholder, "", body, `{"how_to_apply_peel":"pending"}`, now)
	seedRaw(t, db, "p2", "Engineer", placeholder, "", body, `{"how_to_apply_peel":"pending"}`, now)
	seedRaw(t, db, "s1", "Engineer", body, "Email us", body+" edited", `{"how_to_apply_peel":"stale"}`, now)
	seed(t, db, "legacy", "Engineer", body, "", "", now)
	seed(t, db, "inline-peeled", "Engineer", body, "Email us", "", now)
	seed(t, db, "done", "Engineer", body, "Email us", `{"how_to_apply_peel":"ok"}`, now)
	seed(t, db, "failed", "Engineer", body, "", `{"how_to_apply_peel":"failed"}`, now)

	b, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.Equal(t, howtoapply.Backlog{Pending: 2, Stale: 1, Legacy: 1}, b)
}
