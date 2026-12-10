//go:build integration

package howtoapply_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
)

// memAudit records audit changes in memory (the log lives in the crawl
// database, a different store from the catalog).
type memAudit struct{ changes []adminaudit.Change }

func (m *memAudit) Record(_ context.Context, c adminaudit.Change) error {
	m.changes = append(m.changes, c)
	return nil
}

// The setup-Job campaign returns given-up rows to the backlog once each,
// bounded per run, with an intent and an outcome audit row per batch; a
// row it re-queued that fails again is not re-queued by it again.
func TestRetryCampaign_RequeuesGivenUpRowsOnceAndAudited(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	now := time.Now()
	failed := func(reason string) string {
		b, _ := json.Marshal(map[string]any{"how_to_apply_peel": "failed", "how_to_apply_peel_attempts": 5,
			"how_to_apply_peel_failed_at": "2026-12-05T00:00:00Z", "how_to_apply_peel_error": reason})
		return string(b)
	}
	seedRaw(t, db, "f-1", "One", "excerpt", "", body, failed("unavailable"), now.Add(-time.Hour))
	seed(t, db, "f-2", "Two", body, "", failed("all_segments_picked"), now.Add(-2*time.Hour))
	seed(t, db, "f-3", "Three", body, "", `{"how_to_apply_peel":"failed","how_to_apply_peel_attempts":5}`, now.Add(-3*time.Hour))
	seed(t, db, "ok-1", "Done", body, "Email us", `{"how_to_apply_peel":"ok"}`, now)

	byReason, err := howtoapply.CountGivenUpByReason(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"unavailable": 1, "all_segments_picked": 1, "unknown": 1}, byReason)

	audit := &memAudit{}
	c := howtoapply.RetryCampaign{DB: db, Audit: audit, ID: "test-campaign", Limit: 2, BatchSize: 1}
	rep, err := c.Run(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, rep.Requeued, "bounded by Limit")
	require.Equal(t, map[string]int64{"unavailable": 1, "all_segments_picked": 1}, rep.ByReason)
	require.Len(t, audit.changes, 4, "an intent and an outcome row per batch")
	for i, ch := range audit.changes {
		require.Equal(t, howtoapply.RetryCampaignActor, ch.ActorID)
		require.Equal(t, "how_to_apply.retry_given_up", ch.Action)
		require.Equal(t, "test-campaign", ch.ResourceID)
		want := adminaudit.PhaseIntent
		if i%2 == 1 {
			want = adminaudit.PhaseOutcome
		}
		require.Equal(t, want, ch.Phase)
	}

	var attrs map[string]any
	var raw string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT attributes::text FROM opportunities WHERE canonical_id='f-1'`).Scan(&raw))
	require.NoError(t, json.Unmarshal([]byte(raw), &attrs))
	require.NotContains(t, attrs, "how_to_apply_peel")
	require.NotContains(t, attrs, "how_to_apply_peel_attempts")
	require.NotContains(t, attrs, "how_to_apply_peel_error")
	require.Equal(t, "test-campaign", attrs[howtoapply.RetryCampaignKey])
	backlog, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.EqualValues(t, 2, backlog.Total(), "the re-queued rows are back in the backlog")

	// The next run takes the rest; a re-queued row that failed again stays.
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET attributes = attributes || '{"how_to_apply_peel":"failed"}' WHERE canonical_id='f-1'`)
	require.NoError(t, err)
	c.Limit = 100
	rep, err = c.Run(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, rep.Requeued)
	require.Equal(t, map[string]int64{"unknown": 1}, rep.ByReason)
	var mark string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT attributes->>'how_to_apply_peel' FROM opportunities WHERE canonical_id='f-1'`).Scan(&mark))
	require.Equal(t, "failed", mark)

	// Nothing left: a re-run changes and audits nothing.
	n := len(audit.changes)
	rep, err = c.Run(ctx)
	require.NoError(t, err)
	require.Zero(t, rep.Requeued)
	require.Len(t, audit.changes, n)
}

// The audit intent is written before the change: if it cannot be, nothing
// is re-queued.
func TestRetryCampaign_RefusesWithoutAudit(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	seed(t, db, "f-1", "One", body, "", `{"how_to_apply_peel":"failed"}`, time.Now())
	_, err := howtoapply.RetryCampaign{DB: db, Audit: failingAudit{}, ID: "c", Limit: 10}.Run(ctx)
	require.Error(t, err)
	n, err := howtoapply.CountGivenUp(ctx, db)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

type failingAudit struct{}

func (failingAudit) Record(context.Context, adminaudit.Change) error { return context.DeadlineExceeded }

// A row whose re-peel under a newer algorithm failed (instructions stored,
// no raw text, an older fingerprint) goes back to the backlog as peeled by
// the older algorithm, by the campaign and by the admin retry alike.
func TestRetry_RepeelFailuresReturnToTheBacklog(t *testing.T) {
	ctx := context.Background()
	for name, retry := range map[string]func(*sql.DB) error{
		"campaign": func(db *sql.DB) error {
			_, err := howtoapply.RetryCampaign{DB: db, Audit: &memAudit{}, ID: "c", Limit: 10}.Run(ctx)
			return err
		},
		"admin": func(db *sql.DB) error {
			_, err := howtoapply.RetryGivenUp(ctx, db, 10)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := newBackfillDB(t)
			seed(t, db, "repeel", "Engineer", body, "Email jobs@example.test",
				`{"how_to_apply_peel":"failed","how_to_apply_peel_src":"v1:abc","how_to_apply_peel_attempts":5}`, time.Now())
			require.NoError(t, retry(db))
			backlog, err := howtoapply.CountBacklog(ctx, db)
			require.NoError(t, err)
			require.EqualValues(t, 1, backlog.Total(), "the row is waiting for a peel again")
			var mark string
			require.NoError(t, db.QueryRowContext(ctx, `SELECT COALESCE(attributes->>'how_to_apply_peel','') FROM opportunities WHERE canonical_id='repeel'`).Scan(&mark))
			require.Equal(t, "ok", mark)
		})
	}
}
