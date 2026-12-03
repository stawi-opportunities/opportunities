//go:build integration

package repository_test

import (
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

	_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: "nobody", SubscriptionID: "sub_zz", PeriodEnd: end})
	require.ErrorIs(t, err, billing.ErrCandidateUnknown)
}

func TestApplySubscriptionChange_ReceiptMakesItOnce(t *testing.T) {
	e := newPassEnv(t)
	c := e.subscribe("prof_receipt", "sub_r", time.Now().AddDate(0, 1, 0))
	rc := billing.Receipt{Key: billing.ReceiptKey(billing.LifecyclePastDue, "sub_r", "inv_1"), Event: billing.LifecyclePastDue,
		SubscriptionID: "sub_r", InvoiceID: "inv_1"}
	ch := billing.SubscriptionChange{Kind: billing.ChangePastDue, CandidateKey: c.ID, SubscriptionID: "sub_r", Receipt: rc}
	applied, err := e.repo.ApplySubscriptionChange(e.ctx, ch)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, domain.SubscriptionPastDue, e.get(c.ID).Subscription)

	e.exec(`UPDATE candidate_profiles SET subscription = 'paid' WHERE id = $1`, c.ID)
	applied, err = e.repo.ApplySubscriptionChange(e.ctx, ch)
	require.NoError(t, err)
	require.False(t, applied, "replay")
	require.Equal(t, domain.SubscriptionPaid, e.get(c.ID).Subscription)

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

func TestBillingSubscribers_SkipPassEmailsAndGetRenewalGrace(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	sub := e.subscribe("prof_sub_grace", "sub_g", now.Add(48*time.Hour))
	pass := e.seed("prof_pass_grace")
	_, err := e.repo.ActivateSubscription(e.ctx, pass.ID, "chk_p", "starter")
	require.NoError(t, err)
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2 WHERE id = $1`, pass.ID, now.Add(48*time.Hour))

	notices, err := e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, notices, 1)
	require.Equal(t, pass.ID, notices[0].CandidateID, "a subscription renews: no pass reminder")

	// Both periods ended 2 days ago: the pass ends, the subscription is
	// within its renewal grace.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $1 WHERE id IN ($2, $3)`, now.Add(-48*time.Hour), pass.ID, sub.ID)
	n, err := e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, domain.SubscriptionFree, e.get(pass.ID).Subscription)
	require.Equal(t, domain.SubscriptionPaid, e.get(sub.ID).Subscription)

	expiry, err := e.repo.ClaimPassExpiryNotices(e.ctx, now, 72*time.Hour, 10)
	require.NoError(t, err)
	for _, x := range expiry {
		require.NotEqual(t, sub.ID, x.CandidateID)
	}

	// Past the grace without a renewal: free.
	e.exec(`UPDATE candidate_profiles SET current_period_end = $1 WHERE id = $2`, now.Add(-8*24*time.Hour), sub.ID)
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionFree, e.get(sub.ID).Subscription)

	subs, err := e.repo.ListBillingSubscribers(e.ctx, 10)
	require.NoError(t, err)
	require.Len(t, subs, 1)
	require.Equal(t, "sub_g", subs[0].BillingSubscriptionID)
	require.NoError(t, e.repo.TouchBillingSynced(e.ctx, sub.ID))
	require.NotNil(t, e.get(sub.ID).BillingSyncedAt)
}
