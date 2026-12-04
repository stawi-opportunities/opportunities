//go:build integration

package repository_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func (e *passEnv) capsOf(key string) []int {
	e.t.Helper()
	d, w := e.caps(key)
	return []int{d, w}
}

// pausedSubscriber subscribes profileID on billingSub, ends its period a
// minute ago (billing's and the row's) and runs the period-end sweep.
func (e *passEnv) pausedSubscriber(profileID, billingSub string) *domain.CandidateProfile {
	e.t.Helper()
	c := e.subscribe(profileID, billingSub, time.Now().UTC().Add(time.Hour))
	ended := time.Now().UTC().Add(-time.Minute)
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2, billing_period_end = $2 WHERE id = $1`, c.ID, ended)
	_, err := e.repo.FinalizeExpiredCancellations(e.ctx, 100)
	require.NoError(e.t, err)
	got := e.get(c.ID)
	require.Equal(e.t, domain.SubscriptionPastDue, got.Subscription)
	return got
}

func TestPastDue_PausesOnlyOnceThePaidPeriodEnded(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	c := e.subscribe("prof_pd", "sub_pd", now.Add(5*24*time.Hour))
	pastDue := func(periodEnd time.Time) bool {
		t.Helper()
		applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
			Kind: billing.ChangePastDue, CandidateKey: c.ID, SubscriptionID: "sub_pd", PeriodEnd: periodEnd})
		require.NoError(t, err)
		return applied
	}

	// Billing gave up collecting before the period ended (dunning): access
	// is untouched.
	require.False(t, pastDue(now.Add(5*24*time.Hour)), "billing's period still running")
	require.False(t, pastDue(time.Time{}), "no billing period: the row's is still running")
	require.False(t, pastDue(now.Add(-time.Hour)), "billing's ended but the row's runs on")
	require.Equal(t, domain.SubscriptionPaid, e.get(c.ID).Subscription)
	require.Equal(t, []int{2, 5}, e.capsOf("prof_pd"))

	// Both over: paused now, free caps, plan and billing ids kept.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, now.Add(-time.Minute))
	require.True(t, pastDue(now.Add(-time.Minute)))
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPastDue, got.Subscription)
	require.Equal(t, "starter", got.PlanID)
	require.Equal(t, "sub_pd", got.BillingSubscriptionID)
	require.Equal(t, []int{1, 3}, e.capsOf("prof_pd"))
	require.False(t, pastDue(time.Time{}), "a replay changes nothing")

	// An opted-out row is left to the sweep, which cancels it.
	o := e.subscribe("prof_pd_out", "sub_pd_out", now.Add(time.Hour))
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2, cancel_at_period_end = true WHERE id = $1`, o.ID, now.Add(-time.Minute))
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePastDue, CandidateKey: o.ID, SubscriptionID: "sub_pd_out"})
	require.NoError(t, err)
	require.False(t, applied)
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionCancelled, e.get(o.ID).Subscription)
}

// A renewal paid days after the pause restores the plan at once, for the
// full month billing opens from the payment.
func TestPaused_LateRenewalRestoresAtOnce(t *testing.T) {
	e := newPassEnv(t)
	c := e.pausedSubscriber("prof_late", "sub_late")

	// A replay of an older period (billing's first billed of a hosted
	// renewal carries the ended period) does not restore it.
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_late", PeriodEnd: *c.CurrentPeriodEnd})
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, domain.SubscriptionPastDue, e.get(c.ID).Subscription)

	// Paid ten days after the pause: billing's period runs a month from then.
	paidAt := time.Now().UTC()
	end := paidAt.AddDate(0, 1, 0).Truncate(time.Second)
	applied, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_late", PeriodEnd: end})
	require.NoError(t, err)
	require.True(t, applied)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.True(t, billing.Entitled(string(got.Subscription)))
	require.True(t, end.Equal(*got.CurrentPeriodEnd))
	require.True(t, end.Equal(*got.BillingPeriodEnd), "renews on the new period end")
	require.Zero(t, got.BillingCarrySeconds)
	require.Equal(t, "starter", got.PlanID)
	require.Equal(t, []int{2, 5}, e.capsOf("prof_late"))
}

// requireReleased checks a paused row was ended by billing: free plan,
// plan and billing link cleared, free caps.
func (e *passEnv) requireReleased(id, profile string) {
	e.t.Helper()
	got := e.get(id)
	require.Equal(e.t, domain.SubscriptionFree, got.Subscription)
	require.Empty(e.t, got.PlanID)
	require.Empty(e.t, got.BillingSubscriptionID)
	require.Nil(e.t, got.BillingPeriodEnd)
	require.Zero(e.t, got.BillingCarrySeconds)
	require.False(e.t, got.CancelAtPeriodEnd)
	require.False(e.t, got.HasBillingSubscription())
	require.Equal(e.t, []int{1, 3}, e.capsOf(profile))
}

// Billing ending a paused subscription (expired unpaid, cancelled while
// suspended, a soft cancel, or no longer known) releases the row, so the
// seeker can start a new subscription; it is no longer read from billing.
func TestPaused_BillingEndingItReleasesTheRow(t *testing.T) {
	e := newPassEnv(t)
	for _, tc := range []struct {
		name, profile, sub string
		change             func(sub string, ended time.Time) billing.SubscriptionChange
	}{
		{"expired unpaid", "prof_exp", "sub_exp", func(sub string, ended time.Time) billing.SubscriptionChange {
			return billing.SubscriptionChange{Kind: billing.ChangeCancelled, SubscriptionID: sub, PeriodEnd: ended, Ended: true}
		}},
		{"cancelled while suspended", "prof_cxl", "sub_cxl", func(sub string, _ time.Time) billing.SubscriptionChange {
			return billing.SubscriptionChange{Kind: billing.ChangeCancelled, SubscriptionID: sub, Ended: true}
		}},
		{"soft cancel of a paused plan", "prof_soft", "sub_soft", func(sub string, _ time.Time) billing.SubscriptionChange {
			return billing.SubscriptionChange{Kind: billing.ChangeCancelled, SubscriptionID: sub}
		}},
		{"billing has no such subscription", "prof_gone", "sub_gone", func(sub string, _ time.Time) billing.SubscriptionChange {
			return billing.SubscriptionChange{Kind: billing.ChangeGone, SubscriptionID: sub}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := e.pausedSubscriber(tc.profile, tc.sub)
			applied, err := e.repo.ApplySubscriptionChange(e.ctx, tc.change(tc.sub, *c.CurrentPeriodEnd))
			require.NoError(t, err)
			require.True(t, applied)
			e.requireReleased(c.ID, tc.profile)
			subs, err := e.repo.ListBillingSubscribers(e.ctx, 100)
			require.NoError(t, err)
			for _, s := range subs {
				require.NotEqual(t, c.ID, s.CandidateID, "no longer read from billing")
			}

			// A new subscription takes over the released row.
			end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
			applied, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
				Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: tc.sub + "_new", PlanCode: "starter", PeriodEnd: end})
			require.NoError(t, err)
			require.True(t, applied)
			got := e.get(c.ID)
			require.Equal(t, domain.SubscriptionPaid, got.Subscription)
			require.Equal(t, tc.sub+"_new", got.BillingSubscriptionID)
		})
	}
}

// Billing losing a subscription never ends paid time, and only the held
// subscription's loss touches the row.
func TestGone_LeavesPaidAndOtherSubscriptionsAlone(t *testing.T) {
	e := newPassEnv(t)
	paid := e.subscribe("prof_gone_paid", "sub_gone_paid", time.Now().UTC().Add(48*time.Hour))
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangeGone, SubscriptionID: "sub_gone_paid"})
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, domain.SubscriptionPaid, e.get(paid.ID).Subscription)
	require.Equal(t, "sub_gone_paid", e.get(paid.ID).BillingSubscriptionID)

	paused := e.pausedSubscriber("prof_gone_other", "sub_gone_held")
	applied, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangeGone, CandidateKey: paused.ID, SubscriptionID: "sub_gone_older"})
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, domain.SubscriptionPastDue, e.get(paused.ID).Subscription)
}

// Cancelling the renewal still keeps access to the period end, then ends
// the plan (cancelled, not paused).
func TestPaused_CancelAtPeriodEndStillCancels(t *testing.T) {
	e := newPassEnv(t)
	c := e.subscribe("prof_cape", "sub_cape", time.Now().UTC().Add(time.Hour))
	_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangeCancelled, CandidateKey: c.ID, SubscriptionID: "sub_cape"})
	require.NoError(t, err)
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPaid, e.get(c.ID).Subscription, "until the period end")

	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, time.Now().UTC().Add(-time.Minute))
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionCancelled, got.Subscription)
	require.Empty(t, got.PlanID)
}

// Carried pass days run past billing's period end; the row pauses only
// when they are used up.
func TestPaused_CarriedPassDaysRunOutFirst(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_pause_carry")
	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "chk_carry_pass", "starter")
	require.NoError(t, err)
	now := time.Now().UTC()
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, now.Add(3*24*time.Hour))
	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_pc", PlanCode: "starter", PeriodEnd: now.Add(time.Hour)})
	require.NoError(t, err)
	require.Positive(t, e.get(c.ID).BillingCarrySeconds)

	// Billing's period ended and it suspended the subscription; the
	// carried days still run.
	e.exec(`UPDATE candidate_profiles SET billing_period_end = $2 WHERE id = $1`, c.ID, now.Add(-time.Minute))
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePastDue, SubscriptionID: "sub_pc", PeriodEnd: now.Add(-time.Minute)})
	require.NoError(t, err)
	require.False(t, applied)
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPaid, e.get(c.ID).Subscription)

	// The carry runs out: paused.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, now.Add(-time.Second))
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.get(c.ID).Subscription)

	// Renewed: no carry is granted again.
	end := now.AddDate(0, 1, 0).Truncate(time.Second)
	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_pc", PeriodEnd: end})
	require.NoError(t, err)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.Zero(t, got.BillingCarrySeconds)
	require.True(t, end.Equal(*got.CurrentPeriodEnd))
}

// Rows the old dunning tier marked past_due while paid time remained are
// paid again by the sweep (with their plan's caps): pausing waits for the
// period end. The same pass pauses a row whose period ended, and never
// unpauses a past_due row that holds no billing subscription.
func TestSweep_UnpausesRowsWhosePeriodRunsOn(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	legacy := e.subscribe("prof_legacy_pd", "sub_legacy_pd", now.Add(48*time.Hour))
	e.exec(`UPDATE candidate_profiles SET subscription = 'past_due' WHERE id = $1`, legacy.ID)
	e.exec(`UPDATE candidate_match_indexes SET daily_cap = 1, weekly_cap = 3 WHERE candidate_id = $1`, "prof_legacy_pd")
	ending := e.subscribe("prof_ending_pd", "sub_ending_pd", now.Add(time.Hour))
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, ending.ID, now.Add(-time.Minute))
	stray := e.seed("prof_stray_pd")
	e.exec(`UPDATE candidate_profiles SET subscription = 'past_due', plan_id = 'starter', current_period_end = $2 WHERE id = $1`,
		stray.ID, now.Add(48*time.Hour))

	n, err := e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, n, "one paused, one unpaused, in one pass")
	require.Equal(t, domain.SubscriptionPaid, e.get(legacy.ID).Subscription)
	require.Equal(t, []int{2, 5}, e.capsOf("prof_legacy_pd"))
	require.Equal(t, domain.SubscriptionPastDue, e.get(ending.ID).Subscription)
	require.Equal(t, []int{1, 3}, e.capsOf("prof_ending_pd"))
	require.Equal(t, domain.SubscriptionPastDue, e.get(stray.ID).Subscription, "no billing subscription: not a plan to restore")
	require.Equal(t, []int{1, 3}, e.capsOf("prof_stray_pd"))
}

// A paid change that names its invoice records the period it opened on
// that invoice's checkout rows, only forward and only for that
// subscription.
func TestApplySubscriptionChange_RecordsThePaidPeriodOfTheInvoice(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_ppe", "sub_ppe", end)
	e.exec(`INSERT INTO candidate_checkouts (prompt_id, candidate_id, plan_id, status, paid_at, kind,
	        billing_subscription_id, billing_invoice_id) VALUES
	        ('sess_ppe', $1, 'starter', 'paid', now(), 'subscription', 'sub_ppe', 'inv_ppe'),
	        ('sess_other', $1, 'starter', 'paid', now(), 'subscription', 'sub_other', 'inv_ppe')`, c.ID)
	periodOf := func(prompt string) *time.Time {
		t.Helper()
		var at *time.Time
		require.NoError(t, e.db.QueryRowContext(e.ctx,
			`SELECT paid_period_end FROM candidate_checkouts WHERE prompt_id = $1`, prompt).Scan(&at))
		return at
	}
	paid := func(periodEnd time.Time) {
		t.Helper()
		_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
			Kind: billing.ChangePaid, SubscriptionID: "sub_ppe", PeriodEnd: periodEnd, PaidInvoiceID: "inv_ppe"})
		require.NoError(t, err)
	}
	paid(end)
	require.NotNil(t, periodOf("sess_ppe"))
	require.True(t, end.Equal(*periodOf("sess_ppe")))
	paid(end.AddDate(0, 0, -3))
	require.True(t, end.Equal(*periodOf("sess_ppe")), "never moved back")
	later := end.AddDate(0, 0, 2)
	paid(later)
	require.True(t, later.Equal(*periodOf("sess_ppe")))
	require.Nil(t, periodOf("sess_other"), "another subscription's row")
}

// A paused subscription that is refunded ends on the free plan: it can
// never be renewed.
func TestPaused_RefundEndsIt(t *testing.T) {
	e := newPassEnv(t)
	c := e.pausedSubscriber("prof_pause_refund", "sub_pr")
	out, err := e.repo.ApplySubscriptionRefund(e.ctx, e.refundOf("sub_pr", "inv_pr", time.Time{}))
	require.NoError(t, err)
	require.True(t, out.EndedAccess)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionFree, got.Subscription)
	require.Empty(t, got.PlanID)
}

// Onboarding again while paused keeps the paused plan.
func TestSaveOnboarding_KeepsThePausedPlan(t *testing.T) {
	e := newPassEnv(t)
	c := e.pausedSubscriber("prof_pause_onb", "sub_po")
	c.PlanID = "managed"
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, c))
	require.Equal(t, "starter", e.get(c.ID).PlanID)
}

// MarkBillingNotFound keeps the first NotFound of the held subscription; a
// successful read (TouchBillingSynced) clears it.
func TestMarkBillingNotFound_KeepsTheFirstUntilARead(t *testing.T) {
	e := newPassEnv(t)
	c := e.pausedSubscriber("prof_nf", "sub_nf")
	first, err := e.repo.MarkBillingNotFound(e.ctx, c.ID, "sub_nf")
	require.NoError(t, err)
	again, err := e.repo.MarkBillingNotFound(e.ctx, c.ID, "sub_nf")
	require.NoError(t, err)
	require.True(t, first.Equal(again), "the first NotFound is kept")
	require.NotNil(t, e.get(c.ID).BillingSyncedAt)

	_, err = e.repo.MarkBillingNotFound(e.ctx, c.ID, "sub_other")
	require.NoError(t, err)
	require.Nil(t, e.get(c.ID).BillingNotFoundSince, "another subscription's NotFound is not this row's")

	_, err = e.repo.MarkBillingNotFound(e.ctx, c.ID, "sub_nf")
	require.NoError(t, err)
	require.NotNil(t, e.get(c.ID).BillingNotFoundSince)
	require.NoError(t, e.repo.TouchBillingSynced(e.ctx, c.ID))
	require.Nil(t, e.get(c.ID).BillingNotFoundSince)
}
