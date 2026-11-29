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
	"unicode/utf8"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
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
}

// DefaultMaxAttempts is how many failed peels a row gets before the
// backfill stops retrying it.
const DefaultMaxAttempts = 5

// EnsureColumn adds how_to_apply and description_raw if missing
// (idempotent).
func EnsureColumn(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `ALTER TABLE opportunities
  ADD COLUMN IF NOT EXISTS how_to_apply text,
  ADD COLUMN IF NOT EXISTS description_raw text`)
	return err
}

// failureCooldown is how long a row whose peel failed is skipped before the
// backfill retries it (a Postgres interval).
const failureCooldown = "1 hour"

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

// Run processes up to opts.Limit rows.
func Run(ctx context.Context, db *sql.DB, peeler Peeler, opts BackfillOptions) (Result, error) {
	var res Result
	if err := EnsureColumn(ctx, db); err != nil {
		return res, err
	}
	if opts.Limit <= 0 {
		opts.Limit = 25
	}
	if opts.MinRunes <= 0 {
		opts.MinRunes = 80
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = DefaultMaxAttempts
	}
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
			// A cancelled tick is not the row's fault; leave it eligible.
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

// errEmptyDescription means the model returned no public description; the
// row is left as it was and counted as a failure.
var errEmptyDescription = errors.New("howtoapply: model returned an empty description")

// markFailed counts a failed peel and stamps the row so FetchBatch skips it
// for failureCooldown. After maxAttempts failures the row is marked failed
// and no longer retried; a held row keeps its placeholder.
func markFailed(ctx context.Context, db *sql.DB, r Row, maxAttempts int) error {
	_, err := db.ExecContext(ctx, `
UPDATE opportunities SET
  attributes = COALESCE(attributes,'{}'::jsonb)
    || jsonb_build_object(
         'how_to_apply_peel_failed_at', to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
         'how_to_apply_peel_attempts', COALESCE((attributes->>'how_to_apply_peel_attempts')::int, 0) + 1)
    || CASE WHEN COALESCE((attributes->>'how_to_apply_peel_attempts')::int, 0) + 1 >= $2
            THEN jsonb_build_object('how_to_apply_peel', 'failed') ELSE '{}'::jsonb END
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $3`, r.CanonicalID, maxAttempts, r.Raw)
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
                - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at')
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
                - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at')
    || jsonb_build_object('description', to_jsonb($2::text),
                          'how_to_apply_peel', 'ok'),
  updated_at = now()
 WHERE canonical_id = $1 AND COALESCE(description_raw,'') = $4`, r.CanonicalID, clean, how, r.Raw)
	return err
}

// Compile-time check: *extraction.Extractor implements Peeler.
var _ Peeler = (*extraction.Extractor)(nil)
