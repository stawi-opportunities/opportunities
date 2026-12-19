package billing_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// errDuplicate is what the mirror returns for a second paid subscription.
var errDuplicate = fmt.Errorf("%w: candidate cand_1 holds sub_1, not sub_2", billing.ErrDuplicateSubscription)

func TestLifecycleHandler_DuplicateSubscriptionIsCancelled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		cancelErr error
		wantErr   bool
	}{
		{name: "cancelled in billing", cancelErr: nil},
		{name: "already not active in billing", cancelErr: connect.NewError(connect.CodeFailedPrecondition, "not active")},
		{name: "billing unavailable is redelivered", cancelErr: connect.NewError(connect.CodeUnavailable, "down"), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLifecycleFixture()
			f.mirror.applyErr = errDuplicate
			f.coll.cancelErr = tc.cancelErr
			err := f.h.Handle(context.Background(), nil, event(t, billing.LifecycleEvent{
				Event: billing.LifecycleActivated, SubscriptionID: "sub_2", OccurredAt: lifecycleNow}))
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, []string{"sub_2"}, f.coll.cancels, "the duplicate, not the held subscription, is cancelled")
		})
	}
}

func TestActivator_DuplicateSubscriptionCheckoutIsCancelledAndFlagged(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["sess_2"] = billing.Checkout{PromptID: "sess_2", CandidateID: "cand_1", PlanID: "starter",
		Status: billing.StatusPending, Kind: billing.KindSubscription, BillingSubscriptionID: "sub_2"}
	coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{Paid: true, SubscriptionID: "sub_2"}}
	mirror := newFakeMirror()
	mirror.applyErr = errDuplicate
	act := billing.NewActivator(store, &fakeActivator{}).WithSubscriptions(coll, nil, mirror)

	require.NoError(t, act.Activate(context.Background(), "sess_2", billing.StatusPaid, "", ""))
	require.Equal(t, []string{"sub_2"}, coll.cancels)
	require.Equal(t, billing.OutcomeDuplicateSubscription, store.outcomes["sess_2"])
	require.NotNil(t, store.rows["sess_2"].ActivatedAt, "handled: not retried")
}

// The payer switched plan, then approved the old phone request: billing has
// voided that invoice and holds the money for a refund. Nothing is granted
// and nothing is retried.
func TestActivator_PaymentOfClosedCheckoutIsRefundDue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		invoiceState, outcome string
		err                   error
	}{
		{"VOIDED", billing.OutcomeRefundDue, nil},
		{"INVOICE_STATE_VOIDED", billing.OutcomeRefundDue, nil},
		{"ISSUED", "", billing.ErrPaymentNotSettled},
		{"", "", billing.ErrPaymentNotSettled},
	} {
		store := newFakeStore()
		store.rows["sess_1"] = billing.Checkout{PromptID: "sess_1", CandidateID: "cand_1", PlanID: "starter",
			Status: billing.StatusFailed, Error: "replaced by a newer checkout", Kind: billing.KindSubscription, BillingSubscriptionID: "sub_1"}
		coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{SubscriptionID: "sub_1", InvoiceState: tc.invoiceState}}
		act := billing.NewActivator(store, &fakeActivator{}).WithSubscriptions(coll, nil, newFakeMirror())

		require.ErrorIs(t, act.Activate(context.Background(), "sess_1", billing.StatusPaid, "", ""), tc.err, tc.invoiceState)
		require.Equal(t, tc.outcome, store.outcomes["sess_1"], tc.invoiceState)
		require.Equal(t, tc.err == nil, store.rows["sess_1"].ActivatedAt != nil, tc.invoiceState)
		require.Empty(t, coll.cancels)
	}
}

func TestActivator_DuplicateCancelFailureIsRetried(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["sess_2"] = billing.Checkout{PromptID: "sess_2", CandidateID: "cand_1", PlanID: "starter",
		Status: billing.StatusPending, Kind: billing.KindSubscription, BillingSubscriptionID: "sub_2"}
	coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{Paid: true, SubscriptionID: "sub_2"},
		cancelErr: errors.New("billing down")}
	mirror := newFakeMirror()
	mirror.applyErr = errDuplicate
	act := billing.NewActivator(store, &fakeActivator{}).WithSubscriptions(coll, nil, mirror)

	require.Error(t, act.Activate(context.Background(), "sess_2", billing.StatusPaid, "", ""))
	require.Nil(t, store.rows["sess_2"].ActivatedAt, "released for a retry")
}

// fakePending is an in-memory PendingSubscriptions. row stands for one
// pending Starter checkout opened a moment ago, unless it says otherwise.
type fakePending struct {
	row      billing.Checkout
	found    bool
	rows     []billing.Checkout
	err      error
	since    time.Time
	resolved []string
	// resolveTo is the status ResolveStatus reports the row in (default:
	// the status asked for).
	resolveTo billing.Status
	// last is the candidate's newest checkout.
	last string
}

func (p *fakePending) OpenPlanCheckouts(_ context.Context, _ string, since time.Time) ([]billing.Checkout, error) {
	p.since = since
	rows := p.rows
	if p.found {
		rows = append([]billing.Checkout{p.row}, rows...)
	}
	for i := range rows {
		if rows[i].Status == "" {
			rows[i].Status = billing.StatusPending
		}
		if rows[i].PlanID == "" {
			rows[i].PlanID = string(billing.PlanStarter)
		}
		if rows[i].CreatedAt.IsZero() {
			rows[i].CreatedAt = time.Now()
		}
	}
	return rows, p.err
}

func (p *fakePending) LastCheckoutID(context.Context, string) (string, error) { return p.last, p.err }

func (p *fakePending) ResolveStatus(_ context.Context, id string, st billing.Status, _, msg string) (billing.Checkout, bool, error) {
	p.resolved = append(p.resolved, id+":"+string(st))
	if p.resolveTo != "" {
		return billing.Checkout{PromptID: id, Status: p.resolveTo}, false, nil
	}
	return billing.Checkout{PromptID: id, Status: st, Error: msg}, true, nil
}

func TestSubscriptionCheckout_ReusesOpenCheckout(t *testing.T) {
	t.Parallel()
	starter, _ := billing.PlanByID(billing.PlanStarter)
	newStarted := billing.StartSubscriptionResult{PageURL: "https://pay.test/c/new", SessionRef: "sess_new", SubscriptionID: "sub_new"}
	open := billing.Checkout{PromptID: "sess_open", RedirectURL: "https://pay.test/c/open",
		BillingSubscriptionID: "sub_open", BillingInvoiceID: "inv_open", Kind: billing.KindSubscription}
	tests := []struct {
		name       string
		pending    *fakePending
		wantPrompt string
		wantStarts int
	}{
		{name: "open checkout of the plan is offered again", pending: &fakePending{row: open, found: true},
			wantPrompt: "sess_open", wantStarts: 0},
		{name: "none open starts a subscription", pending: &fakePending{}, wantPrompt: "sess_new", wantStarts: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			coll := &fakeCollection{startRes: newStarted}
			binds := &memBindings{rows: []billing.PlanBinding{{BillingPlanID: "bp", PlanCode: "starter",
				CatalogVersionID: "cv", Currency: "USD", Current: true}}}
			sc := billing.NewSubscriptionCheckout(coll, binds, "https://x").WithPending(tc.pending)
			before := time.Now()
			res, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starter})
			require.NoError(t, err)
			require.Equal(t, billing.StatusRedirect, res.Status)
			require.Equal(t, billing.KindSubscription, res.Kind)
			require.Equal(t, tc.wantPrompt, res.PromptID)
			require.Len(t, coll.starts, tc.wantStarts)
			require.WithinDuration(t, before.Add(-billing.SubscriptionPayableWindow), tc.pending.since, 5*time.Second)
			if tc.wantStarts == 0 {
				require.Equal(t, "https://pay.test/c/open", res.RedirectURL)
				require.Equal(t, "sub_open", res.SubscriptionID)
				require.Equal(t, "inv_open", res.BillingInvoiceID)
			}
		})
	}
}

// A buyer never holds two payable subscription checkouts: the open one of
// another plan, or one past the reuse window, is closed before a new one
// opens; a paid one refuses the new one.
func TestSubscriptionCheckout_OneOpenCheckoutAcrossPlans(t *testing.T) {
	t.Parallel()
	row := func(prompt string, plan billing.PlanID, status billing.Status, age time.Duration) billing.Checkout {
		return billing.Checkout{PromptID: prompt, PlanID: string(plan), Status: status, CreatedAt: time.Now().Add(-age),
			RedirectURL: "https://pay.test/c/" + prompt, BillingSubscriptionID: "sub_" + prompt, Kind: billing.KindSubscription}
	}
	notPaid := connect.NewError(connect.CodeFailedPrecondition, "checkout session is not completed")
	tests := []struct {
		name       string
		rows       []billing.Checkout
		lookupErr  error
		confirm    billing.ConfirmPaymentResult
		confirmErr error
		buy        billing.PlanID
		wantPrompt string
		wantErr    error
		wantCancel []string
	}{
		{name: "Starter unpaid, then Managed", buy: billing.PlanManaged, confirmErr: notPaid,
			rows: []billing.Checkout{row("s", billing.PlanStarter, billing.StatusPending, time.Minute)}, wantPrompt: "sess_new", wantCancel: []string{"sub_s"}},
		{name: "Managed unpaid, then Starter", buy: billing.PlanStarter, confirmErr: notPaid,
			rows: []billing.Checkout{row("m", billing.PlanManaged, billing.StatusPending, time.Minute)}, wantPrompt: "sess_new", wantCancel: []string{"sub_m"}},
		{name: "Starter paid, not confirmed here yet", buy: billing.PlanManaged, confirm: billing.ConfirmPaymentResult{Paid: true},
			rows: []billing.Checkout{row("s", billing.PlanStarter, billing.StatusPending, time.Minute)}, wantErr: billing.ErrPaymentInProgress},
		{name: "Starter paid, plan not started yet", buy: billing.PlanManaged,
			rows: []billing.Checkout{row("s", billing.PlanStarter, billing.StatusPaid, time.Minute)}, wantErr: billing.ErrPaymentInProgress},
		{name: "same plan past the reuse window", buy: billing.PlanStarter, confirmErr: notPaid,
			rows: []billing.Checkout{row("s", billing.PlanStarter, billing.StatusPending, 21*time.Minute)}, wantPrompt: "sess_new", wantCancel: []string{"sub_s"}},
		{name: "session expired, the card page still takes payment", buy: billing.PlanManaged, confirmErr: notPaid,
			rows: []billing.Checkout{row("s", billing.PlanStarter, billing.StatusFailed, 5*time.Hour)}, wantPrompt: "sess_new", wantCancel: []string{"sub_s"}},
		{name: "checkout no longer has the session", buy: billing.PlanManaged, confirmErr: connect.NewError(connect.CodeNotFound, "no session"),
			rows: []billing.Checkout{row("s", billing.PlanStarter, billing.StatusPending, 5*time.Hour)}, wantPrompt: "sess_new", wantCancel: []string{"sub_s"}},
		{name: "fresh one offered again, the others closed", buy: billing.PlanStarter, confirmErr: notPaid,
			rows:       []billing.Checkout{row("s", billing.PlanStarter, billing.StatusPending, time.Minute), row("m", billing.PlanManaged, billing.StatusPending, 3*time.Hour)},
			wantPrompt: "s", wantCancel: []string{"sub_m"}},
		{name: "open checkouts unknown", buy: billing.PlanManaged, lookupErr: errors.New("db down"), wantErr: errors.New("db down")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			coll := &fakeCollection{confirm: tc.confirm, confirmErr: tc.confirmErr, cancelState: "CANCELLED",
				startRes: billing.StartSubscriptionResult{PageURL: "https://pay.test/c/new", SessionRef: "sess_new", SubscriptionID: "sub_new"}}
			binds := &memBindings{rows: []billing.PlanBinding{
				{BillingPlanID: "bp", PlanCode: "starter", CatalogVersionID: "cv", Currency: "USD", Current: true},
				{BillingPlanID: "bm", PlanCode: "managed", CatalogVersionID: "cv", Currency: "USD", Current: true}}}
			for i := range tc.rows {
				tc.rows[i].Currency = "USD"
			}
			pending := &fakePending{rows: tc.rows, err: tc.lookupErr}
			plan, ok := billing.PlanByID(tc.buy)
			require.True(t, ok)
			res, err := billing.NewSubscriptionCheckout(coll, binds, "https://x").WithPending(pending).
				Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: plan})
			require.Equal(t, tc.wantCancel, coll.cancels)
			if tc.wantErr != nil {
				require.ErrorContains(t, err, tc.wantErr.Error())
				require.Empty(t, coll.starts, "nothing new to pay")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantPrompt, res.PromptID)
			require.Len(t, pending.resolved, len(tc.wantCancel))
		})
	}
}
