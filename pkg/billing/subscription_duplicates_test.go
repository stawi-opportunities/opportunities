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

// fakePending is an in-memory PendingSubscriptions.
type fakePending struct {
	row      billing.Checkout
	found    bool
	err      error
	since    time.Time
	resolved []string
	// resolveTo is the status ResolveStatus reports the row in (default:
	// the status asked for).
	resolveTo billing.Status
}

func (p *fakePending) LatestPendingSubscription(_ context.Context, _, _ string, since time.Time) (billing.Checkout, bool, error) {
	p.since = since
	return p.row, p.found, p.err
}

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
		{name: "lookup failure starts a subscription", pending: &fakePending{err: errors.New("db down")},
			wantPrompt: "sess_new", wantStarts: 1},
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
			require.WithinDuration(t, before.Add(-billing.PendingReuseWindow), tc.pending.since, 5*time.Second)
			if tc.wantStarts == 0 {
				require.Equal(t, "https://pay.test/c/open", res.RedirectURL)
				require.Equal(t, "sub_open", res.SubscriptionID)
				require.Equal(t, "inv_open", res.BillingInvoiceID)
			}
		})
	}
}
