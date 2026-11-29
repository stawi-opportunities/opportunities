// Package howtoapply peels paywalled application instructions from
// opportunity descriptions via the shared extraction LLM (NVIDIA Build in
// production: integrate.api.nvidia.com / meta/llama-3.1-8b-instruct).
package howtoapply

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// Peeler is satisfied by *extraction.Extractor (NVIDIA Build chat path).
type Peeler interface {
	PeelHowToApply(ctx context.Context, title, kind, description string) (cleanDescription, howToApply string, err error)
}

// Row is one opportunities row candidate for peeling.
type Row struct {
	CanonicalID string
	Slug        string
	Kind        string
	Title       string
	Description string
	HowToApply  string
	// Raw is the unpeeled text held back from the public description
	// (description_raw); when set it is what gets peeled.
	Raw   string
	Attrs []byte
}

// Result counts for one backfill batch.
type Result struct {
	Scanned int `json:"scanned"`
	Peeled  int `json:"peeled"`
	Skipped int `json:"skipped"` // no instructions found / too short
	Failed  int `json:"failed"`
}

// BackfillOptions controls a single admin/CLI batch.
type BackfillOptions struct {
	Limit    int  // max rows to process (default 25)
	Force    bool // recombine + re-peel rows that already have how_to_apply
	MinRunes int  // skip shorter descriptions (default 80)
	DryRun   bool
	// MaxAttempts gives up on a row after this many failed peels
	// (default DefaultMaxAttempts); it is then marked failed.
	MaxAttempts int
	// Concurrency is how many rows are peeled at once (default 1). Each row
	// is claimed with a lease first, so concurrent ticks, replicas and the
	// background loop never peel the same row; the inference client's
	// INFERENCE_MAX_CONCURRENCY semaphore still bounds the model calls.
	Concurrency int
}

// DefaultMaxAttempts is how many failed peels a row gets before the
// backfill stops retrying it.
const DefaultMaxAttempts = 5

// EnsureColumn adds how_to_apply and description_raw if missing
// (idempotent). It takes an ACCESS EXCLUSIVE lock on opportunities, so it
// is for setup and the operator CLI only, never a backfill tick; the lock
// wait is capped by lock_timeout so it cannot queue the live table behind it.
func EnsureColumn(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '`+ddlLockTimeout+`'`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE opportunities
  ADD COLUMN IF NOT EXISTS how_to_apply text,
  ADD COLUMN IF NOT EXISTS description_raw text`); err != nil {
		return err
	}
	return tx.Commit()
}

// ddlLockTimeout caps how long schema changes on opportunities wait for
// their lock.
const ddlLockTimeout = "5s"

// failureCooldown is how long a row whose peel failed is skipped before the
// backfill retries it (a Postgres interval).
const failureCooldown = "1 hour"

// claimLease is how long a claimed row is reserved for one peel. It must
// outlast a peel with all its retries (four attempts at the inference
// timeout, plus backoff).
const claimLease = "15 minutes"

// isoNow and isoLease render now() and now()+claimLease like the stamps in
// attributes, so they compare as text.
const (
	isoNow   = `to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
	isoLease = `to_char((now() + interval '` + claimLease + `') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
)

// FetchBatch loads the next work set. Non-force returns rows waiting for a
// peel: held new listings (pending), edited rows (stale) and legacy rows that
// were never peeled. Edited rows go first, then the newest listings.
func FetchBatch(ctx context.Context, db *sql.DB, limit int, force bool, minRunes int) ([]Row, error) {
	if limit <= 0 {
		limit = 25
	}
	if minRunes <= 0 {
		minRunes = 80
	}
	rows, err := db.QueryContext(ctx, fetchQuery(force), limit, minRunes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Row
	for rows.Next() {
		var r Row
		if err := rows.Scan(&r.CanonicalID, &r.Slug, &r.Kind, &r.Title, &r.Description, &r.HowToApply, &r.Raw, &r.Attrs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// fetchQuery is FetchBatch's SQL ($1 limit, $2 minimum length).
func fetchQuery(force bool) string {
	where := backlogPredicate
	if force {
		where = activePredicate
	}
	q := `
SELECT canonical_id, slug, kind, COALESCE(title,''),
       COALESCE(NULLIF(btrim(description),''), COALESCE(attributes->>'description','')),
       COALESCE(how_to_apply,''), COALESCE(description_raw,''), COALESCE(attributes,'{}')
  FROM opportunities
 WHERE ` + where + `
   AND length(COALESCE(NULLIF(btrim(description_raw),''), NULLIF(btrim(description),''), COALESCE(attributes->>'description',''))) >= $2`
	if !force {
		// Rows that failed recently are set aside for failureCooldown so a
		// handful the model cannot handle never fill every tick.
		q += `
   AND COALESCE(attributes->>'how_to_apply_peel_failed_at','') < to_char((now() - interval '` + failureCooldown + `') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
   AND COALESCE(attributes->>'how_to_apply_peel_lease','') < ` + isoNow + `
 ORDER BY ` + backlogOrder
	} else {
		q += `
 ORDER BY first_seen_at DESC`
	}
	q += `
 LIMIT $1`
	return q
}

// ProcessOne peels a single row and optionally writes the result.
func ProcessOne(ctx context.Context, db *sql.DB, peeler Peeler, r Row, force, dryRun bool, minRunes int) (peeled bool, err error) {
	if peeler == nil {
		return false, fmt.Errorf("howtoapply: peeler is nil (INFERENCE_* / NVIDIA Build not configured)")
	}
	if minRunes <= 0 {
		minRunes = 80
	}
	src := strings.TrimSpace(r.Raw)
	if src == "" {
		src = strings.TrimSpace(r.Description)
		if force && strings.TrimSpace(r.HowToApply) != "" {
			src += "\n\n## How to Apply\n\n" + strings.TrimSpace(r.HowToApply)
		}
	}
	if utf8.RuneCountInString(src) < minRunes {
		return false, nil
	}
	clean, how, err := peeler.PeelHowToApply(ctx, r.Title, r.Kind, src)
	if err != nil {
		return false, err
	}
	how = strings.TrimSpace(how)
	clean = strings.TrimSpace(clean)
	if clean == "" {
		return false, errEmptyDescription
	}
	if dryRun {
		return how != "", nil
	}
	if how == "" {
		return false, writeMarkNone(ctx, db, r, clean)
	}
	return true, writeSplit(ctx, db, r, clean, how)
}

// claimQuery leases the next backlog row ($1 minimum length) and returns it.
func claimQuery() string {
	inner := strings.Replace(fetchQuery(false), "$2", "$1", 1)
	inner = strings.Replace(inner, "LIMIT $1", "LIMIT 1 FOR UPDATE SKIP LOCKED", 1)
	return `
UPDATE opportunities o
   SET attributes = COALESCE(o.attributes,'{}'::jsonb) || jsonb_build_object('how_to_apply_peel_lease', ` + isoLease + `)
  FROM (` + inner + `) next
 WHERE o.canonical_id = next.canonical_id
RETURNING o.canonical_id, o.slug, o.kind, COALESCE(o.title,''),
       COALESCE(NULLIF(btrim(o.description),''), COALESCE(o.attributes->>'description','')),
       COALESCE(o.how_to_apply,''), COALESCE(o.description_raw,''), COALESCE(o.attributes,'{}')`
}

// claimOne leases the next row waiting for a peel; ok is false when none is
// left.
func claimOne(ctx context.Context, db *sql.DB, minRunes int) (r Row, ok bool, err error) {
	err = db.QueryRowContext(ctx, claimQuery(), minRunes).
		Scan(&r.CanonicalID, &r.Slug, &r.Kind, &r.Title, &r.Description, &r.HowToApply, &r.Raw, &r.Attrs)
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, false, nil
	}
	if err != nil {
		return Row{}, false, fmt.Errorf("howtoapply: claim: %w", err)
	}
	return r, true, nil
}

// Run processes up to opts.Limit rows. The schema must exist already (the
// matching setup migrate adds the columns); Run never alters the table.
func Run(ctx context.Context, db *sql.DB, peeler Peeler, opts BackfillOptions) (Result, error) {
	if opts.Limit <= 0 {
		opts.Limit = 25
	}
	if opts.MinRunes <= 0 {
		opts.MinRunes = 80
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = DefaultMaxAttempts
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 1
	}
	if opts.Force || opts.DryRun {
		return runBatch(ctx, db, peeler, opts)
	}

	var (
		mu       sync.Mutex
		res      Result
		firstErr error
		taken    atomic.Int64
		wg       sync.WaitGroup
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if firstErr == nil {
			firstErr = err
		}
	}
	for range min(opts.Concurrency, opts.Limit) {
		wg.Go(func() {
			for taken.Add(1) <= int64(opts.Limit) {
				if ctx.Err() != nil {
					fail(ctx.Err())
					return
				}
				r, ok, err := claimOne(ctx, db, opts.MinRunes)
				if err != nil {
					fail(err)
					return
				}
				if !ok {
					return
				}
				did, perr := processClaimed(ctx, db, peeler, r, opts)
				mu.Lock()
				res.Scanned++
				switch {
				case perr != nil:
					res.Failed++
				case did:
					res.Peeled++
				default:
					res.Skipped++
				}
				mu.Unlock()
				if perr != nil && errors.Is(perr, errMarkFailed) {
					fail(perr)
					return
				}
			}
		})
	}
	wg.Wait()
	return res, firstErr
}

var errMarkFailed = errors.New("howtoapply: mark failed")

// processClaimed peels one claimed row; a failure is recorded on the row.
func processClaimed(ctx context.Context, db *sql.DB, peeler Peeler, r Row, opts BackfillOptions) (bool, error) {
	did, err := ProcessOne(ctx, db, peeler, r, false, false, opts.MinRunes)
	if err == nil {
		if !did {
			// Skipped rows (too short) give their lease back.
			_ = releaseLease(ctx, db, r)
		}
		return did, nil
	}
	// A cancelled tick is not the row's fault; its lease lapses on its own.
	if ctx.Err() == nil {
		if merr := markFailed(ctx, db, r, opts.MaxAttempts); merr != nil {
			return false, fmt.Errorf("%w: %w", errMarkFailed, merr)
		}
	}
	return false, err
}

// runBatch is the force / dry-run path: one unleased batch, peeled in order.
func runBatch(ctx context.Context, db *sql.DB, peeler Peeler, opts BackfillOptions) (Result, error) {
	var res Result
	batch, err := FetchBatch(ctx, db, opts.Limit, opts.Force, opts.MinRunes)
	if err != nil {
		return res, err
	}
	for _, r := range batch {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		res.Scanned++
		did, err := ProcessOne(ctx, db, peeler, r, opts.Force, opts.DryRun, opts.MinRunes)
		if err != nil {
			res.Failed++
			if ctx.Err() == nil && !opts.DryRun {
				if merr := markFailed(ctx, db, r, opts.MaxAttempts); merr != nil {
					return res, fmt.Errorf("howtoapply: mark failed: %w", merr)
				}
			}
			continue
		}
		if did {
			res.Peeled++
		} else {
			res.Skipped++
		}
	}
	return res, nil
}

func releaseLease(ctx context.Context, db *sql.DB, r Row) error {
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET attributes = attributes - 'how_to_apply_peel_lease' WHERE canonical_id = $1`, r.CanonicalID)
	return err
}

// errEmptyDescription means the model returned no public description; the
// row is left as it was and counted as a failure.
var errEmptyDescription = errors.New("howtoapply: model returned an empty description")

// markFailed counts a failed peel and stamps the row so FetchBatch skips it
// for failureCooldown. After maxAttempts failures the row is marked failed
// and no longer retried; a held row then publishes the opening of its text
// (jobqueue.GivenUpPublic) instead of keeping the placeholder for good.
func markFailed(ctx context.Context, db *sql.DB, r Row, maxAttempts int) error {
	_, err := db.ExecContext(ctx, `
WITH next AS (
  SELECT canonical_id, COALESCE((attributes->>'how_to_apply_peel_attempts')::int, 0) + 1 >= $2 AS give_up
    FROM opportunities WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $3
)
UPDATE opportunities o SET
  description = CASE WHEN next.give_up AND o.description_raw IS NOT NULL THEN $4 ELSE o.description END,
  attributes = (COALESCE(o.attributes,'{}'::jsonb) - 'how_to_apply_peel_lease')
    || jsonb_build_object(
         'how_to_apply_peel_failed_at', `+isoNow+`,
         'how_to_apply_peel_attempts', COALESCE((o.attributes->>'how_to_apply_peel_attempts')::int, 0) + 1)
    || CASE WHEN next.give_up THEN jsonb_build_object('how_to_apply_peel', 'failed') ELSE '{}'::jsonb END
    || CASE WHEN next.give_up AND o.description_raw IS NOT NULL THEN jsonb_build_object('description', $4::text) ELSE '{}'::jsonb END
  FROM next
 WHERE o.canonical_id = next.canonical_id`, r.CanonicalID, maxAttempts, r.Raw, jobqueue.GivenUpPublic(jobqueue.UnpeeledExcerpt, r.Raw))
	return err
}

// writeMarkNone and writeSplit store a peel result. Both only apply while the
// row still holds the raw text that was peeled: a recrawl that stored a newer
// edit meanwhile wins, and the next tick peels that.
func writeMarkNone(ctx context.Context, db *sql.DB, r Row, cleanDesc string) error {
	_, err := db.ExecContext(ctx, `
UPDATE opportunities SET
  description = NULLIF($2,''),
  how_to_apply = NULL,
  description_raw = NULL,
  attributes = (COALESCE(attributes,'{}'::jsonb) - 'how_to_apply'
                - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at' - 'how_to_apply_peel_lease')
    || jsonb_build_object('description', to_jsonb($2::text),
                          'how_to_apply_peel', 'none'),
  updated_at = now()
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $3`, r.CanonicalID, cleanDesc, r.Raw)
	return err
}

func writeSplit(ctx context.Context, db *sql.DB, r Row, clean, how string) error {
	_, err := db.ExecContext(ctx, `
UPDATE opportunities SET
  description = NULLIF($2,''),
  how_to_apply = NULLIF($3,''),
  description_raw = NULL,
  attributes = (COALESCE(attributes,'{}'::jsonb) - 'how_to_apply'
                - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at' - 'how_to_apply_peel_lease')
    || jsonb_build_object('description', to_jsonb($2::text),
                          'how_to_apply_peel', 'ok'),
  updated_at = now()
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $4`, r.CanonicalID, clean, how, r.Raw)
	return err
}

// Compile-time check: *extraction.Extractor implements Peeler.
var _ Peeler = (*extraction.Extractor)(nil)
