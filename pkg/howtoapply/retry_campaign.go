package howtoapply

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
)

// RetryCampaignActor is the audit actor of the setup-Job retry campaign.
const RetryCampaignActor = "system:how-to-apply-retry"

// RetryCampaignKey marks, in attributes, the campaign that re-queued a row,
// so one campaign re-queues a row once however often the setup Job runs.
const RetryCampaignKey = "how_to_apply_peel_retry"

// DefaultRetryBatch is the campaign's batch size: one short update each.
const DefaultRetryBatch = 500

// RetryCampaign returns the rows the backfill gave up on (marked failed) to
// the backlog, once per campaign ID, so the peel pipeline takes them again
// (newest first, behind edited rows). It runs in the crawler's setup Job.
//
// Each batch is audited twice, as a change to another store: an intent row
// naming the rows before they change (no row changes when it cannot be
// written) and an outcome row with what changed (a crash between the change
// and the outcome leaves an intent without an outcome; the intent names the
// rows). A re-queued row carries the
// campaign ID (RetryCampaignKey); if it fails again it stays failed, and a
// later run of the same campaign leaves it alone.
type RetryCampaign struct {
	// DB is the catalog database (the opportunities table).
	DB *sql.DB
	// Audit writes the admin audit log (crawl database).
	Audit adminaudit.Recorder
	// ID names the campaign; a new ID re-queues rows a previous one did.
	ID string
	// Limit bounds the rows one run re-queues.
	Limit int
	// BatchSize bounds one update (DefaultRetryBatch when 0).
	BatchSize int
}

// RetryCampaignReport counts what one run did.
type RetryCampaignReport struct {
	Requeued int64            `json:"requeued"`
	ByReason map[string]int64 `json:"by_reason"`
}

// Run re-queues up to Limit given-up rows not yet re-queued by this campaign.
func (c RetryCampaign) Run(ctx context.Context) (RetryCampaignReport, error) {
	rep := RetryCampaignReport{ByReason: map[string]int64{}}
	if c.DB == nil || c.Audit == nil || strings.TrimSpace(c.ID) == "" || c.Limit <= 0 {
		return rep, fmt.Errorf("howtoapply: retry campaign needs a database, an audit log, an id and a limit")
	}
	batch := c.BatchSize
	if batch <= 0 {
		batch = DefaultRetryBatch
	}
	for rep.Requeued < int64(c.Limit) {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		n := min(batch, c.Limit-int(rep.Requeued))
		ids, reasons, err := c.next(ctx, n)
		if err != nil {
			return rep, err
		}
		if len(ids) == 0 {
			break
		}
		byReason := map[string]int64{}
		for _, r := range reasons {
			byReason[r]++
		}
		if err := c.Audit.Record(ctx, adminaudit.Change{
			ActorID: RetryCampaignActor, Action: "how_to_apply.retry_given_up", ResourceType: "how_to_apply",
			ResourceID: c.ID, Phase: adminaudit.PhaseIntent,
			Before: map[string]any{"campaign": c.ID, "rows": ids, "by_reason": byReason},
			Reason: "re-queue listings the how-to-apply peel gave up on",
		}); err != nil {
			return rep, fmt.Errorf("howtoapply: retry campaign: audit intent: %w", err)
		}
		done, err := c.requeue(ctx, ids)
		if err != nil {
			return rep, err
		}
		got := map[string]bool{}
		for _, id := range done {
			got[id] = true
		}
		outcome := map[string]int64{}
		for i, id := range ids {
			if got[id] {
				outcome[reasons[i]]++
				rep.ByReason[reasons[i]]++
			}
		}
		rep.Requeued += int64(len(done))
		if err := c.Audit.Record(ctx, adminaudit.Change{
			ActorID: RetryCampaignActor, Action: "how_to_apply.retry_given_up", ResourceType: "how_to_apply",
			ResourceID: c.ID, Phase: adminaudit.PhaseOutcome,
			After:  map[string]any{"campaign": c.ID, "requeued": len(done), "rows": done, "by_reason": outcome},
			Reason: "re-queue listings the how-to-apply peel gave up on",
		}); err != nil {
			return rep, fmt.Errorf("howtoapply: retry campaign: audit outcome: %w", err)
		}
		if len(done) == 0 {
			// The rows changed under us (a recrawl or a retry): stop rather
			// than pick the same ones again.
			break
		}
	}
	return rep, nil
}

// campaignPredicate selects given-up active rows this campaign has not
// re-queued ($1 is the campaign id).
const campaignPredicate = activePredicate + `
   AND attributes->>'how_to_apply_peel' = 'failed'
   AND COALESCE(attributes->>'` + RetryCampaignKey + `','') <> $1`

// next lists up to n rows to re-queue, newest first, with the reason their
// last peel failed ("unknown" for rows failed before reasons were kept).
func (c RetryCampaign) next(ctx context.Context, n int) (ids, reasons []string, err error) {
	rows, err := c.DB.QueryContext(ctx, `SELECT canonical_id, COALESCE(NULLIF(attributes->>'how_to_apply_peel_error',''), 'unknown')
  FROM opportunities WHERE `+campaignPredicate+`
 ORDER BY first_seen_at DESC, canonical_id LIMIT $2`, c.ID, n)
	if err != nil {
		return nil, nil, fmt.Errorf("howtoapply: retry campaign: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, reason string
		if err := rows.Scan(&id, &reason); err != nil {
			return nil, nil, fmt.Errorf("howtoapply: retry campaign: scan: %w", err)
		}
		ids, reasons = append(ids, id), append(reasons, reason)
	}
	return ids, reasons, rows.Err()
}

// requeue clears the failure state of the listed rows that are still given
// up and stamps the campaign; it returns the rows it changed. A row whose
// failed peel was a re-peel of instructions already stored (no raw text)
// goes back to ok, so its older fingerprint queues it again.
func (c RetryCampaign) requeue(ctx context.Context, ids []string) ([]string, error) {
	args := []any{c.ID}
	ph := make([]string, len(ids))
	for i, id := range ids {
		args = append(args, id)
		ph[i] = "$" + strconv.Itoa(i+2)
	}
	rows, err := c.DB.QueryContext(ctx, `UPDATE opportunities SET
  attributes = (COALESCE(attributes,'{}'::jsonb) - 'how_to_apply_peel' - 'how_to_apply_peel_attempts'
                - 'how_to_apply_peel_failed_at' - 'how_to_apply_peel_error'
                - 'how_to_apply_peel_unavailable_at' - 'how_to_apply_peel_unavailable_count')
    || jsonb_build_object('`+RetryCampaignKey+`', $1::text)
    || (CASE WHEN description_raw IS NULL AND btrim(COALESCE(how_to_apply,'')) <> ''
                  THEN jsonb_build_object('how_to_apply_peel', 'ok') ELSE '{}'::jsonb END)
 WHERE canonical_id IN (`+strings.Join(ph, ",")+`) AND `+campaignPredicate+`
RETURNING canonical_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("howtoapply: retry campaign: requeue: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var done []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("howtoapply: retry campaign: requeue scan: %w", err)
		}
		done = append(done, id)
	}
	return done, rows.Err()
}
