//go:build integration

package howtoapply_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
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
	var reason string
	require.NoError(t, db.QueryRow(`SELECT COALESCE(attributes->>'how_to_apply_peel_error','') FROM opportunities WHERE canonical_id='bad-0'`).Scan(&reason))
	require.Equal(t, "model_error", reason, "the failure reason is kept on the row")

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

const placeholder = jobqueue.HeldPlaceholder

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
// backlog; a held row falls back to an excerpt instead of the placeholder.
func TestBackfill_GivesUpAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "bad", "bad listing", placeholder, "", strings.Repeat(body, 6)+"To apply, write in.", `{"how_to_apply_peel":"pending"}`, time.Now())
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
	require.Equal(t, jobqueue.GivenUpPublic(jobqueue.UnpeeledExcerpt, raw), desc, "a given-up held row publishes its opening, not the placeholder")
	require.True(t, strings.HasPrefix(desc, "<p>Build and run"), desc)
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

// Rollout hazard: an older backfill peeled the placeholder and marked the row
// none while its raw text still waits. The row stays in the backlog and the
// raw text is peeled.
func TestBackfill_RawTextMarkedNoneIsStillPeeled(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "half", "Engineer", placeholder, "", body+"To apply, email jobs@example.test.", `{"how_to_apply_peel":"none"}`, time.Now())

	b, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.EqualValues(t, 1, b.Pending)
	res, err := howtoapply.Run(ctx, db, &splitPeeler{}, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err)
	require.Equal(t, 1, res.Peeled)
	desc, how, raw, mark, _ := peelState(t, db, "half")
	require.Equal(t, strings.TrimSpace(body), desc)
	require.Equal(t, "To apply, email jobs@example.test.", how)
	require.Empty(t, raw)
	require.Equal(t, "ok", mark)
}

// concurrentPeeler records the peak number of peels in flight and how often
// each row was peeled.
type concurrentPeeler struct {
	mu       sync.Mutex
	inFlight int
	peak     int
	seen     map[string]int
}

func (p *concurrentPeeler) PeelHowToApply(_ context.Context, title, _, desc string) (string, string, error) {
	p.mu.Lock()
	p.inFlight++
	p.peak = max(p.peak, p.inFlight)
	p.seen[title]++
	p.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	p.mu.Lock()
	p.inFlight--
	p.mu.Unlock()
	i := strings.Index(desc, "To apply")
	return strings.TrimSpace(desc[:i]), desc[i:], nil
}

// Concurrent ticks (replicas, the background loop and the HTTP tick) claim
// rows with a lease: every row is peeled exactly once, Concurrency rows at a
// time, and no tick exceeds its limit.
func TestBackfill_ConcurrentRunsPeelEachRowOnce(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	for i := range 40 {
		seedRaw(t, db, fmt.Sprintf("r%02d", i), fmt.Sprintf("row-%02d", i), placeholder, "", body+"To apply, email jobs@example.test.",
			`{"how_to_apply_peel":"pending"}`, time.Now().Add(-time.Duration(i)*time.Minute))
	}
	peeler := &concurrentPeeler{seen: map[string]int{}}
	var wg sync.WaitGroup
	results := make([]howtoapply.Result, 3)
	for i := range results {
		wg.Go(func() {
			res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 15, Concurrency: 3})
			assert.NoError(t, err)
			results[i] = res
		})
	}
	wg.Wait()
	total := 0
	for _, r := range results {
		require.LessOrEqual(t, r.Scanned, 15)
		total += r.Peeled
	}
	require.Equal(t, 40, total, "every row peeled")
	require.Len(t, peeler.seen, 40)
	for title, n := range peeler.seen {
		require.Equal(t, 1, n, "%s peeled %d times", title, n)
	}
	require.Greater(t, peeler.peak, 1, "rows are peeled concurrently")
	require.LessOrEqual(t, peeler.peak, 9)
	b, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.Zero(t, b.Total())
}

// A tick never alters the table: it must not queue for ACCESS EXCLUSIVE
// behind readers of the live opportunities table.
func TestBackfill_TickTakesNoTableLock(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "held", "Engineer", placeholder, "", body+"To apply, email jobs@example.test.", `{"how_to_apply_peel":"pending"}`, time.Now())

	reader, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = reader.Rollback() }()
	_, err = reader.ExecContext(ctx, `LOCK TABLE opportunities IN ACCESS SHARE MODE`)
	require.NoError(t, err)

	tickCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := howtoapply.Run(tickCtx, db, &splitPeeler{}, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err, "the tick must not wait for a table lock")
	require.Equal(t, 1, res.Peeled)
}

// Review repro: text padded with newlines or Unicode spaces looked long
// enough to SQL (btrim strips only spaces) but too short to Go, so the row was
// skipped, handed straight back, and re-claimed for the whole tick while the
// real backlog starved. Both sides now measure alike, and a too-short row is
// published and marked done instead of handed back.
func TestBackfill_PaddedShortTextDoesNotStarveTheBacklog(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	now := time.Now()
	short := strings.Repeat("x", 70)
	seedRaw(t, db, "pad-nl", "Engineer", placeholder, "", short+strings.Repeat("\n", 20), `{"how_to_apply_peel":"pending"}`, now)
	seedRaw(t, db, "pad-nbsp", "Engineer", placeholder, "", short+strings.Repeat(" ", 20), `{"how_to_apply_peel":"pending"}`, now.Add(-time.Minute))
	seed(t, db, "pad-legacy", "Engineer", short+strings.Repeat("\t", 20), "", "", now.Add(-2*time.Minute))
	seedRaw(t, db, "good", "Engineer", placeholder, "", body+"To apply, email jobs@example.test.", `{"how_to_apply_peel":"pending"}`, now.Add(-time.Hour))

	peeler := &splitPeeler{}
	res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25, Concurrency: 1})
	require.NoError(t, err)
	require.Equal(t, howtoapply.Result{Scanned: 4, Peeled: 1, Skipped: 3}, res, "each row is taken once")
	require.EqualValues(t, 1, peeler.calls.Load(), "short rows never reach the model")
	_, how, _, mark, _ := peelState(t, db, "good")
	require.Equal(t, "ok", mark)
	require.NotEmpty(t, how)

	for _, id := range []string{"pad-nl", "pad-nbsp"} {
		desc, _, raw, mark, _ := peelState(t, db, id)
		require.Equal(t, "none", mark, id)
		require.Empty(t, raw, id)
		require.True(t, strings.HasPrefix(desc, short), "%s publishes its text: %q", id, desc)
	}
	_, _, _, mark, _ = peelState(t, db, "pad-legacy")
	require.Equal(t, "none", mark)

	res, err = howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25, Concurrency: 1})
	require.NoError(t, err)
	require.Zero(t, res.Scanned, "nothing is handed back")
	b, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.Zero(t, b.Total())
}

// downPeeler is a model endpoint that is down: every call fails at once with
// an availability error.
type downPeeler struct{ calls atomic.Int32 }

func (p *downPeeler) PeelHowToApply(context.Context, string, string, string) (string, string, error) {
	p.calls.Add(1)
	return "", "", fmt.Errorf("extraction: peel how_to_apply: %w", extraction.ErrUnavailable)
}

// Review M7: during an outage every peel fails instantly. Those failures
// say nothing about the rows, so many ticks later no row has used an attempt
// or been cooled down or given up, and each tick stops at the first outage
// instead of walking the backlog.
func TestBackfill_OutageDoesNotBurnAttempts(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	for i := range 30 {
		seedRaw(t, db, fmt.Sprintf("r%02d", i), "Engineer", placeholder, "", body+"To apply, email jobs@example.test.",
			`{"how_to_apply_peel":"pending"}`, time.Now().Add(-time.Duration(i)*time.Minute))
	}
	peeler := &downPeeler{}
	for tick := range 12 {
		res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25, Concurrency: 1, MaxAttempts: 3})
		require.NoError(t, err)
		require.Zero(t, res.Failed, "tick %d: an outage is not a row failure", tick)
		require.Equal(t, res.Scanned, res.Unavailable, "tick %d", tick)
		require.True(t, res.Outage, "tick %d: two different rows unavailable is an outage", tick)
		require.Equal(t, 2, res.Scanned, "tick %d stops at the outage instead of walking the backlog", tick)
		expireUnavailable(t, db) // the next tick is past the per-row skip
	}
	require.EqualValues(t, 24, peeler.calls.Load())
	var burned int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM opportunities WHERE attributes ? 'how_to_apply_peel_attempts'
		OR attributes ? 'how_to_apply_peel_failed_at' OR attributes ? 'how_to_apply_peel_lease'
		OR attributes->>'how_to_apply_peel' <> 'pending'`).Scan(&burned))
	require.Zero(t, burned, "no attempts, cooldowns, leftover leases or give-ups")

	// Once the endpoint is back the same rows peel normally.
	res, err := howtoapply.Run(ctx, db, &splitPeeler{}, howtoapply.BackfillOptions{Limit: 30, Concurrency: 2})
	require.NoError(t, err)
	require.Equal(t, 30, res.Peeled)
}

// expireUnavailable moves past the per-row unavailable skip.
func expireUnavailable(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`UPDATE opportunities SET attributes = attributes - 'how_to_apply_peel_unavailable_at'`)
	require.NoError(t, err)
}

// flakyPeeler: rows titled "flaky" always come back unavailable (a prompt
// that always times out or always gets a 5xx); the rest peel.
type flakyPeeler struct {
	splitPeeler
	flaky atomic.Int32
}

func (p *flakyPeeler) PeelHowToApply(ctx context.Context, title, kind, desc string) (string, string, error) {
	if title == "flaky" {
		p.flaky.Add(1)
		return "", "", fmt.Errorf("peel: %w", &extraction.UnavailableError{Reason: extraction.ReasonTransport, Err: context.DeadlineExceeded})
	}
	return p.splitPeeler.PeelHowToApply(ctx, title, kind, desc)
}

// Review H4 repro: one row that always comes back unavailable was claimed
// first on every tick, tripped the outage stop, and the good rows never ran.
// One unavailable row is not an outage: it is set aside for a while (no
// attempt used) and the tick goes on.
func TestBackfill_OneUnavailableRowDoesNotBlockTheOthers(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	now := time.Now()
	seedRaw(t, db, "flaky", "flaky", placeholder, "", body+"To apply, email flaky@example.test.", `{"how_to_apply_peel":"pending"}`, now)
	seedRaw(t, db, "good", "Engineer", placeholder, "", body+"To apply, email jobs@example.test.", `{"how_to_apply_peel":"pending"}`, now.Add(-time.Hour))

	peeler := &flakyPeeler{}
	res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25, Concurrency: 1})
	require.NoError(t, err)
	require.Equal(t, howtoapply.Result{Scanned: 2, Peeled: 1, Unavailable: 1}, res)
	_, _, _, mark, _ := peelState(t, db, "good")
	require.Equal(t, "ok", mark, "the good row is peeled in the same tick")

	// The flaky row is skipped for a while, without using an attempt.
	res, err = howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25, Concurrency: 1})
	require.NoError(t, err)
	require.Zero(t, res.Scanned)
	_, _, _, mark, attempts := peelState(t, db, "flaky")
	require.Equal(t, "pending", mark)
	require.Empty(t, attempts)
}

// A row unavailable MaxUnavailable times in a row counts one content
// failure, so a prompt that can never be served still reaches the cap.
func TestBackfill_RepeatedlyUnavailableRowCountsAsAFailure(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "flaky", "flaky", placeholder, "", strings.Repeat(body, 6)+"To apply, write in.", `{"how_to_apply_peel":"pending"}`, time.Now())
	peeler := &flakyPeeler{}
	opts := howtoapply.BackfillOptions{Limit: 5, MaxAttempts: 1, MaxUnavailable: 4}
	for i := 1; i <= 3; i++ {
		res, err := howtoapply.Run(ctx, db, peeler, opts)
		require.NoError(t, err)
		require.Equal(t, 1, res.Unavailable, "try %d", i)
		expireUnavailable(t, db)
	}
	_, _, _, mark, attempts := peelState(t, db, "flaky")
	require.Equal(t, "pending", mark)
	require.Empty(t, attempts)

	res, err := howtoapply.Run(ctx, db, peeler, opts)
	require.NoError(t, err)
	require.Equal(t, 1, res.Failed, "the 4th consecutive unavailable result is a content failure")
	desc, _, _, mark, attempts := peelState(t, db, "flaky")
	require.Equal(t, "failed", mark)
	require.Equal(t, "1", attempts)
	require.NotEqual(t, placeholder, desc)
	var reason string
	require.NoError(t, db.QueryRow(`SELECT COALESCE(attributes->>'how_to_apply_peel_error','') FROM opportunities WHERE canonical_id='flaky'`).Scan(&reason))
	require.Equal(t, "unavailable", reason)
}

// The force / dry-run batch also stops at the first unavailable result.
func TestBackfill_ForcedBatchStopsAtTheFirstUnavailable(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	for i := range 5 {
		seed(t, db, fmt.Sprintf("r%d", i), "Engineer", body+"To apply, email jobs@example.test.", "", "", time.Now().Add(-time.Duration(i)*time.Minute))
	}
	peeler := &downPeeler{}
	res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 5, Force: true})
	require.NoError(t, err)
	require.Equal(t, howtoapply.Result{Scanned: 1, Unavailable: 1, Outage: true}, res)
	require.EqualValues(t, 1, peeler.calls.Load())
}

// Rows peeled by an older algorithm version (their stored fingerprint lacks
// the current version prefix) are queued again, with no manual write; rows
// peeled by the current version, and rows with no fingerprint at all
// (connector-peeled), are not. The instructions already stored are kept.
func TestBackfill_RequeuesRowsPeeledByOlderAlgorithm(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	base := time.Now().Add(-48 * time.Hour)
	text := body + "To apply, email jobs@example.test."
	oldFP := strings.TrimPrefix(jobqueue.PeelSourceFingerprint(text), jobqueue.PeelAlgoVersion+":")
	curFP := jobqueue.PeelSourceFingerprint(text)

	seed(t, db, "old-none", "Engineer", text, "", `{"how_to_apply_peel":"none","how_to_apply_peel_src":"`+oldFP+`"}`, base)
	seed(t, db, "old-ok", "Engineer", body+"To apply, call 0712 345 678.", "Earlier instructions", `{"how_to_apply_peel":"ok","how_to_apply_peel_src":"v1:`+oldFP+`"}`, base)
	seed(t, db, "cur-none", "Engineer", text, "", `{"how_to_apply_peel":"none","how_to_apply_peel_src":"`+curFP+`"}`, base)
	seed(t, db, "no-fp", "Engineer", text, "", `{"how_to_apply_peel":"none"}`, base)

	backlog, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.EqualValues(t, 2, backlog.Total(), "only the two rows peeled by an older version")

	peeler := &splitPeeler{}
	res, err := howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25})
	require.NoError(t, err)
	require.Equal(t, 2, res.Scanned)
	require.Equal(t, 2, res.Peeled)

	desc, how, _, mark, _ := peelState(t, db, "old-none")
	require.Equal(t, "ok", mark)
	require.NotContains(t, desc, "jobs@example.test")
	require.Equal(t, "To apply, email jobs@example.test.", how)

	desc, how, _, mark, _ = peelState(t, db, "old-ok")
	require.Equal(t, "ok", mark)
	require.NotContains(t, desc, "0712")
	require.Equal(t, "Earlier instructions\nTo apply, call 0712 345 678.", how, "stored instructions are kept, new ones added")

	var src string
	require.NoError(t, db.QueryRow(`SELECT attributes->>'how_to_apply_peel_src' FROM opportunities WHERE canonical_id='old-none'`).Scan(&src))
	require.True(t, strings.HasPrefix(src, jobqueue.PeelAlgoVersion+":"), "re-peel stores the current version, got %q", src)

	res, err = howtoapply.Run(ctx, db, peeler, howtoapply.BackfillOptions{Limit: 25})
	require.NoError(t, err)
	require.Zero(t, res.Scanned, "re-peeled rows are not queued again")
}

// A peel never stores the ad scripts a board left in the text it peeled:
// neither the public description nor the instructions keep them.
func TestBackfill_PeelStripsAdScripts(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	const ad = `(adsbygoogle = window.adsbygoogle || []).push({});`
	seedRaw(t, db, "held", "Engineer", placeholder, "", body+ad+"To apply, email jobs@example.test. "+ad, `{"how_to_apply_peel":"pending"}`, time.Now())

	res, err := howtoapply.Run(ctx, db, &splitPeeler{}, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err)
	require.Equal(t, 1, res.Peeled)
	desc, how, _, _, _ := peelState(t, db, "held")
	require.Equal(t, strings.TrimSpace(body), desc)
	require.Equal(t, "To apply, email jobs@example.test.", how)
}

// htmlPeeler returns markup as a model might: the peel stores the
// sanitiser's output for it.
type htmlPeeler struct{}

func (htmlPeeler) PeelHowToApply(_ context.Context, _, _, desc string) (string, string, error) {
	return desc + `<script>alert(1)</script>`, `<p onclick="alert(1)">To apply, email jobs@example.test.</p>`, nil
}

func TestBackfill_PeelStoresSanitisedOutput(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seedRaw(t, db, "held", "Engineer", placeholder, "", body+"To apply, email jobs@example.test.", `{"how_to_apply_peel":"pending"}`, time.Now())

	_, err := howtoapply.Run(ctx, db, htmlPeeler{}, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err)
	desc, how, _, _, _ := peelState(t, db, "held")
	require.NotContains(t, desc, "<script")
	require.Equal(t, `<p>To apply, email jobs@example.test.</p>`, how)
}
