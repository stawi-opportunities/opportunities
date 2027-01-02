//go:build integration

package moderation_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func newScamDB(t *testing.T) *gorm.DB {
	t.Helper()
	ctx := context.Background()
	conn := testhelpers.PostgresContainerNoMigrate(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.Exec(`CREATE TABLE opportunities (
		canonical_id varchar(20) PRIMARY KEY,
		slug text UNIQUE NOT NULL,
		kind text NOT NULL DEFAULT 'job',
		source_id varchar(20),
		title text NOT NULL,
		description text,
		issuing_entity text,
		status text NOT NULL DEFAULT 'active',
		hidden boolean NOT NULL DEFAULT false,
		hidden_reason text,
		attributes jsonb NOT NULL DEFAULT '{}'::jsonb,
		created_at timestamptz NOT NULL DEFAULT now(),
		updated_at timestamptz NOT NULL DEFAULT now()
	)`).Error)
	require.NoError(t, g.Exec(`CREATE TABLE opportunity_flags (
		id varchar(20) PRIMARY KEY,
		opportunity_slug varchar(255) NOT NULL,
		opportunity_kind varchar(40) NOT NULL DEFAULT 'job',
		submitted_by varchar(64) NOT NULL,
		reason varchar(20) NOT NULL,
		description text,
		resolved_at timestamptz,
		resolved_by varchar(64) NOT NULL DEFAULT '',
		resolution_action varchar(20) NOT NULL DEFAULT '',
		created_at timestamptz NOT NULL DEFAULT now(),
		updated_at timestamptz NOT NULL DEFAULT now(),
		deleted_at timestamptz
	)`).Error)
	return g
}

func insertScamListing(t *testing.T, g *gorm.DB, id, slug, sourceID, title, description, company string, attrs string) {
	t.Helper()
	if attrs == "" {
		attrs = "{}"
	}
	require.NoError(t, g.Exec(`INSERT INTO opportunities
		(canonical_id, slug, kind, source_id, title, description, issuing_entity, status, hidden, attributes, updated_at)
		VALUES (?, ?, 'job', NULLIF(?, ''), ?, ?, NULLIF(?, ''), 'active', false, ?::jsonb, now())`,
		id, slug, sourceID, title, description, company, attrs).Error)
}

func insertScamFlag(t *testing.T, g *gorm.DB, id, slug, by string, createdAt time.Time, resolved bool) {
	t.Helper()
	var resolvedAt any
	if resolved {
		resolvedAt = createdAt.Add(time.Minute)
	}
	require.NoError(t, g.Exec(`INSERT INTO opportunity_flags
		(id, opportunity_slug, submitted_by, reason, created_at, resolved_at)
		VALUES (?, ?, ?, ?, ?, ?)`, id, slug, by, string(domain.FlagScam), createdAt, resolvedAt).Error)
}

func informalSnapshot() string {
	return `{"moderation":{"assessment":{"score":75,"verdict":"hold","hold_reason":"fee","reasons":[{"code":"fee","detail":"asks the applicant to pay","points":60}],"source_reputation":{"source_id":"src-informal","informal":true}}}}`
}

func TestScamService_ClassifierRemovalRecordsReasonsAndHandlingTime(t *testing.T) {
	g := newScamDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	svc := moderation.NewScamService(func(context.Context, bool) *gorm.DB { return g })
	svc.Now = func() time.Time { return now }

	insertScamListing(t, g, "c-fee", "fee-1", "src-informal", "Cleaner",
		"Pay Ksh 500 to apply for this cleaning job.", "", informalSnapshot())
	insertScamFlag(t, g, "f1", "fee-1", "user-1", now.Add(-2*time.Hour), false)

	ev, err := svc.Evaluate(t.Context(), "fee-1")
	require.NoError(t, err)
	require.Equal(t, 1, ev.FlagCount)
	require.NotNil(t, ev.FirstReportedAt)
	require.Equal(t, 95, ev.Assessment.Score)
	require.Equal(t, crawlaccept.ScamVerdictRemove, ev.Assessment.Verdict)
	require.Equal(t, []string{
		crawlaccept.ScamReasonFee,
		crawlaccept.ScamReasonUserFlags + ":1",
		crawlaccept.ScamReasonSourceInformal,
	}, crawlaccept.ScamReasonCodes(ev.Assessment))

	res, err := svc.EvaluateAndAct(t.Context(), "fee-1")
	require.NoError(t, err)
	require.Equal(t, moderation.ScamActionRemoved, res.Action)
	require.Equal(t, moderation.ScamHandledByClassifier, res.HandledBy)
	require.NotNil(t, res.HandlingSeconds)
	require.EqualValues(t, 7200, *res.HandlingSeconds)
	wantReason := "moderation: scam classifier (score=95; fee,user_flags:1,source_informal)"
	require.Equal(t, wantReason, res.HiddenReason)

	var row struct {
		Hidden       bool
		HiddenReason string
		Attributes   json.RawMessage
	}
	require.NoError(t, g.Raw(`SELECT hidden, COALESCE(hidden_reason,'') AS hidden_reason, attributes
		FROM opportunities WHERE slug = 'fee-1'`).Scan(&row).Error)
	require.True(t, row.Hidden)
	require.Equal(t, wantReason, row.HiddenReason)
	var stored struct {
		Moderation struct {
			Assessment crawlaccept.ScamAssessment `json:"assessment"`
			Removal    struct {
				Action          string `json:"action"`
				HandledBy       string `json:"handled_by"`
				Reason          string `json:"reason"`
				HandledAt       string `json:"handled_at"`
				FirstReportedAt string `json:"first_reported_at"`
				HandlingSeconds *int64 `json:"handling_seconds"`
				FlagCount       int    `json:"flag_count"`
			} `json:"removal"`
		} `json:"moderation"`
	}
	require.NoError(t, json.Unmarshal(row.Attributes, &stored))
	require.Equal(t, 95, stored.Moderation.Assessment.Score)
	require.Equal(t, "remove", stored.Moderation.Assessment.Verdict)
	require.Equal(t, "scam_classifier", stored.Moderation.Removal.HandledBy)
	require.EqualValues(t, 7200, *stored.Moderation.Removal.HandlingSeconds)
	require.Equal(t, "2027-01-02T10:00:00Z", stored.Moderation.Removal.FirstReportedAt)
	require.Equal(t, "2027-01-02T12:00:00Z", stored.Moderation.Removal.HandledAt)
	require.Equal(t, 1, stored.Moderation.Removal.FlagCount)
	require.Equal(t, wantReason, stored.Moderation.Removal.Reason)

	// Idempotent: a second pass changes nothing.
	again, err := svc.EvaluateAndAct(t.Context(), "fee-1")
	require.NoError(t, err)
	require.Equal(t, moderation.ScamActionUnchanged, again.Action)

	metrics, err := svc.Metrics(t.Context(), now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, metrics.Removed)
	require.Equal(t, 1, metrics.WithHandlingTime)
	require.Equal(t, 1, metrics.Within24h)
	require.EqualValues(t, 7200, metrics.MaxHandlingSeconds)
	require.InDelta(t, 7200, metrics.AvgHandlingSeconds, 0.01)
	require.Equal(t, map[string]int{moderation.ScamHandledByClassifier: 1}, metrics.ByActor)
}

func TestScamService_SweepRemovesConfirmedAndThresholdListingsOnly(t *testing.T) {
	g := newScamDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	svc := moderation.NewScamService(func(context.Context, bool) *gorm.DB { return g })
	svc.Now = func() time.Time { return now }

	insertScamListing(t, g, "c-fee", "fee-flag", "src-informal", "Cleaner",
		"Pay Ksh 500 to apply for this cleaning job.", "", informalSnapshot())
	insertScamFlag(t, g, "f1", "fee-flag", "user-1", now.Add(-2*time.Hour), false)

	insertScamListing(t, g, "c-legit", "legit-flagged", "", "Credit Officer",
		"Compute and collect loan processing fees from borrowers.", "Acme Bank", "")
	insertScamFlag(t, g, "f2", "legit-flagged", "user-2", now.Add(-3*time.Hour), false)

	insertScamListing(t, g, "c-three", "three-flags", "", "Accountant",
		"Reconcile accounts and prepare monthly reports for the branch.", "Acme Bank", "")
	for i, by := range []string{"u1", "u2", "u3"} {
		insertScamFlag(t, g, "f3-"+by, "three-flags", by, now.Add(-time.Duration(3-i)*time.Hour), false)
	}

	insertScamListing(t, g, "c-mlm", "mlm-flag", "", "Sales agents",
		"Join our network marketing team and be your own boss.", "", "")
	insertScamFlag(t, g, "f4", "mlm-flag", "user-4", now.Add(-90*time.Minute), false)

	res, err := svc.Sweep(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, 4, res.Scanned)
	require.Equal(t, 3, res.Removed)
	require.Equal(t, 1, res.Unchanged)
	require.Zero(t, res.Failures)
	require.Equal(t, 3, res.Within24h)

	hiddenState := func(slug string) (bool, string) {
		var row struct {
			Hidden       bool
			HiddenReason string
		}
		require.NoError(t, g.Raw(`SELECT hidden, COALESCE(hidden_reason,'') AS hidden_reason
			FROM opportunities WHERE slug = ?`, slug).Scan(&row).Error)
		return row.Hidden, row.HiddenReason
	}
	hidden, reason := hiddenState("fee-flag")
	require.True(t, hidden)
	require.Equal(t, "moderation: scam classifier (score=95; fee,user_flags:1,source_informal)", reason)
	hidden, _ = hiddenState("legit-flagged")
	require.False(t, hidden, "one report on a legitimate fee-handling job is not removed")
	hidden, reason = hiddenState("three-flags")
	require.True(t, hidden)
	require.Equal(t, "moderation: scam flag threshold (flags=3; score=60)", reason)
	hidden, reason = hiddenState("mlm-flag")
	require.True(t, hidden)
	require.Equal(t, "moderation: scam classifier (score=90; mlm,user_flags:1)", reason)

	metrics, err := svc.Metrics(t.Context(), now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 3, metrics.Removed)
	require.Equal(t, 3, metrics.WithHandlingTime)
	require.Equal(t, 2, metrics.ByActor[moderation.ScamHandledByClassifier])
	require.Equal(t, 1, metrics.ByActor[moderation.ScamHandledByFlagThreshold])

	// A second sweep only sees the remaining live flagged listing.
	again, err := svc.Sweep(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, again.Scanned)
	require.Zero(t, again.Removed)
	require.Equal(t, 1, again.Unchanged)
}

func TestScamService_SourceHistoryContributesToReputation(t *testing.T) {
	g := newScamDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	svc := moderation.NewScamService(func(context.Context, bool) *gorm.DB { return g })
	svc.Now = func() time.Time { return now }

	insertScamListing(t, g, "c-target", "target", "src-bad", "Accountant",
		"Reconcile accounts and prepare monthly reports for the branch.", "Acme Bank", "")
	insertScamFlag(t, g, "t1", "target", "user-1", now.Add(-time.Hour), false)

	insertScamListing(t, g, "c-other1", "other-1", "src-bad", "Cleaner", "Cleaner needed in town.", "Acme", "")
	insertScamListing(t, g, "c-other2", "other-2", "src-bad", "Driver", "Driver needed in town.", "Acme", "")
	insertScamFlag(t, g, "o1", "other-1", "user-2", now.Add(-2*time.Hour), false)
	insertScamFlag(t, g, "o2", "other-2", "user-3", now.Add(-2*time.Hour), false)
	require.NoError(t, g.Exec(`INSERT INTO opportunities
		(canonical_id, slug, kind, source_id, title, description, status, hidden, hidden_reason, updated_at)
		VALUES ('c-removed', 'removed-1', 'job', 'src-bad', 'Cook', 'Cook needed.', 'active', true,
		        'moderation: scam classifier (score=95; fee)', now())`).Error)

	ev, err := svc.Evaluate(t.Context(), "target")
	require.NoError(t, err)
	require.Equal(t, 2, ev.Assessment.SourceReputation.FlaggedListings)
	require.Equal(t, 1, ev.Assessment.SourceReputation.RemovedListings)
	// flag 20 + source_flagged 10 + source_removed 15 = 45 (hold, not remove).
	require.Equal(t, 45, ev.Assessment.Score)
	require.Equal(t, crawlaccept.ScamVerdictHold, ev.Assessment.Verdict)
	require.Contains(t, crawlaccept.ScamReasonCodes(ev.Assessment), crawlaccept.ScamReasonSourceFlagged)
	require.Contains(t, crawlaccept.ScamReasonCodes(ev.Assessment), crawlaccept.ScamReasonSourceRemoved)
}

func TestScamService_RecordOperatorRemovalRecordsHandlingAndPreservesEarlierRemoval(t *testing.T) {
	g := newScamDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	svc := moderation.NewScamService(func(context.Context, bool) *gorm.DB { return g })
	svc.Now = func() time.Time { return now }

	insertScamListing(t, g, "c-op", "op-hidden", "", "Cleaner",
		"Cleaner needed in town.", "Acme", "")
	insertScamFlag(t, g, "op1", "op-hidden", "user-1", now.Add(-3*time.Hour), false)
	// The moderator's hide action has already hidden it (as the API does
	// before recording handling metadata).
	require.NoError(t, g.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'flag_resolved_hide: confirmed scam'
		WHERE slug = 'op-hidden'`).Error)

	res, err := svc.RecordOperatorRemoval(t.Context(), "op-hidden", "flag_resolved_hide: confirmed scam", "operator-7")
	require.NoError(t, err)
	require.Equal(t, moderation.ScamActionRemoved, res.Action)
	require.Equal(t, moderation.ScamHandledByOperator, res.HandledBy)
	require.NotNil(t, res.HandlingSeconds)
	require.EqualValues(t, 10800, *res.HandlingSeconds)

	var row struct {
		HiddenReason string
		Attributes   json.RawMessage
	}
	require.NoError(t, g.Raw(`SELECT hidden_reason, attributes FROM opportunities WHERE slug = 'op-hidden'`).Scan(&row).Error)
	require.Equal(t, "flag_resolved_hide: confirmed scam", row.HiddenReason)
	var stored struct {
		Moderation struct {
			Removal map[string]any `json:"removal"`
		} `json:"moderation"`
	}
	require.NoError(t, json.Unmarshal(row.Attributes, &stored))
	require.Equal(t, "operator", stored.Moderation.Removal["handled_by"])
	require.Equal(t, "operator-7", stored.Moderation.Removal["operator"])
	require.EqualValues(t, 10800, stored.Moderation.Removal["handling_seconds"])

	metrics, err := svc.Metrics(t.Context(), now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, metrics.Removed)
	require.Equal(t, 1, metrics.Within24h)
	require.Equal(t, map[string]int{moderation.ScamHandledByOperator: 1}, metrics.ByActor)
}
