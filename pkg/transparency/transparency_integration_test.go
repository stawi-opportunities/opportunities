//go:build integration

package transparency_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/transparency"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestMain(m *testing.M) { os.Exit(testhelpers.RunMain(m)) }

func record(t *testing.T, store *applications.OutcomeStore, in applications.OutcomeEventInput) {
	t.Helper()
	res, err := store.Record(context.Background(), in)
	require.NoError(t, err)
	require.True(t, res.Recorded)
}

func atsInterview(app, candidate string, at time.Time) applications.OutcomeEventInput {
	return applications.OutcomeEventInput{
		CandidateID: candidate, ApplicationID: app,
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: at, DedupeKey: "ats:interview:" + app,
		Provider: "stawi_hire", ConnectionID: "conn-test", ExternalEventID: "evt-interview-" + app,
	}
}

func atsHire(app, candidate string, at time.Time) applications.OutcomeEventInput {
	return applications.OutcomeEventInput{
		CandidateID: candidate, ApplicationID: app,
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeHired, Verification: applications.VerificationATSReported,
		OccurredAt: at, DedupeKey: "ats:hire:" + app,
		Provider: "stawi_hire", ConnectionID: "conn-test", ExternalEventID: "evt-hire-" + app,
	}
}

func emailOutcome(app, candidate, msg string, outcome applications.Outcome, ver applications.OutcomeVerification, at time.Time) applications.OutcomeEventInput {
	return applications.OutcomeEventInput{
		CandidateID: candidate, ApplicationID: app,
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
		Outcome: outcome, Verification: ver, OccurredAt: at,
		DedupeKey:           "email_signal:conn-" + app + ":" + msg + ":confirmed",
		MailboxConnectionID: "conn-" + app, MailboxMessageID: msg,
	}
}

func TestAggregateAndRefreshReconcileLedgerBillingAndModeration(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	appliedAt := t0.Add(-20 * 24 * time.Hour)

	// Five ATS-reported (ats_reported) interviews and hires, durations 2..10
	// days from applied to interview, hired 15 days after applying.
	for i, days := range []int{2, 4, 6, 8, 10} {
		app := "app_ats_" + string(rune('a'+i))
		candidate := "cand_ats_" + string(rune('a'+i))
		record(t, store, applications.OutcomeEventInput{
			CandidateID: candidate, ApplicationID: app, Source: applications.SourceExternal,
			EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
			Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
		})
		record(t, store, atsInterview(app, candidate, appliedAt.Add(time.Duration(days)*24*time.Hour)))
		record(t, store, atsHire(app, candidate, appliedAt.Add(15*24*time.Hour)))
	}

	// Five two-source verified (corroborated) interviews and hires, durations
	// 1,3,5,7,9 days. ATS and email independently agree on each milestone.
	for i, days := range []int{1, 3, 5, 7, 9} {
		app := "app_corr_" + string(rune('a'+i))
		candidate := "cand_corr_" + string(rune('a'+i))
		record(t, store, applications.OutcomeEventInput{
			CandidateID: candidate, ApplicationID: app, Source: applications.SourceExternal,
			EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
			Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
		})
		interviewAt := appliedAt.Add(time.Duration(days) * 24 * time.Hour)
		record(t, store, atsInterview(app, candidate, interviewAt))
		record(t, store, emailOutcome(app, candidate, "msg-int-"+app,
			applications.OutcomeInterview, applications.VerificationEmailConfirmed, interviewAt.Add(time.Hour)))
		hireAt := appliedAt.Add(15 * 24 * time.Hour)
		record(t, store, atsHire(app, candidate, hireAt))
		record(t, store, emailOutcome(app, candidate, "msg-hire-"+app,
			applications.OutcomeHired, applications.VerificationEmailConfirmed, hireAt.Add(time.Hour)))
	}

	// Five email-only interviews and hires: tracked for the seeker, shown
	// only in the separately labelled email-only figure.
	for i := 0; i < 5; i++ {
		app := "app_email_" + string(rune('a'+i))
		candidate := "cand_email_" + string(rune('a'+i))
		record(t, store, applications.OutcomeEventInput{
			CandidateID: candidate, ApplicationID: app, Source: applications.SourceExternal,
			EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
			Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
		})
		record(t, store, emailOutcome(app, candidate, "msg-int-email-"+app,
			applications.OutcomeInterview, applications.VerificationEmailDetected,
			appliedAt.Add(3*24*time.Hour)))
		record(t, store, emailOutcome(app, candidate, "msg-hire-email-"+app,
			applications.OutcomeHired, applications.VerificationEmailConfirmed,
			appliedAt.Add(18*24*time.Hour)))
	}

	// Candidate-reported outcomes are never public verified figures.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_self", ApplicationID: "app_self", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_self", ApplicationID: "app_self", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventInterview, Outcome: applications.OutcomeInterview,
		Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt.Add(4 * 24 * time.Hour),
		DedupeKey: "candidate:self-interview",
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_self", ApplicationID: "app_self", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventOutcome, Outcome: applications.OutcomeHired,
		Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt.Add(8 * 24 * time.Hour),
		DedupeKey: "candidate:self-hire",
	})

	// A disputed ATS hire (ATS and email disagree at the same time) pauses.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_disputed", ApplicationID: "app_disputed", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
	})
	disputedAt := appliedAt.Add(16 * 24 * time.Hour)
	record(t, store, atsHire("app_disputed", "cand_disputed", disputedAt))
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_disputed", ApplicationID: "app_disputed",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventOutcome,
		Outcome: applications.OutcomeNotSelected, Verification: applications.VerificationEmailDetected,
		OccurredAt: disputedAt, DedupeKey: "email_signal:conn-disputed:msg-reject:detected",
		MailboxConnectionID: "conn-disputed", MailboxMessageID: "msg-reject",
	})

	// A cancelled interview is not counted.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_cancel", ApplicationID: "app_cancel", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
	})
	record(t, store, atsInterview("app_cancel", "cand_cancel", appliedAt.Add(5*24*time.Hour)))
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_cancel", ApplicationID: "app_cancel", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventInterviewCancelled, Outcome: applications.OutcomeInterviewCancelled,
		Verification:        applications.VerificationEmailDetected,
		OccurredAt:          appliedAt.Add(6 * 24 * time.Hour),
		DedupeKey:           "email_signal:conn-cancel:msg-cancel:detected",
		MailboxConnectionID: "conn-cancel", MailboxMessageID: "msg-cancel",
	})

	// Outside the trailing 30-day window: excluded from every count.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_old", ApplicationID: "app_old", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationCandidateReported, OccurredAt: t0.Add(-60 * 24 * time.Hour),
	})
	record(t, store, atsInterview("app_old", "cand_old", t0.Add(-35*24*time.Hour)))
	record(t, store, atsHire("app_old", "cand_old", t0.Add(-33*24*time.Hour)))

	// Billing: 10 paid checkouts in the window, 5 with recorded refunds
	// (status refunded or partial/full refund_state); pending and old rows
	// are excluded.
	insertCheckout := func(prompt, status string, paidAt *time.Time, refundState string) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_checkouts
			(prompt_id, candidate_id, plan_id, status, paid_at, refund_state)
			VALUES ($1, $2, 'starter', $3, $4, $5)`, prompt, "cand_"+prompt, status, paidAt, refundState)
		require.NoError(t, err)
	}
	paidAt := t0.Add(-24 * time.Hour)
	for i := 0; i < 5; i++ {
		insertCheckout("pay_plain_"+string(rune('a'+i)), "paid", &paidAt, "")
	}
	insertCheckout("pay_refunded_a", "refunded", &paidAt, "")
	insertCheckout("pay_refunded_b", "refunded", &paidAt, "")
	insertCheckout("pay_full_a", "paid", &paidAt, "full")
	insertCheckout("pay_full_b", "paid", &paidAt, "full")
	insertCheckout("pay_partial_a", "paid", &paidAt, "partial")
	insertCheckout("pay_pending_a", "pending", nil, "")
	insertCheckout("pay_pending_b", "pending", nil, "")
	oldPaid := t0.Add(-40 * 24 * time.Hour)
	insertCheckout("pay_old_a", "paid", &oldPaid, "")
	insertCheckout("pay_old_b", "refunded", &oldPaid, "")
	insertCheckout("pay_failed_a", "failed", nil, "")

	// Moderation: 6 scam removals in the window (classifier, flag threshold,
	// operator confirmed hide); non-scam hides and old removals are excluded.
	insertListing := func(id, slug, hiddenReason string, hidden bool, updatedAt time.Time) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, apply_url, status, hidden, hidden_reason, updated_at)
			VALUES ($1, $2, 'job', 'Test job', 'https://example.test/apply', 'active', $3, NULLIF($4, ''), $5)`,
			id, slug, hidden, hiddenReason, updatedAt)
		require.NoError(t, err)
	}
	insertListing("c1", "scam-1", "moderation: scam classifier (score=95; fee)", true, t0.Add(-24*time.Hour))
	insertListing("c2", "scam-2", "moderation: scam classifier (score=90; mlm)", true, t0.Add(-24*time.Hour))
	insertListing("c3", "scam-3", "moderation: scam classifier (score=95; fee)", true, t0.Add(-24*time.Hour))
	insertListing("c4", "scam-4", "moderation: scam classifier (score=95; fee)", true, t0.Add(-24*time.Hour))
	insertListing("c5", "scam-5", "flag_resolved_hide: confirmed scam", true, t0.Add(-24*time.Hour))
	insertListing("c6", "scam-6", "scam flag threshold", true, t0.Add(-24*time.Hour))
	insertListing("c7", "not-hidden", "moderation: scam classifier (score=95; fee)", false, t0.Add(-24*time.Hour))
	insertListing("c8", "held", "held: review", true, t0.Add(-24*time.Hour))
	insertListing("c9", "old-scam", "moderation: scam classifier (score=95; fee)", true, t0.Add(-40*24*time.Hour))

	raw, err := transparency.Aggregate(ctx, db, t0.Add(-30*24*time.Hour), t0)
	require.NoError(t, err)
	require.Equal(t, transparency.OutcomeRaw{ATSReported: 5, Corroborated: 5, EmailOnly: 5}, raw.Interviews)
	require.Equal(t, transparency.OutcomeRaw{ATSReported: 5, Corroborated: 5, EmailOnly: 5}, raw.Hires)
	require.EqualValues(t, 10, raw.InterviewTimingSamples,
		"only applied -> ATS-confirmed/corroborated interview durations")
	require.InDelta(t, 5.5, raw.MedianTimeToInterviewDays, 1e-9,
		"median of 1..10 day durations")
	require.EqualValues(t, 10, raw.PaidCheckouts, "paid checkouts in the window")
	require.EqualValues(t, 5, raw.RefundedCheckouts, "recorded full or partial refunds")
	require.EqualValues(t, 6, raw.ScamListingsRemoved, "hidden scam listings updated in the window")

	// The service computes from the same aggregate and persists the
	// suppressed snapshot for the UTC day, idempotently.
	svc := transparency.NewService(db)
	svc.Now = func() time.Time { return t0 }
	_, found, err := svc.Latest(ctx)
	require.NoError(t, err)
	require.False(t, found, "no snapshot before the first successful refresh")

	snap, err := svc.Refresh(ctx)
	require.NoError(t, err)
	require.Equal(t, "2027-01-02", snap.SnapshotDate)
	require.Equal(t, t0.Add(-30*24*time.Hour), snap.WindowStart)
	require.Equal(t, t0, snap.WindowEnd)
	require.EqualValues(t, 10, *snap.Interviews.ATSConfirmed.Value)
	require.EqualValues(t, 5, *snap.Interviews.TwoSourceVerified.Value)
	require.EqualValues(t, 5, *snap.Interviews.EmailOnly.Value)
	require.EqualValues(t, 10, *snap.Hires.ATSConfirmed.Value)
	require.EqualValues(t, 5, *snap.Hires.TwoSourceVerified.Value)
	require.EqualValues(t, 5, *snap.Hires.EmailOnly.Value)
	require.InDelta(t, 5.5, *snap.MedianTimeToInterviewDays.Value, 1e-9)
	require.EqualValues(t, 10, *snap.Refunds.PaidCheckouts.Value)
	require.EqualValues(t, 5, *snap.Refunds.Refunded.Value)
	require.InDelta(t, 0.5, *snap.Refunds.Rate.Value, 1e-9)
	require.EqualValues(t, 6, *snap.ScamListingsRemoved.Value)

	latest, found, err := svc.Latest(ctx)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, snap, latest)

	// A retry on the same day upserts the same row (no duplicate snapshots).
	_, err = svc.Refresh(ctx)
	require.NoError(t, err)
	var rows int
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT count(*) FROM public_transparency_snapshots`).Scan(&rows))
	require.Equal(t, 1, rows)

	// Nothing raw is persisted: the stored payload decodes back to the same
	// suppressed public snapshot.
	var payload []byte
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT payload FROM public_transparency_snapshots`).Scan(&payload))
	var stored transparency.Snapshot
	require.NoError(t, json.Unmarshal(payload, &stored))
	require.Equal(t, snap, stored)
}

func TestAggregateSuppressesSmallGroupsFromRealRows(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	appliedAt := t0.Add(-20 * 24 * time.Hour)

	// 2 ATS-only interviews + 3 corroborated interviews + 1 email-only
	// interview; 4 paid checkouts with 2 refunded; 2 scam removals.
	for i := 0; i < 2; i++ {
		app := "small_ats_" + string(rune('a'+i))
		record(t, store, applications.OutcomeEventInput{
			CandidateID: app, ApplicationID: app, Source: applications.SourceExternal,
			EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
			Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
		})
		record(t, store, atsInterview(app, app, appliedAt.Add(2*24*time.Hour)))
	}
	for i := 0; i < 3; i++ {
		app := "small_corr_" + string(rune('a'+i))
		record(t, store, applications.OutcomeEventInput{
			CandidateID: app, ApplicationID: app, Source: applications.SourceExternal,
			EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
			Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
		})
		at := appliedAt.Add(3 * 24 * time.Hour)
		record(t, store, atsInterview(app, app, at))
		record(t, store, emailOutcome(app, app, "msg-"+app,
			applications.OutcomeInterview, applications.VerificationEmailConfirmed, at.Add(time.Hour)))
	}
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "small_email", ApplicationID: "small_email", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationCandidateReported, OccurredAt: appliedAt,
	})
	record(t, store, emailOutcome("small_email", "small_email", "msg-e",
		applications.OutcomeInterview, applications.VerificationEmailDetected, appliedAt.Add(4*24*time.Hour)))

	paidAt := t0.Add(-24 * time.Hour)
	for i := 0; i < 4; i++ {
		status, refundState := "paid", ""
		if i < 2 {
			status, refundState = "refunded", ""
		}
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_checkouts
			(prompt_id, candidate_id, plan_id, status, paid_at, refund_state)
			VALUES ($1, $2, 'starter', $3, $4, $5)`,
			"small_pay_"+string(rune('a'+i)), "cand_small", status, paidAt, refundState)
		require.NoError(t, err)
	}
	for i := 0; i < 2; i++ {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, apply_url, status, hidden, hidden_reason, updated_at)
			VALUES ($1, $2, 'job', 'Test job', 'https://example.test/apply', 'active', true,
			        'moderation: scam classifier (score=95; fee)', $3)`,
			"sc"+string(rune('a'+i)), "small-scam-"+string(rune('a'+i)), paidAt)
		require.NoError(t, err)
	}

	svc := transparency.NewService(db)
	svc.Now = func() time.Time { return t0 }
	snap, err := svc.Refresh(ctx)
	require.NoError(t, err)

	// Every non-zero cell is below k=5 except refund paid basis (4, also
	// below k): all withheld; zeros are still published as 0.
	require.True(t, snap.Interviews.ATSConfirmed.Suppressed)
	require.True(t, snap.Interviews.TwoSourceVerified.Suppressed)
	require.True(t, snap.Interviews.EmailOnly.Suppressed)
	require.True(t, snap.MedianTimeToInterviewDays.Suppressed)
	require.True(t, snap.Hires.ATSConfirmed.Published())
	require.EqualValues(t, 0, *snap.Hires.ATSConfirmed.Value)
	require.True(t, snap.Refunds.PaidCheckouts.Suppressed)
	require.True(t, snap.Refunds.Refunded.Suppressed)
	require.True(t, snap.Refunds.Rate.Suppressed)
	require.True(t, snap.ScamListingsRemoved.Suppressed)
	require.Nil(t, snap.Interviews.ATSConfirmed.Value)
	require.Nil(t, snap.MedianTimeToInterviewDays.Value)
	require.Nil(t, snap.Refunds.Rate.Value)

	// Stored payload contains no withheld raw values.
	var payload []byte
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT payload FROM public_transparency_snapshots`).Scan(&payload))
	var stored transparency.Snapshot
	require.NoError(t, json.Unmarshal(payload, &stored))
	require.Equal(t, snap, stored)
}
