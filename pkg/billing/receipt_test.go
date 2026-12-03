package billing_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

type recordingReceipts struct {
	mu   sync.Mutex
	sent []billing.PaymentReceipt
	err  error
}

func (r *recordingReceipts) SendReceipt(_ context.Context, rc billing.PaymentReceipt) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, rc)
	return r.err
}

// One receipt per paid checkout, with what was charged, across the
// webhook, status poll and reconciler calling Activate.
func TestActivator_SendsOneReceiptPerPaidCheckout(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["rep"] = billing.Checkout{PromptID: "rep", CandidateID: "c1", PlanID: string(billing.ProductATSReport),
		Status: billing.StatusPending, AmountCents: 26000, Currency: "KES"}
	rec := &recordingReceipts{}
	act := billing.NewActivator(store, &fakeActivator{}).WithOneTimeFulfiller(&countingFulfiller{}).WithReceiptSender(rec)

	for range 3 {
		require.NoError(t, act.Activate(context.Background(), "rep", billing.StatusPaid, "", ""))
	}
	require.Len(t, rec.sent, 1)
	got := rec.sent[0]
	require.Equal(t, "rep", got.PromptID)
	require.Equal(t, "c1", got.CandidateID)
	require.Equal(t, string(billing.ProductATSReport), got.PlanID)
	require.Equal(t, int64(26000), got.AmountMinor)
	require.Equal(t, "KES", got.Currency)
	require.False(t, got.Subscription)
	require.False(t, got.PaidAt.IsZero())
}

func TestActivator_NoReceiptForAFailedCheckout(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["f"] = billing.Checkout{PromptID: "f", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending}
	rec := &recordingReceipts{}
	act := billing.NewActivator(store, &fakeActivator{}).WithReceiptSender(rec)
	require.NoError(t, act.Activate(context.Background(), "f", billing.StatusFailed, "", "declined"))
	require.Empty(t, rec.sent)
}

// A failed send is logged; the grant stands and is recorded.
func TestActivator_ReceiptFailureKeepsTheGrant(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["p"] = billing.Checkout{PromptID: "p", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true}
	rec := &recordingReceipts{err: errors.New("notification down")}
	act := billing.NewActivator(store, subs).WithReceiptSender(rec)
	require.NoError(t, act.Activate(context.Background(), "p", billing.StatusPaid, "", ""))
	require.Equal(t, 1, subs.calls)
	require.NotNil(t, store.rows["p"].ActivatedAt)
	require.Len(t, rec.sent, 1)
}

// A retried activation (paid, never recorded) sends again: the sender
// deduplicates by prompt id. A failed grant sends nothing.
func TestActivator_ReceiptOnlyAfterTheGrant(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["r"] = billing.Checkout{PromptID: "r", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true, err: errors.New("db blip")}
	rec := &recordingReceipts{}
	act := billing.NewActivator(store, subs).WithReceiptSender(rec)
	require.Error(t, act.Activate(context.Background(), "r", billing.StatusPaid, "", ""))
	require.Empty(t, rec.sent, "no receipt before the purchase is granted")
	subs.err = nil
	require.NoError(t, act.Activate(context.Background(), "r", billing.StatusPaid, "", ""))
	require.Len(t, rec.sent, 1)
}

// A subscription checkout's receipt says it renews; a duplicate
// subscription (cancelled, flagged for a refund) gets none.
func TestActivator_SubscriptionReceipts(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["s"] = billing.Checkout{PromptID: "s", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending,
		Kind: billing.KindSubscription, BillingSubscriptionID: "sub_1", AmountCents: 130000, Currency: "KES"}
	store.rows["dup"] = billing.Checkout{PromptID: "dup", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending,
		Kind: billing.KindSubscription, BillingSubscriptionID: "sub_2", AmountCents: 130000, Currency: "KES"}
	coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{Paid: true, SubscriptionID: "sub_1"}}
	mirror := newFakeMirror()
	rec := &recordingReceipts{}
	act := billing.NewActivator(store, &fakeActivator{}).WithSubscriptions(coll, nil, mirror).WithReceiptSender(rec)

	require.NoError(t, act.Activate(context.Background(), "s", billing.StatusPaid, "", ""))
	require.Len(t, rec.sent, 1)
	require.True(t, rec.sent[0].Subscription)
	require.Equal(t, "KES", rec.sent[0].Currency)

	mirror.applyErr = billing.ErrDuplicateSubscription
	coll.confirm = billing.ConfirmPaymentResult{Paid: true, SubscriptionID: "sub_2"}
	require.NoError(t, act.Activate(context.Background(), "dup", billing.StatusPaid, "", ""))
	require.Len(t, rec.sent, 1, "no receipt for a duplicate subscription")
}
