package billing_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

type recordedReceipts struct {
	sent []billing.Receipt
	err  error
}

func (r *recordedReceipts) SendReceipt(_ context.Context, rc billing.Receipt) error {
	r.sent = append(r.sent, rc)
	return r.err
}

func TestActivator_SendsOneReceiptPerPaidCheckout(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_r1"] = billing.Checkout{PromptID: "chk_r1", CandidateID: "cand_r", PlanID: "starter",
		Status: billing.StatusPending, AmountCents: 130000, Currency: "KES"}
	receipts := &recordedReceipts{}
	act := billing.NewActivator(store, &fakeActivator{changed: true}).WithReceiptSender(receipts)

	require.NoError(t, act.Activate(context.Background(), "chk_r1", billing.StatusPaid, "", ""))
	require.Len(t, receipts.sent, 1)
	got := receipts.sent[0]
	require.Equal(t, "chk_r1", got.PromptID)
	require.Equal(t, "cand_r", got.CandidateID)
	require.Equal(t, int64(130000), got.AmountCents, "what was charged, from the ledger row")
	require.Equal(t, "KES", got.Currency)
	require.False(t, got.PaidAt.IsZero())

	// Duplicate webhook, status poll and reconciler pass: no second receipt.
	for range 3 {
		require.NoError(t, act.Activate(context.Background(), "chk_r1", billing.StatusPaid, "", ""))
	}
	require.Len(t, receipts.sent, 1)
}

func TestActivator_NoReceiptForAFailedCheckout(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_r2"] = billing.Checkout{PromptID: "chk_r2", CandidateID: "cand_r", PlanID: "starter", Status: billing.StatusPending}
	receipts := &recordedReceipts{}
	act := billing.NewActivator(store, &fakeActivator{changed: true}).WithReceiptSender(receipts)

	require.NoError(t, act.Activate(context.Background(), "chk_r2", billing.StatusFailed, "", "declined"))
	require.Empty(t, receipts.sent)
}

func TestActivator_ReceiptFailureDoesNotUndoTheGrant(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_r3"] = billing.Checkout{PromptID: "chk_r3", CandidateID: "cand_r", PlanID: "managed", Status: billing.StatusPending}
	receipts := &recordedReceipts{err: errors.New("notification down")}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs).WithReceiptSender(receipts)

	require.NoError(t, act.Activate(context.Background(), "chk_r3", billing.StatusPaid, "", ""))
	require.Equal(t, 1, subs.calls)
	require.NotNil(t, store.rows["chk_r3"].ActivatedAt, "the pass is granted and recorded")
	require.Len(t, receipts.sent, 1)
}

func TestLedgerAmount(t *testing.T) {
	t.Parallel()
	starter, _ := billing.PlanByID(billing.PlanStarter)
	cases := []struct {
		res      billing.CheckoutResult
		minor    int64
		currency string
	}{
		{billing.CheckoutResult{Amount: "1300.00", Currency: "kes"}, 130000, "KES"},
		{billing.CheckoutResult{Amount: "37000", Currency: "UGX"}, 3700000, "UGX"},
		{billing.CheckoutResult{Amount: "2.5", Currency: "USD"}, 250, "USD"},
		{billing.CheckoutResult{}, 1000, "USD"},
		{billing.CheckoutResult{Amount: "1.234", Currency: "USD"}, 1000, "USD"},
		{billing.CheckoutResult{Amount: "abc", Currency: "USD"}, 1000, "USD"},
	}
	for _, c := range cases {
		minor, cur := billing.LedgerAmount(c.res, starter)
		require.Equal(t, c.minor, minor, "%+v", c.res)
		require.Equal(t, c.currency, cur, "%+v", c.res)
	}
}

func TestNormalizeRoute(t *testing.T) {
	t.Parallel()
	require.Equal(t, billing.RouteCheckout, billing.NormalizeRoute(billing.RouteFlutterwave), "the old label is accepted")
	require.Equal(t, billing.RouteCheckout, billing.NormalizeRoute(""))
	require.Equal(t, billing.RouteCheckout, billing.NormalizeRoute(billing.RouteCheckout))
}
