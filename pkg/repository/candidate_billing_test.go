//go:build integration

package repository_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func (e *passEnv) subscribe(profileID, billingSub string, end time.Time) *domain.CandidateProfile {
	e.t.Helper()
	c := e.seed(profileID)
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: billingSub, PlanCode: "starter", PeriodEnd: end,
	})
	require.NoError(e.t, err)
	require.True(e.t, applied)
	return e.get(c.ID)
}

func (e *passEnv) get(id string) *domain.CandidateProfile {
	e.t.Helper()
	c, err := e.repo.GetByID(e.ctx, id)
	require.NoError(e.t, err)
	return c
}

func TestApplySubscriptionChange_PaidByAnyKeyAndForwardOnly(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_paid", "sub_a", end)
	require.Equal(t, domain.SubscriptionPaid, c.Subscription)
	require.Equal(t, "sub_a", c.BillingSubscriptionID)
	require.Equal(t, "starter", c.PlanID)
	require.True(t, end.Equal(*c.CurrentPeriodEnd))
	d, w := e.caps("prof_paid")
	require.Equal(t, []int{2, 5}, []int{d, w})

	// By the billing subscription id alone (no external entity).
	later := end.AddDate(0, 1, 0)
	_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_a", PeriodEnd: later})
	require.NoError(t, err)
	require.True(t, later.Equal(*e.get(c.ID).CurrentPeriodEnd))

	// An older period never shortens it.
	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_a", PeriodEnd: end})
	require.NoError(t, err)
	require.True(t, later.Equal(*e.get(c.ID).CurrentPeriodEnd))
	require.True(t, later.Equal(*e.get(c.ID).BillingPeriodEnd), "nor moves the next charge back")

	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: "nobody", SubscriptionID: "sub_zz", PeriodEnd: end})
	require.ErrorIs(t, err, billing.ErrCandidateUnknown)
}

func TestApplySubscriptionChange_ReceiptMakesItOnce(t *testing.T) {
	e := newPassEnv(t)
	c := e.subscribe("prof_receipt", "sub_r", time.Now().AddDate(0, 1, 0))
	rc := billing.Receipt{Key: billing.ReceiptKey(billing.LifecycleCancelled, "sub_r", "inv_1"), Event: billing.LifecycleCancelled,
		SubscriptionID: "sub_r", InvoiceID: "inv_1"}
	ch := billing.SubscriptionChange{Kind: billing.ChangeCancelled, CandidateKey: c.ID, SubscriptionID: "sub_r", Receipt: rc}
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, ch)
	require.NoError(t, err)
	require.True(t, applied)
	require.True(t, e.get(c.ID).CancelAtPeriodEnd)

	e.exec(`UPDATE candidate_profiles SET cancel_at_period_end = false WHERE id = $1`, c.ID)
	applied, err = e.repo.ApplySubscriptionChange(e.ctx, ch)
	require.NoError(t, err)
	require.False(t, applied, "replay")
	require.False(t, e.get(c.ID).CancelAtPeriodEnd)

	ok, err := e.repo.ClaimReceipt(e.ctx, billing.Receipt{Key: "k1", Event: "x"})
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = e.repo.ClaimReceipt(e.ctx, billing.Receipt{Key: "k1", Event: "x"})
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, e.repo.ReleaseReceipt(e.ctx, "k1"))
	ok, err = e.repo.ClaimReceipt(e.ctx, billing.Receipt{Key: "k1", Event: "x"})
	require.NoError(t, err)
	require.True(t, ok)
}

func TestApplySubscriptionChange_OnlyTouchesTheHeldSubscription(t *testing.T) {
	e := newPassEnv(t)
	c := e.subscribe("prof_two", "sub_new", time.Now().AddDate(0, 1, 0))
	for _, kind := range []billing.ChangeKind{billing.ChangePastDue, billing.ChangeCancelled} {
		applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
			Kind: kind, CandidateKey: c.ID, SubscriptionID: "sub_old", Ended: true})
		require.NoError(t, err)
		require.False(t, applied, "%s of an older subscription", kind)
	}
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.False(t, got.CancelAtPeriodEnd)
}

func TestFullRefund_OfASupersededPassRecordsOnly(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_two_passes")
	for _, p := range []string{"chk_first", "chk_second"} {
		_, err := e.repo.ActivateSubscription(e.ctx, c.ID, p, "starter")
		require.NoError(t, err)
		e.exec(`INSERT INTO candidate_checkouts (prompt_id, candidate_id, plan_id, status, paid_at, activated_at)
		        VALUES ($1, $2, 'starter', 'paid', now(), now())`, p, c.ID)
	}
	out, err := e.repo.ApplyFullRefund(e.ctx, "chk_first")
	require.NoError(t, err)
	require.True(t, out.Applied)
	require.False(t, out.EndedAccess, "the later pass is what they hold")
	require.Equal(t, domain.SubscriptionPaid, e.get(c.ID).Subscription)

	out, err = e.repo.ApplyFullRefund(e.ctx, "chk_second")
	require.NoError(t, err)
	require.True(t, out.EndedAccess)
	require.Equal(t, domain.SubscriptionFree, e.get(c.ID).Subscription)

	out, err = e.repo.ApplyFullRefund(e.ctx, "chk_second")
	require.NoError(t, err)
	require.False(t, out.Applied, "replay")
	out, err = e.repo.ApplyFullRefund(e.ctx, "chk_unknown")
	require.NoError(t, err)
	require.False(t, out.Applied)
}

func TestBillingSubscribers_SkipPassEmailsAndPauseAtPeriodEnd(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	sub := e.subscribe("prof_sub_pause", "sub_g", now.Add(48*time.Hour))
	pass := e.seed("prof_pass_end")
	_, err := e.repo.ActivateSubscription(e.ctx, pass.ID, "chk_p", "starter")
	require.NoError(t, err)
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, pass.ID, now.Add(48*time.Hour))

	notices, err := e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, notices, 1)
	require.Equal(t, pass.ID, notices[0].CandidateID, "a subscription renews: no pass reminder")

	// Both periods ended a minute ago: the pass falls back to free, the
	// subscription is paused at once (no grace), keeping its plan.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $1 WHERE id IN ($2, $3)`, now.Add(-time.Minute), pass.ID, sub.ID)
	n, err := e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	require.Equal(t, domain.SubscriptionFree, e.get(pass.ID).Subscription)
	got := e.get(sub.ID)
	require.Equal(t, domain.SubscriptionPastDue, got.Subscription)
	require.False(t, billing.Entitled(string(got.Subscription)), "paused is the free tier")
	require.Equal(t, "starter", got.PlanID, "the paused plan is kept")
	require.Equal(t, "sub_g", got.BillingSubscriptionID)
	require.Equal(t, []int{1, 3}, e.capsOf("prof_sub_pause"), "free caps")

	expiry, err := e.repo.ClaimPassExpiryNotices(e.ctx, now, 72*time.Hour, 10)
	require.NoError(t, err)
	for _, x := range expiry {
		require.NotEqual(t, sub.ID, x.CandidateID)
	}

	// Paused long after the period: still read until billing ends it.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $1 WHERE id = $2`, now.Add(-billing.BillingSyncAfterEnd-48*time.Hour), sub.ID)
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.get(sub.ID).Subscription, "the sweep never ends a paused plan")
	subs, err := e.repo.ListBillingSubscribers(e.ctx, 10)
	require.NoError(t, err)
	require.Len(t, subs, 1)
	require.Equal(t, "sub_g", subs[0].BillingSubscriptionID)
	require.NoError(t, e.repo.TouchBillingSynced(e.ctx, sub.ID))
	require.NotNil(t, e.get(sub.ID).BillingSyncedAt)
}

// subscriptionCheckout records a paid subscription checkout for sub.
func (e *passEnv) subscriptionCheckout(prompt, candidateID, sub string) {
	e.t.Helper()
	e.exec(`INSERT INTO candidate_checkouts (prompt_id, candidate_id, plan_id, status, paid_at, activated_at,
	        activation_outcome, kind, billing_subscription_id)
	        VALUES ($1, $2, 'starter', 'paid', now(), now(), 'applied', 'subscription', $3)`, prompt, candidateID, sub)
}

func (e *passEnv) outcome(prompt string) string {
	e.t.Helper()
	var o string
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT activation_outcome FROM candidate_checkouts WHERE prompt_id = $1`, prompt).Scan(&o))
	return o
}

func TestApplySubscriptionChange_SecondPaidSubscriptionIsADuplicate(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_dup", "sub_first", end)
	e.subscriptionCheckout("sess_first", c.ID, "sub_first")
	e.subscriptionCheckout("sess_second", c.ID, "sub_second")

	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_second", PlanCode: "starter",
		PeriodEnd: end.Add(time.Hour)})
	require.ErrorIs(t, err, billing.ErrDuplicateSubscription)
	require.False(t, applied)

	got := e.get(c.ID)
	require.Equal(t, "sub_first", got.BillingSubscriptionID, "the held subscription is kept")
	require.True(t, end.Equal(*got.CurrentPeriodEnd))
	require.Equal(t, billing.OutcomeDuplicateSubscription, e.outcome("sess_second"), "flagged for a refund")
	require.Equal(t, billing.OutcomeApplied, e.outcome("sess_first"))

	// Replays keep failing the same way and never overwrite.
	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_second", CandidateKey: c.ID, PeriodEnd: end.Add(time.Hour)})
	require.ErrorIs(t, err, billing.ErrDuplicateSubscription)
	require.Equal(t, "sub_first", e.get(c.ID).BillingSubscriptionID)

	// Once the held subscription has ended, a new one takes over.
	e.exec(`UPDATE candidate_profiles SET subscription = 'cancelled' WHERE id = $1`, c.ID)
	applied, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_third", PeriodEnd: end.AddDate(0, 1, 0)})
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, "sub_third", e.get(c.ID).BillingSubscriptionID)
}

func TestApplySubscriptionChange_PassDaysCarryOntoTheSubscription(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_carry")
	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "chk_pass", "starter")
	require.NoError(t, err)
	passLeft := 5 * 24 * time.Hour
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, time.Now().UTC().Add(passLeft))

	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_carry", PlanCode: "starter", PeriodEnd: end})
	require.NoError(t, err)
	require.True(t, applied)
	got := e.get(c.ID)
	require.WithinDuration(t, end.Add(passLeft), *got.CurrentPeriodEnd, 5*time.Second, "the pass days are kept")
	require.InDelta(t, passLeft.Seconds(), float64(got.BillingCarrySeconds), 5)
	require.NotNil(t, got.BillingPeriodEnd)
	require.True(t, end.Equal(*got.BillingPeriodEnd), "billing charges at its own period end, before the carried days")

	// Every renewal keeps the carried days.
	next := end.AddDate(0, 1, 0)
	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_carry", PeriodEnd: next})
	require.NoError(t, err)
	require.True(t, next.Add(time.Duration(got.BillingCarrySeconds)*time.Second).Equal(*e.get(c.ID).CurrentPeriodEnd))
	require.True(t, next.Equal(*e.get(c.ID).BillingPeriodEnd), "the next charge moves with each renewal")

	// Billing ending the subscription at its own period end (now past)
	// leaves the carried days: the row is only flagged, the sweep ends it
	// at the end of the carry.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, time.Now().UTC().Add(48*time.Hour))
	applied, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangeCancelled, CandidateKey: c.ID, SubscriptionID: "sub_carry", Ended: true})
	require.NoError(t, err)
	require.True(t, applied)
	got = e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.True(t, got.CancelAtPeriodEnd)
}

func TestApplySubscriptionChange_NoCarryWithoutAPass(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_nocarry", "sub_nc", end)
	require.Zero(t, c.BillingCarrySeconds)
	require.True(t, end.Equal(*c.CurrentPeriodEnd))
}

func TestActivateSubscription_LetsGoOfAnEndedBillingSubscription(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	c := e.subscribe("prof_stale", "sub_stale", now.Add(time.Hour))
	// The subscription ends (billing cancelled it after its period).
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, now.Add(-time.Hour))
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangeCancelled, CandidateKey: c.ID, SubscriptionID: "sub_stale", Ended: true})
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, domain.SubscriptionCancelled, e.get(c.ID).Subscription)

	_, err = e.repo.ActivateSubscription(e.ctx, c.ID, "chk_after", "starter")
	require.NoError(t, err)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.Empty(t, got.BillingSubscriptionID, "the ended subscription no longer owns the row")
	require.Nil(t, got.BillingPeriodEnd, "nor its next charge date")
	require.False(t, got.HasBillingSubscription())

	// A late event of the ended subscription cannot end or flag the pass.
	for _, kind := range []billing.ChangeKind{billing.ChangeCancelled, billing.ChangePastDue} {
		applied, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
			Kind: kind, SubscriptionID: "sub_stale", CandidateKey: c.ID, Ended: true})
		require.NoError(t, err)
		require.False(t, applied, "%s of the ended subscription", kind)
	}
	got = e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.False(t, got.CancelAtPeriodEnd)

	// The pass gets its reminders.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, now.Add(48*time.Hour))
	notices, err := e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, notices, 1)
}

func TestActivateSubscription_KeepsAnEntitledBillingSubscription(t *testing.T) {
	e := newPassEnv(t)
	c := e.subscribe("prof_live", "sub_live", time.Now().UTC().AddDate(0, 1, 0))
	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "chk_race", "starter")
	require.NoError(t, err)
	require.Equal(t, "sub_live", e.get(c.ID).BillingSubscriptionID)
}

func TestListBillingSubscribers_SkipsEndedSubscriptions(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	live := e.subscribe("prof_l_live", "sub_l_live", now.AddDate(0, 1, 0))
	recent := e.subscribe("prof_l_recent", "sub_l_recent", now.Add(time.Hour))
	ended := e.subscribe("prof_l_ended", "sub_l_ended", now.Add(time.Hour))
	e.exec(`UPDATE candidate_profiles SET subscription = 'free', current_period_end = $2 WHERE id = $1`,
		recent.ID, now.Add(-8*24*time.Hour))
	e.exec(`UPDATE candidate_profiles SET subscription = 'cancelled', current_period_end = $2 WHERE id = $1`,
		ended.ID, now.Add(-billing.BillingSyncAfterEnd-time.Hour))

	subs, err := e.repo.ListBillingSubscribers(e.ctx, 10)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, s := range subs {
		got[s.CandidateID] = true
	}
	require.True(t, got[live.ID])
	require.True(t, got[recent.ID], "a late renewal may still bring it back")
	require.False(t, got[ended.ID], "ended long ago: no longer read")
}

func TestHasReceipt(t *testing.T) {
	e := newPassEnv(t)
	key := billing.RefundReceiptKey("sub_hr")
	ok, err := e.repo.HasReceipt(e.ctx, key)
	require.NoError(t, err)
	require.False(t, ok)
	_, err = e.repo.ClaimReceipt(e.ctx, billing.Receipt{Key: key, Event: "refund", SubscriptionID: "sub_hr"})
	require.NoError(t, err)
	ok, err = e.repo.HasReceipt(e.ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestApplySubscriptionChange_EndedWithoutCarryEndsNow(t *testing.T) {
	e := newPassEnv(t)
	// A period end ahead of billing's (no carried pass days) does not keep
	// an ended subscription alive.
	c := e.subscribe("prof_end_now", "sub_end_now", time.Now().UTC().AddDate(0, 1, 0))
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangeCancelled, CandidateKey: c.ID, SubscriptionID: "sub_end_now", Ended: true})
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, domain.SubscriptionCancelled, e.get(c.ID).Subscription)
}

func TestApplySubscriptionChange_LapsedRowDoesNotRegainCarry(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_lapse")
	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "chk_lapse", "starter")
	require.NoError(t, err)
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, c.ID, time.Now().UTC().Add(5*24*time.Hour))
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_lapse", PeriodEnd: end})
	require.NoError(t, err)
	require.Positive(t, e.get(c.ID).BillingCarrySeconds)

	// The row lapses (renewal grace over), then a late renewal is paid.
	e.exec(`UPDATE candidate_profiles SET subscription = 'free', current_period_end = $2 WHERE id = $1`,
		c.ID, time.Now().UTC().Add(-8*24*time.Hour))
	late := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_lapse", PeriodEnd: late})
	require.NoError(t, err)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.Zero(t, got.BillingCarrySeconds)
	require.True(t, late.Equal(*got.CurrentPeriodEnd), "the used pass days are not granted again")
}

func (e *passEnv) refundOf(sub, inv string, periodEnd time.Time) billing.SubscriptionRefund {
	return billing.SubscriptionRefund{SubscriptionID: sub, InvoiceID: inv, PeriodEnd: periodEnd, RefundedAmount: "10.00"}
}

// An auto-charged renewal (no checkout row) refunded in full ends the
// period it paid for, once per invoice, and the subscription is never
// granted again.
func TestApplySubscriptionRefund_EndsTheRefundedRenewalOnce(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_refund_renewal", "sub_rr", end)

	rf := e.refundOf("sub_rr", "inv_renew_1", end)
	rf.CandidateKey = c.ID
	out, err := e.repo.ApplySubscriptionRefund(e.ctx, rf)
	require.NoError(t, err)
	require.True(t, out.Applied)
	require.True(t, out.EndedAccess)
	require.Equal(t, c.ID, out.CandidateID)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionFree, got.Subscription)
	require.Empty(t, got.PlanID)
	require.Nil(t, got.BillingPeriodEnd, "no next charge")
	require.False(t, got.CurrentPeriodEnd.After(time.Now()), "access ended now")
	d, w := e.caps("prof_refund_renewal")
	require.Equal(t, []int{1, 3}, []int{d, w}, "free caps")

	// Replays (by subscription id alone too) change nothing.
	out, err = e.repo.ApplySubscriptionRefund(e.ctx, e.refundOf("sub_rr", "inv_renew_1", end))
	require.NoError(t, err)
	require.False(t, out.Applied, "replay")

	// Billing's own events and the sync never grant it again.
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_rr", PeriodEnd: end.AddDate(0, 1, 0)})
	require.NoError(t, err)
	require.False(t, applied)
	refunded, err := e.repo.HasReceipt(e.ctx, billing.RefundReceiptKey("sub_rr"))
	require.NoError(t, err)
	require.True(t, refunded, "no renewal reminder either")
}

// The period end only of the paid period the refund is about: a refund of
// a period that is over, or of one a later renewal followed, records only.
func TestApplySubscriptionRefund_RecordsOnlyWhenTheRefundedPeriodIsNotHeld(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	tests := []struct {
		name      string
		profile   string
		sub       string
		periodEnd time.Time
		refundSub string
	}{
		{name: "a later renewal is held", profile: "prof_rf_later", sub: "sub_later",
			periodEnd: end.AddDate(0, -1, 0), refundSub: "sub_later"},
		{name: "the refunded period is over", profile: "prof_rf_over", sub: "sub_over",
			periodEnd: time.Now().UTC().Add(-time.Hour), refundSub: "sub_over"},
		{name: "another subscription is held", profile: "prof_rf_other", sub: "sub_held",
			periodEnd: end, refundSub: "sub_gone"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := e.subscribe(tc.profile, tc.sub, end)
			rf := e.refundOf(tc.refundSub, "inv_"+tc.profile, tc.periodEnd)
			rf.CandidateKey = c.ID
			out, err := e.repo.ApplySubscriptionRefund(e.ctx, rf)
			require.NoError(t, err)
			require.True(t, out.Applied, "recorded")
			require.False(t, out.EndedAccess)
			got := e.get(c.ID)
			require.Equal(t, domain.SubscriptionPaid, got.Subscription)
			require.True(t, end.Equal(*got.CurrentPeriodEnd))
			refunded, err := e.repo.HasReceipt(e.ctx, billing.RefundReceiptKey(tc.refundSub))
			require.NoError(t, err)
			require.True(t, refunded)
		})
	}
}

// subscriptionPayment records a paid billing subscription checkout (signup
// or a renewal paid on its hosted page) of invoice inv.
func (e *passEnv) subscriptionPayment(prompt, cand, sub, inv string) {
	e.t.Helper()
	e.exec(`INSERT INTO candidate_checkouts (prompt_id, candidate_id, plan_id, status, paid_at, activated_at,
	        kind, billing_subscription_id, billing_invoice_id)
	        VALUES ($1, $2, 'starter', 'paid', now(), now(), 'subscription', $3, $4)`, prompt, cand, sub, inv)
}

// checkoutRefund reads a checkout's refund state and whether it is applied.
func (e *passEnv) checkoutRefund(prompt string) (state string, applied bool) {
	e.t.Helper()
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT refund_state, refund_applied_at IS NOT NULL FROM candidate_checkouts WHERE prompt_id = $1`, prompt).
		Scan(&state, &applied))
	return state, applied
}

// A subscription payment's full refund is owned by billing's
// subscription.refunded event: the hosted-checkout refund watch only
// records it, and the event claims the same refund_applied_at.
func TestApplySubscriptionRefund_EventOwnsSubscriptionCheckouts(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)

	// Watch first: recorded only, access untouched; the event applies it.
	a := e.subscribe("prof_rf_watch_first", "sub_wf", end)
	e.subscriptionPayment("sess_wf", a.ID, "sub_wf", "inv_wf")
	out, err := e.repo.ApplyFullRefund(e.ctx, "sess_wf")
	require.NoError(t, err)
	require.False(t, out.Applied)
	require.True(t, out.Deferred)
	require.Equal(t, domain.SubscriptionPaid, e.get(a.ID).Subscription, "the watch never ends a subscription period")
	state, applied := e.checkoutRefund("sess_wf")
	require.Equal(t, "full", state)
	require.False(t, applied)
	out, err = e.repo.ApplyFullRefund(e.ctx, "sess_wf")
	require.NoError(t, err)
	require.True(t, out.Deferred, "still waiting for the event")

	out, err = e.repo.ApplySubscriptionRefund(e.ctx, e.refundOf("sub_wf", "inv_wf", end))
	require.NoError(t, err)
	require.True(t, out.Applied)
	require.True(t, out.EndedAccess)
	_, applied = e.checkoutRefund("sess_wf")
	require.True(t, applied, "the refund-cancel retry covers it")
	out, err = e.repo.ApplyFullRefund(e.ctx, "sess_wf")
	require.NoError(t, err)
	require.False(t, out.Applied)
	require.False(t, out.Deferred, "applied: nothing left to record")

	// Event first: the watch then finds it applied.
	b := e.subscribe("prof_rf_event_first", "sub_ef", end)
	e.subscriptionPayment("sess_ef", b.ID, "sub_ef", "inv_ef")
	out, err = e.repo.ApplySubscriptionRefund(e.ctx, e.refundOf("sub_ef", "inv_ef", end))
	require.NoError(t, err)
	require.True(t, out.EndedAccess)
	out, err = e.repo.ApplyFullRefund(e.ctx, "sess_ef")
	require.NoError(t, err)
	require.False(t, out.Applied)
	require.False(t, out.Deferred)
}

// A late refund of the signup invoice after billing auto-renewed: the
// watch leaves it alone and the event, knowing the signup period, records
// it without ending the newer, unrefunded period.
func TestApplySubscriptionRefund_LateSignupRefundKeepsTheRenewal(t *testing.T) {
	e := newPassEnv(t)
	signupEnd := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	c := e.subscribe("prof_rf_late_signup", "sub_ls", signupEnd.Add(2*time.Hour))
	e.subscriptionPayment("sess_signup_ls", c.ID, "sub_ls", "inv_signup_ls")
	renewed := signupEnd.AddDate(0, 1, 0)
	_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_ls", PeriodEnd: renewed})
	require.NoError(t, err)

	out, err := e.repo.ApplyFullRefund(e.ctx, "sess_signup_ls")
	require.NoError(t, err)
	require.True(t, out.Deferred)
	require.Equal(t, domain.SubscriptionPaid, e.get(c.ID).Subscription)

	out, err = e.repo.ApplySubscriptionRefund(e.ctx, e.refundOf("sub_ls", "inv_signup_ls", signupEnd))
	require.NoError(t, err)
	require.True(t, out.Applied)
	require.False(t, out.EndedAccess)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.True(t, renewed.Equal(*got.CurrentPeriodEnd), "the renewed period stays")
}

// The refund watch and the refunded event racing on one invoice take
// their locks in one order: no deadlock, and the event applies it once.
func TestApplySubscriptionRefund_RacesTheRefundWatch(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	for i := range 25 {
		prof, sub, inv, prompt := fmt.Sprintf("prof_race_%d", i), fmt.Sprintf("sub_race_%d", i),
			fmt.Sprintf("inv_race_%d", i), fmt.Sprintf("sess_race_%d", i)
		c := e.subscribe(prof, sub, end)
		e.subscriptionPayment(prompt, c.ID, sub, inv)

		var wg sync.WaitGroup
		errs := make(chan error, 4)
		applied := make(chan bool, 4)
		for range 2 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, err := e.repo.ApplyFullRefund(e.ctx, prompt)
				errs <- err
			}()
			go func() {
				defer wg.Done()
				out, err := e.repo.ApplySubscriptionRefund(e.ctx, e.refundOf(sub, inv, end))
				errs <- err
				applied <- out.Applied
			}()
		}
		wg.Wait()
		close(errs)
		close(applied)
		for err := range errs {
			require.NoError(t, err, "round %d (a deadlock is 40P01)", i)
		}
		n := 0
		for a := range applied {
			if a {
				n++
			}
		}
		require.Equal(t, 1, n, "round %d: applied once", i)
		require.Equal(t, domain.SubscriptionFree, e.get(c.ID).Subscription, "round %d", i)
		_, done := e.checkoutRefund(prompt)
		require.True(t, done, "round %d", i)
	}
}

func TestApplySubscriptionRefund_UnknownSubscription(t *testing.T) {
	e := newPassEnv(t)
	_, err := e.repo.ApplySubscriptionRefund(e.ctx, e.refundOf("sub_nobody", "inv_x", time.Time{}))
	require.ErrorIs(t, err, billing.ErrCandidateUnknown)
	_, err = e.repo.ApplySubscriptionRefund(e.ctx, billing.SubscriptionRefund{SubscriptionID: "sub_x"})
	require.Error(t, err, "an invoice id is required")
}

// A row mirrored before billing_period_end was recorded still sees that a
// later renewal is held (access end less the carried days).
func TestApplySubscriptionRefund_LegacyRowWithoutBillingPeriodEnd(t *testing.T) {
	e := newPassEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_rf_legacy", "sub_legacy", end)
	e.exec(`UPDATE candidate_profiles SET billing_period_end = NULL WHERE id = $1`, c.ID)
	rf := e.refundOf("sub_legacy", "inv_legacy_old", end.AddDate(0, 0, -20))
	rf.CandidateKey = c.ID
	out, err := e.repo.ApplySubscriptionRefund(e.ctx, rf)
	require.NoError(t, err)
	require.True(t, out.Applied)
	require.False(t, out.EndedAccess, "the later renewal is held")
	require.Equal(t, domain.SubscriptionPaid, e.get(c.ID).Subscription)
}
