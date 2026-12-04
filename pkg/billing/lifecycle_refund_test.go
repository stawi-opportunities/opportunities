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

// refundEvent is subscription.refunded of invoice inv as service-billing
// publishes it.
func refundEvent(t *testing.T, inv string, data map[string]any) []byte {
	t.Helper()
	if data == nil {
		data = map[string]any{
			"period_start":    "2026-12-03T12:00:00Z",
			"period_end":      "2027-01-03T12:00:00Z",
			"refund_state":    "full",
			"refunded_amount": "10.00",
			"currency":        "USD",
		}
	}
	return event(t, billing.LifecycleEvent{Event: billing.LifecycleRefunded, InvoiceID: inv, Data: data})
}

func TestLifecycleHandler_RefundedRenewal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name    string
		arrange func(f *lifecycleFixture)
		payload func(t *testing.T) []byte
		wantErr bool
		check   func(t *testing.T, f *lifecycleFixture)
	}{
		{
			name:    "a full refund ends the paid period and cancels the subscription",
			payload: func(t *testing.T) []byte { return refundEvent(t, "inv_r1", nil) },
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.refunds, 1)
				rf := f.mirror.refunds[0]
				require.Equal(t, billing.SubscriptionRefund{
					CandidateKey: "cand_1", ProfileID: "prof_1", SubscriptionID: "sub_1", InvoiceID: "inv_r1",
					PeriodEnd: time.Date(2027, 1, 3, 12, 0, 0, 0, time.UTC), RefundedAmount: "10.00",
				}, rf)
				require.Equal(t, []string{"sub_1"}, f.coll.cancels)
			},
		},
		{
			name: "a subscription billing already ended is not active: nothing left to cancel",
			arrange: func(f *lifecycleFixture) {
				f.coll.cancelErr = connect.NewError(connect.CodeFailedPrecondition, "not active")
			},
			payload: func(t *testing.T) []byte { return refundEvent(t, "inv_r2", nil) },
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.refunds, 1)
			},
		},
		{
			name:    "a subscription with no candidate is still cancelled so it never renews",
			arrange: func(f *lifecycleFixture) { f.mirror.unknownSubs["sub_1"] = true },
			payload: func(t *testing.T) []byte { return refundEvent(t, "inv_r3", nil) },
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.refunds, 1)
				require.Empty(t, f.mirror.refundedInvoices, "nothing applied")
				require.Equal(t, []string{"sub_1"}, f.coll.cancels)
			},
		},
		{
			name: "no candidate and billing down: redelivered",
			arrange: func(f *lifecycleFixture) {
				f.mirror.unknownSubs["sub_1"] = true
				f.coll.cancelErr = connect.NewError(connect.CodeUnavailable, "down")
			},
			payload: func(t *testing.T) []byte { return refundEvent(t, "inv_r8", nil) },
			wantErr: true,
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Equal(t, []string{"sub_1"}, f.coll.cancels)
			},
		},
		{
			name: "not a full refund is ignored",
			payload: func(t *testing.T) []byte {
				return refundEvent(t, "inv_r4", map[string]any{"refund_state": "partial", "refunded_amount": "3.00"})
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Empty(t, f.mirror.refunds)
				require.Empty(t, f.coll.cancels)
			},
		},
		{
			name:    "without an invoice it is dropped",
			payload: func(t *testing.T) []byte { return refundEvent(t, "", nil) },
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Empty(t, f.mirror.refunds)
				require.Empty(t, f.coll.cancels)
			},
		},
		{
			name:    "a store failure is redelivered before anything is cancelled",
			arrange: func(f *lifecycleFixture) { f.mirror.refundErr = errors.New("db down") },
			payload: func(t *testing.T) []byte { return refundEvent(t, "inv_r5", nil) },
			wantErr: true,
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Empty(t, f.coll.cancels)
			},
		},
		{
			name:    "a billing cancel failure is redelivered",
			arrange: func(f *lifecycleFixture) { f.coll.cancelErr = connect.NewError(connect.CodeUnavailable, "down") },
			payload: func(t *testing.T) []byte { return refundEvent(t, "inv_r6", nil) },
			wantErr: true,
			check: func(t *testing.T, f *lifecycleFixture) {
				require.True(t, f.mirror.refundedInvoices["inv_r6"], "the period ended before the cancel")
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLifecycleFixture()
			if tc.arrange != nil {
				tc.arrange(f)
			}
			err := f.h.Handle(ctx, nil, tc.payload(t))
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			tc.check(t, f)
		})
	}
}

// A redelivery after a failed cancel applies nothing twice and cancels
// again; a refunded subscription gets no renewal reminder afterwards.
func TestLifecycleHandler_RefundedRedeliveryRetriesTheCancelOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newLifecycleFixture()
	f.coll.cancelErr = connect.NewError(connect.CodeUnavailable, "down")
	e := refundEvent(t, "inv_r7", nil)
	require.Error(t, f.h.Handle(ctx, nil, e))

	f.coll.cancelErr = nil
	require.NoError(t, f.h.Handle(ctx, nil, e))
	require.NoError(t, f.h.Handle(ctx, nil, e))
	require.Len(t, f.mirror.refunds, 3, "every delivery reaches the idempotent mirror")
	require.Len(t, f.mirror.refundedInvoices, 1, "applied once")
	require.Equal(t, []string{"sub_1", "sub_1", "sub_1"}, f.coll.cancels)

	require.NoError(t, f.h.Handle(ctx, nil, event(t, billing.LifecycleEvent{
		Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_next",
		Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})))
	require.Empty(t, f.notices, "no renewal reminder for a refunded subscription")
}

func TestRefundedPeriodEnd(t *testing.T) {
	t.Parallel()
	// Anchored at a signup activated 2027-01-10 12:00, paid a minute before.
	current := time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)
	at := func(m time.Month, d, h, min int) *time.Time {
		v := time.Date(2027, m, d, h, min, 0, 0, time.UTC)
		return &v
	}
	tests := []struct {
		name          string
		paidAt        *time.Time
		paidPeriodEnd *time.Time
		current       time.Time
		want          time.Time
	}{
		{"signup two periods ago: its first month", at(1, 10, 11, 59), nil, current,
			time.Date(2027, 2, 10, 12, 0, 0, 0, time.UTC)},
		{"renewal paid at the boundary: the month it opened", at(2, 10, 12, 1), nil, current, current},
		{"renewal paid days late on its hosted page", at(2, 14, 8, 0), nil, current, current},
		// Billing reactivates a late renewal for a full month from payment:
		// paid 25 days after the period ended on 02-10, it runs to 04-07,
		// and the next month (to 05-07) was paid too.
		{"renewal paid 25 days late, the next month paid too", at(3, 7, 12, 0), nil,
			time.Date(2027, 5, 7, 12, 0, 0, 0, time.UTC), time.Date(2027, 4, 7, 12, 0, 0, 0, time.UTC)},
		// Older billing back-dated a late renewal to the ended period
		// (02-10 to 03-10): no rule on the payment time tells it from the
		// next month, the period recorded from billing's billed event does.
		{"back-dated late renewal: the recorded period", at(3, 7, 12, 0), at(3, 10, 12, 0),
			time.Date(2027, 4, 10, 12, 0, 0, 0, time.UTC), time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)},
		{"recorded period without a current one", at(3, 7, 12, 0), at(3, 10, 12, 0), time.Time{},
			time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)},
		{"unknown payment time", nil, nil, current, time.Time{}},
		{"no current period", at(2, 10, 12, 1), nil, time.Time{}, time.Time{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := billing.RefundedPeriodEnd(tc.paidAt, tc.paidPeriodEnd, tc.current)
			require.True(t, tc.want.Equal(got), "got %s, want %s", got, tc.want)
		})
	}
}

func TestCancelDone(t *testing.T) {
	t.Parallel()
	require.True(t, billing.CancelDone(nil))
	require.True(t, billing.CancelDone(connect.NewError(connect.CodeFailedPrecondition, "not active")))
	require.True(t, billing.CancelDone(connect.NewError(connect.CodeNotFound, "gone")))
	require.True(t, billing.CancelDone(fmt.Errorf("billing: cancel subscription s: %w", billing.ErrSubscriptionNotFound)))
	require.False(t, billing.CancelDone(billing.ErrNotFound), "a missing checkout row is not a missing subscription")
	require.False(t, billing.CancelDone(connect.NewError(connect.CodeUnavailable, "down")))
	require.False(t, billing.CancelDone(errors.New("boom")))
}

func TestLifecycleHandler_RefundedCancelNotFoundIsDone(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	f.coll.cancelErr = connect.NewError(connect.CodeNotFound, "no such subscription")
	require.NoError(t, f.h.Handle(context.Background(), nil, refundEvent(t, "inv_nf", nil)))
	require.Equal(t, []string{"sub_1"}, f.coll.cancels)
}
