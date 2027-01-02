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
	"time"
	"unicode/utf8"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/publish"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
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
	// LeaseOwner is the token of this tick's claim on the row; only its
	// holder renews or releases the lease.
	LeaseOwner string
}

// Result counts for one backfill batch.
type Result struct {
	Scanned int `json:"scanned"`
	Peeled  int `json:"peeled"`
	// None counts rows found to hold no instructions (by the model, or by
	// the pre-check that skips text with no sign of any).
	None int `json:"none"`
	// Skipped counts rows too short to peel, published as they are.
	Skipped int `json:"skipped"`
	// Failed counts content failures (the model's answer was unusable);
	// they use up the row's attempts.
	Failed int `json:"failed"`
	// Unavailable counts peels that failed because the model endpoint was
	// unavailable (extraction.IsUnavailable); they cost the row nothing.
	Unavailable int `json:"unavailable"`
	// Outage: the endpoint looked down for the whole tick (two different
	// rows unavailable, or an auth/config error); the tick stopped early and
	// the loop backs off.
	Outage bool `json:"outage"`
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
	// MaxUnavailable converts a row's consecutive unavailable results on
	// ticks that were not outages (a prompt that always times out or always
	// gets a 5xx) into one content failure (default DefaultMaxUnavailable).
	MaxUnavailable int
}

// DefaultMaxUnavailable is how many isolated unavailable results in a row a
// listing gets before one counts as a content failure.
const DefaultMaxUnavailable = 10

// unavailableSkip is how long a row that came back unavailable is set aside
// (no attempt used) so other rows get their turn.
const unavailableSkip = "15 minutes"

// DefaultMaxAttempts is how many failed peels a row gets before the
// backfill stops retrying it.
const DefaultMaxAttempts = 5

// failureCooldown is how long a row whose peel failed is skipped before the
// backfill retries it (a Postgres interval).
const failureCooldown = "1 hour"

// leaseDuration is how long a claim reserves a row. The lease is renewed
// every leaseDuration/3 while the peel runs (it may wait for an inference
// slot first), so it only lapses when the process holding it is gone.
var leaseDuration = 15 * time.Minute

// isoNow renders now() like the stamps in attributes, so they compare as
// text.
const isoNow = `to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`

// isoLease renders now()+leaseDuration the same way.
func isoLease() string {
	return fmt.Sprintf(`to_char((now() + interval '%d seconds') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`,
		int(leaseDuration/time.Second))
}

// trimSQL trims jobqueue.PeelSpaceChars, exactly as jobqueue.TrimPeelText
// does in Go (plain btrim strips only spaces).
func trimSQL(expr string) string {
	return "btrim(" + expr + ", '" + jobqueue.PeelSpaceChars + "')"
}

// descriptionSQL is the description column returned to Go: the trimmed
// description, else attributes.description.
func descriptionSQL(table string) string {
	return `COALESCE(NULLIF(` + trimSQL(table+`description`) + `,''), COALESCE(` + table + `attributes->>'description',''))`
}

// peelSourceLenSQL is the length of the text a peel would read, measured
// like jobqueue.PeelTextLen(peelSource(row)).
var peelSourceLenSQL = `length(COALESCE(NULLIF(` + trimSQL(`description_raw`) + `,''), NULLIF(` + trimSQL(`description`) + `,''), ` +
	trimSQL(`COALESCE(attributes->>'description','')`) + `))`

// peelSource is the text a peel reads: the held raw text, else the
// description (with the stored instructions appended when forced).
func peelSource(r Row, force bool) string {
	if src := jobqueue.TrimPeelText(r.Raw); src != "" {
		return src
	}
	src := jobqueue.TrimPeelText(r.Description)
	if force && jobqueue.TrimPeelText(r.HowToApply) != "" {
		src += "\n\n## How to Apply\n\n" + jobqueue.TrimPeelText(r.HowToApply)
	}
	return src
}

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
       ` + descriptionSQL("") + `,
       COALESCE(how_to_apply,''), COALESCE(description_raw,''), COALESCE(attributes,'{}')
  FROM opportunities
 WHERE ` + where + `
   AND ` + peelSourceLenSQL + ` >= $2`
	if !force {
		// Rows that failed recently are set aside for failureCooldown so a
		// handful the model cannot handle never fill every tick.
		q += `
   AND COALESCE(attributes->>'how_to_apply_peel_failed_at','') < to_char((now() - interval '` + failureCooldown + `') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
   AND COALESCE(attributes->>'how_to_apply_peel_lease','') < ` + isoNow + `
   AND COALESCE(attributes->>'how_to_apply_peel_unavailable_at','') < to_char((now() - interval '` + unavailableSkip + `') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
 ORDER BY ` + backlogOrder
	} else {
		q += `
 ORDER BY first_seen_at DESC`
	}
	q += `
 LIMIT $1`
	return q
}

// outcome is what one peel did.
type outcome int

const (
	outShort  outcome = iota // too short to peel; nothing written
	outNone                  // no instructions found
	outPeeled                // instructions split off
)

// ProcessOne peels a single row and optionally writes the result; peeled
// reports whether instructions were split off.
func ProcessOne(ctx context.Context, db *sql.DB, peeler Peeler, r Row, force, dryRun bool, minRunes int) (peeled bool, err error) {
	out, err := processOne(ctx, db, peeler, r, force, dryRun, minRunes)
	return out == outPeeled, err
}

func processOne(ctx context.Context, db *sql.DB, peeler Peeler, r Row, force, dryRun bool, minRunes int) (outcome, error) {
	if peeler == nil {
		return outShort, fmt.Errorf("howtoapply: peeler is nil (INFERENCE_* / NVIDIA Build not configured)")
	}
	if minRunes <= 0 {
		minRunes = 80
	}
	src := peelSource(r, force)
	if utf8.RuneCountInString(src) < minRunes {
		return outShort, nil
	}
	clean, how, err := peeler.PeelHowToApply(ctx, r.Title, r.Kind, src)
	if err != nil {
		return outNone, err
	}
	// The peeler returns parts of the text it read. What is stored is the
	// sanitiser's output, without the board's ad and tracking scripts
	// (publish.CleanStoredHTML).
	how = strings.TrimSpace(publish.CleanStoredHTML(how))
	clean = strings.TrimSpace(publish.CleanStoredHTML(clean))
	if clean == "" {
		return outNone, errEmptyDescription
	}
	if prev := strings.TrimSpace(r.HowToApply); !force && jobqueue.TrimPeelText(r.Raw) == "" && prev != "" {
		// Re-peel of an already peeled row (an older algorithm version): the
		// text read was the public description only, so what is found now
		// is added to the instructions already stored, never replacing them.
		how = strings.TrimSpace(prev + "\n" + how)
	}
	if how == "" {
		if dryRun {
			return outNone, nil
		}
		return outNone, writeMarkNone(ctx, db, r, clean, jobqueue.PeelSourceFingerprint(src))
	}
	if dryRun {
		return outPeeled, nil
	}
	return outPeeled, writeSplit(ctx, db, r, clean, how, jobqueue.PeelSourceFingerprint(src))
}

// claimCandidateQuery selects one backlog candidate ($1 minimum length)
// without locking it; the conditional update below claims it.
func claimCandidateQuery() string {
	inner := strings.Replace(fetchQuery(false), "$2", "$1", 1)
	inner = strings.Replace(inner, "LIMIT $1", "LIMIT 1", 1)
	return `SELECT canonical_id FROM (` + inner + `) candidate`
}

// claimByIDQuery leases one still-eligible backlog row ($1 canonical id,
// $2 minimum length, $3 owner token) and returns it. The eligibility
// predicate is rechecked by the update itself, so two concurrent workers
// never both claim the row.
func claimByIDQuery() string {
	return `
UPDATE opportunities o
   SET attributes = COALESCE(o.attributes,'{}'::jsonb)
       || jsonb_build_object('how_to_apply_peel_lease', ` + isoLease() + `, 'how_to_apply_peel_lease_owner', $3::text)
 WHERE o.canonical_id = $1
   AND ` + backlogPredicate + `
   AND ` + peelSourceLenSQL + ` >= $2
   AND COALESCE(o.attributes->>'how_to_apply_peel_failed_at','') < to_char((now() - interval '` + failureCooldown + `') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
   AND COALESCE(o.attributes->>'how_to_apply_peel_lease','') < ` + isoNow + `
   AND COALESCE(o.attributes->>'how_to_apply_peel_unavailable_at','') < to_char((now() - interval '` + unavailableSkip + `') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
RETURNING o.canonical_id, o.slug, o.kind, COALESCE(o.title,''),
       ` + descriptionSQL("o.") + `,
       COALESCE(o.how_to_apply,''), COALESCE(o.description_raw,''), COALESCE(o.attributes,'{}'),
       o.attributes->>'how_to_apply_peel_lease_owner'`
}

// claimOne leases the next row waiting for a peel; ok is false when none is
// left. A worker that loses the conditional update retries with the next
// candidate, so concurrent replicas claim disjoint rows.
func claimOne(ctx context.Context, db *sql.DB, minRunes int) (r Row, ok bool, err error) {
	for {
		if err := ctx.Err(); err != nil {
			return Row{}, false, err
		}
		var id string
		if err := db.QueryRowContext(ctx, claimCandidateQuery(), minRunes).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return Row{}, false, nil
			}
			return Row{}, false, fmt.Errorf("howtoapply: claim candidate: %w", err)
		}
		owner := util.IDString()
		err := db.QueryRowContext(ctx, claimByIDQuery(), id, minRunes, owner).
			Scan(&r.CanonicalID, &r.Slug, &r.Kind, &r.Title, &r.Description, &r.HowToApply, &r.Raw, &r.Attrs, &r.LeaseOwner)
		if errors.Is(err, sql.ErrNoRows) {
			continue // another worker claimed it or it stopped qualifying
		}
		if err != nil {
			return Row{}, false, fmt.Errorf("howtoapply: claim: %w", err)
		}
		return r, true, nil
	}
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
	if opts.MaxUnavailable <= 0 {
		opts.MaxUnavailable = DefaultMaxUnavailable
	}
	if opts.Force || opts.DryRun {
		return runBatch(ctx, db, peeler, opts)
	}

	var (
		mu       sync.Mutex
		res      Result
		firstErr error
		taken    atomic.Int64
		outage   atomic.Bool
		wg       sync.WaitGroup
		// isolated holds the rows that came back unavailable; on a tick
		// that was not an outage each counts toward MaxUnavailable.
		isolated []Row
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
				if outage.Load() {
					// The endpoint is unavailable: stop claiming rows, each
					// would fail the same way.
					return
				}
				if ctx.Err() != nil {
					fail(ctx.Err())
					return
				}
				// Claim regardless of length: a row too short to peel is
				// published and marked done below, never left in the backlog.
				r, ok, err := claimOne(ctx, db, 0)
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
				case perr != nil && extraction.IsUnavailable(perr):
					res.Unavailable++
					reason, _ := unavailableReason(ctx, perr)
					isolated = append(isolated, r)
					// One unavailable row may be that row's prompt; two
					// different rows, or an auth/config error, mean the
					// endpoint is down: stop claiming.
					if reason == extraction.ReasonAuthOrConfig || len(isolated) >= 2 {
						outage.Store(true)
					}
				case perr != nil:
					res.Failed++
				default:
					res.count(did)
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
	res.Outage = outage.Load()
	if !res.Outage && firstErr == nil {
		for _, r := range isolated {
			converted, err := countUnavailable(ctx, db, r, opts)
			if err != nil {
				return res, err
			}
			if converted {
				res.Unavailable--
				res.Failed++
			}
		}
	}
	return res, firstErr
}

// count adds one row's outcome.
func (res *Result) count(out outcome) {
	switch out {
	case outPeeled:
		res.Peeled++
	case outNone:
		res.None++
	default:
		res.Skipped++
	}
}

// ModelWork is how many rows of the tick reached a verdict or a content
// failure: the rows that left the backlog or were cooled down. Too-short
// rows and unavailable results are not counted.
func (res Result) ModelWork() int { return res.Peeled + res.None + res.Failed }

// unavailableReason classifies an unavailable peel; a cancelled tick is
// "cancelled" whatever the transport reported.
func unavailableReason(ctx context.Context, err error) (string, int) {
	if ctx.Err() != nil {
		return extraction.ReasonCancelled, 0
	}
	return extraction.UnavailableReason(err)
}

// countUnavailable records an isolated unavailable result for the row; at
// MaxUnavailable in a row it becomes one content failure (markFailed, which
// also clears the count).
func countUnavailable(ctx context.Context, db *sql.DB, r Row, opts BackfillOptions) (converted bool, err error) {
	var n int
	err = db.QueryRowContext(ctx, `
UPDATE opportunities
   SET attributes = attributes || jsonb_build_object('how_to_apply_peel_unavailable_count',
         COALESCE((attributes->>'how_to_apply_peel_unavailable_count')::int, 0) + 1)
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $2
RETURNING (attributes->>'how_to_apply_peel_unavailable_count')::int`, r.CanonicalID, r.Raw).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("howtoapply: count unavailable: %w", err)
	}
	if n < opts.MaxUnavailable {
		return false, nil
	}
	if err := markFailed(ctx, db, r, opts.MaxAttempts, extraction.FailureUnavailable); err != nil {
		return false, fmt.Errorf("howtoapply: mark failed after %d unavailable: %w", n, err)
	}
	util.Log(ctx).WithField("canonical_id", r.CanonicalID).WithField("unavailable_in_a_row", n).
		Warn("how-to-apply backfill: row keeps coming back unavailable; counted as a failure")
	return true, nil
}

var errMarkFailed = errors.New("howtoapply: mark failed")

// processClaimed peels one claimed row, renewing its lease meanwhile. Text
// too short to peel is published and marked done, never handed back (it
// would be re-claimed at once); a failure is recorded on the row.
func processClaimed(ctx context.Context, db *sql.DB, peeler Peeler, r Row, opts BackfillOptions) (outcome, error) {
	if utf8.RuneCountInString(peelSource(r, false)) < opts.MinRunes {
		if err := markTooShort(ctx, db, r); err != nil {
			return outShort, fmt.Errorf("%w: too short: %w", errMarkFailed, err)
		}
		return outShort, nil
	}
	did, err := peelLeased(ctx, db, peeler, r, opts)
	if err == nil {
		return did, nil
	}
	if extraction.IsUnavailable(err) {
		// Not (necessarily) the row's fault: no attempt is used. The row is
		// set aside for unavailableSkip so other rows get their turn. A
		// cancelled tick cannot write, so its lease simply lapses.
		reportUnavailable(ctx, r, err)
		if ctx.Err() == nil {
			if rerr := setAsideUnavailable(ctx, db, r); rerr != nil {
				util.Log(ctx).WithError(rerr).WithField("canonical_id", r.CanonicalID).Warn("how-to-apply backfill: set-aside failed")
			}
		}
		return outNone, err
	}
	if merr := markFailed(ctx, db, r, opts.MaxAttempts, failureReason(err)); merr != nil {
		return outNone, fmt.Errorf("%w: %w", errMarkFailed, merr)
	}
	return outNone, err
}

// reportUnavailable counts an unavailable peel by reason; an auth/config
// error needs an operator, so it is logged at Error with its status.
func reportUnavailable(ctx context.Context, r Row, err error) {
	reason, status := unavailableReason(ctx, err)
	telemetry.RecordHowToApplyUnavailable(reason)
	entry := util.Log(ctx).WithError(err).WithField("canonical_id", r.CanonicalID).
		WithField("reason", reason).WithField("status", status)
	if reason == extraction.ReasonAuthOrConfig {
		entry.Error("how-to-apply backfill: inference rejected the request (auth or config); fix INFERENCE_* or the gateway")
		return
	}
	entry.Debug("how-to-apply backfill: inference unavailable for row")
}

// setAsideUnavailable releases this claim and stamps the row so FetchBatch
// skips it for unavailableSkip.
func setAsideUnavailable(ctx context.Context, db *sql.DB, r Row) error {
	_, err := db.ExecContext(ctx, `
UPDATE opportunities
   SET attributes = (attributes - 'how_to_apply_peel_lease' - 'how_to_apply_peel_lease_owner')
       || jsonb_build_object('how_to_apply_peel_unavailable_at', `+isoNow+`)
 WHERE canonical_id = $1 AND attributes->>'how_to_apply_peel_lease_owner' = $2`, r.CanonicalID, r.LeaseOwner)
	if err != nil {
		return fmt.Errorf("howtoapply: set aside: %w", err)
	}
	return nil
}

// peelLeased runs the peel while keeping the row's lease; the renewer stops
// however the peel ends.
func peelLeased(ctx context.Context, db *sql.DB, peeler Peeler, r Row, opts BackfillOptions) (outcome, error) {
	stop := keepLease(ctx, db, r)
	defer stop()
	return processOne(ctx, db, peeler, r, false, false, opts.MinRunes)
}

// keepLease renews the row's lease every leaseDuration/3 until stop is
// called, so a peel that waits for an inference slot keeps its claim.
func keepLease(ctx context.Context, db *sql.DB, r Row) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(leaseDuration / 3)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				if err := renewLease(ctx, db, r); err != nil && ctx.Err() == nil {
					util.Log(ctx).WithError(err).WithField("canonical_id", r.CanonicalID).Warn("how-to-apply backfill: lease renewal failed")
				}
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
	}
}

// markTooShort publishes a row whose text is too short to hold separate
// instructions and marks it none, matching the worker's short-text rule
// (jobqueue.MinPeelRunes). A held row publishes its raw text.
func markTooShort(ctx context.Context, db *sql.DB, r Row) error {
	res, err := db.ExecContext(ctx, `
UPDATE opportunities SET
  description = CASE WHEN `+trimSQL(`COALESCE(description_raw,'')`)+` <> '' THEN description_raw ELSE description END,
  description_raw = NULL,
  attributes = (COALESCE(attributes,'{}'::jsonb) - 'how_to_apply_peel_lease' - 'how_to_apply_peel_lease_owner'
                - 'how_to_apply_peel_unavailable_at' - 'how_to_apply_peel_unavailable_count'
                - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at' - 'how_to_apply_peel_error')
    || jsonb_build_object('how_to_apply_peel', 'none')
    || CASE WHEN `+trimSQL(`COALESCE(description_raw,'')`)+` <> '' THEN jsonb_build_object('description', description_raw) ELSE '{}'::jsonb END
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $2`, r.CanonicalID, r.Raw)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// A recrawl stored new text meanwhile: let the next tick take it.
		return releaseLease(ctx, db, r)
	}
	return nil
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
		did, err := processOne(ctx, db, peeler, r, opts.Force, opts.DryRun, opts.MinRunes)
		if err != nil && extraction.IsUnavailable(err) {
			// Stop at the first one, like the leased path: the rest would
			// fail the same way.
			reportUnavailable(ctx, r, err)
			res.Unavailable++
			res.Outage = true
			return res, nil
		}
		if err != nil {
			res.Failed++
			if ctx.Err() == nil && !opts.DryRun {
				if merr := markFailed(ctx, db, r, opts.MaxAttempts, failureReason(err)); merr != nil {
					return res, fmt.Errorf("howtoapply: mark failed: %w", merr)
				}
			}
			continue
		}
		res.count(did)
	}
	return res, nil
}

// renewLease extends the row's lease if this claim still holds it.
func renewLease(ctx context.Context, db *sql.DB, r Row) error {
	_, err := db.ExecContext(ctx, `UPDATE opportunities
   SET attributes = attributes || jsonb_build_object('how_to_apply_peel_lease', `+isoLease()+`)
 WHERE canonical_id = $1 AND attributes->>'how_to_apply_peel_lease_owner' = $2`, r.CanonicalID, r.LeaseOwner)
	if err != nil {
		return fmt.Errorf("howtoapply: renew lease: %w", err)
	}
	return nil
}

// releaseLease drops the row's lease if this claim still holds it.
func releaseLease(ctx context.Context, db *sql.DB, r Row) error {
	_, err := db.ExecContext(ctx, `UPDATE opportunities
   SET attributes = attributes - 'how_to_apply_peel_lease' - 'how_to_apply_peel_lease_owner'
 WHERE canonical_id = $1 AND attributes->>'how_to_apply_peel_lease_owner' = $2`, r.CanonicalID, r.LeaseOwner)
	if err != nil {
		return fmt.Errorf("howtoapply: release lease: %w", err)
	}
	return nil
}

// errEmptyDescription means the model returned no public description; the
// row is left as it was and counted as a failure.
var errEmptyDescription = errors.New("howtoapply: model returned an empty description")

// failureReason classifies a failed peel for how_to_apply_peel_error.
func failureReason(err error) string {
	if errors.Is(err, errEmptyDescription) {
		return "empty_description"
	}
	return extraction.PeelFailureReason(err)
}

// markFailed counts a failed peel and stamps the row so FetchBatch skips it
// for failureCooldown, recording why (how_to_apply_peel_error). After
// maxAttempts failures the row is marked failed
// and no longer retried; a held row then publishes the opening of its text
// (jobqueue.GivenUpPublic) instead of keeping the placeholder for good.
func markFailed(ctx context.Context, db *sql.DB, r Row, maxAttempts int, reason string) error {
	_, err := db.ExecContext(ctx, `
WITH next AS (
  SELECT canonical_id, COALESCE((attributes->>'how_to_apply_peel_attempts')::int, 0) + 1 >= $2 AS give_up
    FROM opportunities WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $3
)
UPDATE opportunities o SET
  description = CASE WHEN next.give_up AND o.description_raw IS NOT NULL THEN $4 ELSE o.description END,
  attributes = (COALESCE(o.attributes,'{}'::jsonb) - 'how_to_apply_peel_lease' - 'how_to_apply_peel_lease_owner'
                - 'how_to_apply_peel_unavailable_at' - 'how_to_apply_peel_unavailable_count')
    || jsonb_build_object(
         'how_to_apply_peel_failed_at', `+isoNow+`,
         'how_to_apply_peel_error', $5::text,
         'how_to_apply_peel_attempts', COALESCE((o.attributes->>'how_to_apply_peel_attempts')::int, 0) + 1)
    || CASE WHEN next.give_up THEN jsonb_build_object('how_to_apply_peel', 'failed') ELSE '{}'::jsonb END
    || CASE WHEN next.give_up AND o.description_raw IS NOT NULL THEN jsonb_build_object('description', $4::text) ELSE '{}'::jsonb END
  FROM next
 WHERE o.canonical_id = next.canonical_id`, r.CanonicalID, maxAttempts, r.Raw, jobqueue.GivenUpPublic(jobqueue.UnpeeledExcerpt, r.Raw), reason)
	return err
}

// writeMarkNone and writeSplit store a peel result. Both only apply while the
// row still holds the raw text that was peeled: a recrawl that stored a newer
// edit meanwhile wins, and the next tick peels that. srcFP fingerprints the
// text that was peeled (jobqueue.PeelSourceKey), so a recrawl delivering
// the same text again does not queue a re-peel.
func writeMarkNone(ctx context.Context, db *sql.DB, r Row, cleanDesc, srcFP string) error {
	res, err := db.ExecContext(ctx, `
UPDATE opportunities SET
  description = NULLIF($2,''),
  how_to_apply = NULL,
  description_raw = NULL,
  attributes = (COALESCE(attributes,'{}'::jsonb) - 'how_to_apply'
                - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at' - 'how_to_apply_peel_error' - 'how_to_apply_peel_lease' - 'how_to_apply_peel_lease_owner'
                - 'how_to_apply_peel_unavailable_at' - 'how_to_apply_peel_unavailable_count')
    || jsonb_build_object('description', to_jsonb($2::text),
                          'how_to_apply_peel', 'none',
                          'how_to_apply_peel_src', $4::text),
  updated_at = now()
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $3`, r.CanonicalID, cleanDesc, r.Raw, srcFP)
	return releaseIfSuperseded(ctx, db, r, res, err)
}

func writeSplit(ctx context.Context, db *sql.DB, r Row, clean, how, srcFP string) error {
	res, err := db.ExecContext(ctx, `
UPDATE opportunities SET
  description = NULLIF($2,''),
  how_to_apply = NULLIF($3,''),
  description_raw = NULL,
  attributes = (COALESCE(attributes,'{}'::jsonb) - 'how_to_apply'
                - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at' - 'how_to_apply_peel_error' - 'how_to_apply_peel_lease' - 'how_to_apply_peel_lease_owner'
                - 'how_to_apply_peel_unavailable_at' - 'how_to_apply_peel_unavailable_count')
    || jsonb_build_object('description', to_jsonb($2::text),
                          'how_to_apply_peel', 'ok',
                          'how_to_apply_peel_src', $5::text),
  updated_at = now()
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $4`, r.CanonicalID, clean, how, r.Raw, srcFP)
	return releaseIfSuperseded(ctx, db, r, res, err)
}

// releaseIfSuperseded gives the lease back when a guarded write matched no
// row because a recrawl stored newer text meanwhile, so the next tick peels
// that text instead of waiting for the lease to lapse.
func releaseIfSuperseded(ctx context.Context, db *sql.DB, r Row, res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return releaseLease(ctx, db, r)
	}
	return nil
}

// Compile-time check: *extraction.Extractor implements Peeler.
var _ Peeler = (*extraction.Extractor)(nil)
