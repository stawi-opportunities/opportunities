package billing_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

type lifecycleFixture struct {
	h         *billing.LifecycleHandler
	mirror    *fakeMirror
	coll      *fakeCollection
	notices   []billing.RenewalNotice
	remindErr error
}

var lifecycleNow = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func newLifecycleFixture() *lifecycleFixture {
	f := &lifecycleFixture{mirror: newFakeMirror(), coll: &fakeCollection{
		collect: billing.StartSubscriptionResult{PageURL: "https://pay.test/c/renew1", SessionRef: "sess_renew1"},
	}}
	plans := &memBindings{rows: []billing.PlanBinding{{BillingPlanID: "bp_starter", PlanCode: "starter", Current: true}}}
	f.h = &billing.LifecycleHandler{
		Mirror:     f.mirror,
		Plans:      plans,
		Collection: f.coll,
		Remind: func(_ context.Context, n billing.RenewalNotice) error {
			if f.remindErr != nil {
				return f.remindErr
			}
			f.notices = append(f.notices, n)
			return nil
		},
		ReturnURL:     "https://stawicv.test/dashboard/?billing=success",
		PublicBaseURL: "https://stawicv.com/pay",
		Now:           func() time.Time { return lifecycleNow },
	}
	return f
}

func event(t *testing.T, evt billing.LifecycleEvent) []byte {
	t.Helper()
	if evt.SubscriptionID == "" {
		evt.SubscriptionID = "sub_1"
	}
	if evt.ExternalEntityID == "" {
		evt.ExternalEntityID = "cand_1"
		evt.ExternalEntityType = billing.ExternalEntityTypeSeeker
	}
	if evt.PlanID == "" {
		evt.PlanID = "bp_starter"
	}
	evt.ProfileID = "prof_1"
	raw, err := json.Marshal(evt)
	require.NoError(t, err)
	return raw
}

func TestLifecycleHandler_Events(t *testing.T) {
	t.Parallel()
	periodEnd := "2027-01-03T12:00:00Z"
	tests := []struct {
		name    string
		payload func(t *testing.T) [][]byte
		check   func(t *testing.T, f *lifecycleFixture)
	}{
		{
			name: "activated without period end gets one month from the event",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{event(t, billing.LifecycleEvent{Event: billing.LifecycleActivated, State: "ACTIVE",
					OccurredAt: lifecycleNow})}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.changes, 1)
				ch := f.mirror.changes[0]
				require.Equal(t, billing.ChangePaid, ch.Kind)
				require.Equal(t, "cand_1", ch.CandidateKey)
				require.Equal(t, "starter", ch.PlanCode)
				require.Equal(t, lifecycleNow.AddDate(0, 1, 0), ch.PeriodEnd)
			},
		},
		{
			name: "billed twice for the same invoice is applied each time (idempotent, forward only)",
			payload: func(t *testing.T) [][]byte {
				e := billing.LifecycleEvent{Event: billing.LifecycleBilled, InvoiceID: "inv_1", State: "ACTIVE",
					Data: map[string]any{"currentPeriodEnd": periodEnd}}
				return [][]byte{event(t, e), event(t, e)}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.changes, 2)
				want, _ := time.Parse(time.RFC3339, periodEnd)
				require.Equal(t, want, f.mirror.changes[1].PeriodEnd)
				require.Empty(t, f.mirror.changes[0].Receipt.Key, "billing re-emits billed with the advanced period")
			},
		},
		{
			name: "payment_failed without saved instrument collects and reminds once",
			payload: func(t *testing.T) [][]byte {
				e := billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_2",
					Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument, "currentPeriodEnd": periodEnd}}
				return [][]byte{event(t, e), event(t, e)}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.coll.collects, 1)
				require.Equal(t, "inv_2", f.coll.collects[0].InvoiceID)
				require.Equal(t, billing.CheckoutMethods(), f.coll.collects[0].Methods)
				require.Equal(t, "https://stawicv.com/pay", f.coll.collects[0].PublicBaseURL)
				require.Len(t, f.notices, 1)
				require.Equal(t, "https://pay.test/c/renew1", f.notices[0].PayURL)
				require.Equal(t, "renew1", f.notices[0].CheckoutRef, "the reference the pay page URL ends with")
				require.Equal(t, "prof_1", f.notices[0].ProfileID)
				require.Equal(t, "starter", f.notices[0].PlanCode)
				require.Empty(t, f.mirror.changes, "payment_failed does not change access")
			},
		},
		{
			name: "payment_failed for a card failure leaves retries to billing",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_3",
					Data: map[string]any{"lastRenewError": "card_declined"}})}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Empty(t, f.coll.collects)
				require.Empty(t, f.notices)
			},
		},
		{
			name: "past_due asks to pause with billing's period, on every delivery",
			payload: func(t *testing.T) [][]byte {
				e := billing.LifecycleEvent{Event: billing.LifecyclePastDue, InvoiceID: "inv_4", State: "SUSPENDED",
					Data: map[string]any{"currentPeriodEnd": "2026-12-01T00:00:00Z", "suspendedAt": "2026-12-01T00:05:00Z"}}
				return [][]byte{event(t, e), event(t, e)}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.changes, 2, "no receipt: dunning and suspension share the invoice")
				ch := f.mirror.changes[0]
				require.Equal(t, billing.ChangePastDue, ch.Kind)
				require.Empty(t, ch.Receipt.Key)
				require.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), ch.PeriodEnd, "the mirror pauses only once it is over")
			},
		},
		{
			name: "billed records the period on its invoice; activated without a period does not",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{
					event(t, billing.LifecycleEvent{Event: billing.LifecycleBilled, InvoiceID: "inv_p", State: "ACTIVE",
						Data: map[string]any{"currentPeriodEnd": periodEnd}}),
					event(t, billing.LifecycleEvent{Event: billing.LifecycleActivated, InvoiceID: "inv_a", State: "ACTIVE",
						OccurredAt: lifecycleNow}),
				}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.changes, 2)
				require.Equal(t, "inv_p", f.mirror.changes[0].PaidInvoiceID)
				require.Empty(t, f.mirror.changes[1].PaidInvoiceID, "an estimated period is not recorded")
			},
		},
		{
			name: "expired after a suspension ends the plan",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{event(t, billing.LifecycleEvent{Event: billing.LifecycleCancelled, State: "EXPIRED",
					Data: map[string]any{"currentPeriodEnd": "2026-10-01T00:00:00Z"}})}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.changes, 1)
				require.Equal(t, billing.ChangeCancelled, f.mirror.changes[0].Kind)
				require.True(t, f.mirror.changes[0].Ended)
			},
		},
		{
			name: "soft cancel keeps access to period end",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{event(t, billing.LifecycleEvent{Event: billing.LifecycleCancelled, State: "ACTIVE",
					Data: map[string]any{"cancelAtPeriodEnd": true, "currentPeriodEnd": periodEnd}})}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.changes, 1)
				ch := f.mirror.changes[0]
				require.Equal(t, billing.ChangeCancelled, ch.Kind)
				require.False(t, ch.Ended)
				require.True(t, ch.CancelAtPeriodEnd)
			},
		},
		{
			name: "hard cancel after the period ends the plan",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{event(t, billing.LifecycleEvent{Event: billing.LifecycleCancelled, State: "CANCELLED",
					Data: map[string]any{"currentPeriodEnd": "2026-12-01T00:00:00Z"}})}
			},
			check: func(t *testing.T, f *lifecycleFixture) {
				require.Len(t, f.mirror.changes, 1)
				require.True(t, f.mirror.changes[0].Ended)
			},
		},
		{
			name: "unknown and created events are acknowledged without effect",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{
					event(t, billing.LifecycleEvent{Event: "subscription.mystery"}),
					event(t, billing.LifecycleEvent{Event: billing.LifecycleCreated}),
				}
			},
			check: func(t *testing.T, f *lifecycleFixture) { require.Empty(t, f.mirror.changes) },
		},
		{
			name: "malformed payloads are dropped",
			payload: func(_ *testing.T) [][]byte {
				return [][]byte{[]byte("{not json"), []byte(`{"event":"subscription.billed"}`)}
			},
			check: func(t *testing.T, f *lifecycleFixture) { require.Empty(t, f.mirror.changes) },
		},
		{
			name: "another product's subscription is ignored",
			payload: func(t *testing.T) [][]byte {
				return [][]byte{event(t, billing.LifecycleEvent{Event: billing.LifecycleBilled, InvoiceID: "inv_x",
					ExternalEntityID: "x", ExternalEntityType: "other_product"})}
			},
			check: func(t *testing.T, f *lifecycleFixture) { require.Empty(t, f.mirror.changes) },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLifecycleFixture()
			for _, p := range tc.payload(t) {
				require.NoError(t, f.h.Handle(context.Background(), nil, p))
			}
			tc.check(t, f)
		})
	}
}

func TestLifecycleHandler_ReminderFailureReleasesClaimAndRetries(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	f.remindErr = errors.New("notification down")
	e := event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_9",
		Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})

	require.Error(t, f.h.Handle(context.Background(), nil, e), "redelivered")
	require.Equal(t, []string{billing.ReceiptKey(billing.LifecyclePaymentFailed, "sub_1", "inv_9")}, f.mirror.released)

	f.remindErr = nil
	require.NoError(t, f.h.Handle(context.Background(), nil, e))
	require.Len(t, f.notices, 1)
	require.NoError(t, f.h.Handle(context.Background(), nil, e))
	require.Len(t, f.notices, 1, "sent once per invoice")
}

func TestLifecycleHandler_StoreErrorIsRedelivered(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	f.mirror.applyErr = errors.New("db down")
	err := f.h.Handle(context.Background(), nil,
		event(t, billing.LifecycleEvent{Event: billing.LifecycleBilled, InvoiceID: "inv_1"}))
	require.Error(t, err)

	f.mirror.applyErr = billing.ErrCandidateUnknown
	require.NoError(t, f.h.Handle(context.Background(), nil,
		event(t, billing.LifecycleEvent{Event: billing.LifecycleBilled, InvoiceID: "inv_1"})), "unknown candidate is dropped")
}

func TestLifecycleHandler_PaidRenewalInvoiceSendsNoReminder(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	f.coll.collect = billing.StartSubscriptionResult{AlreadyComplete: true}
	require.NoError(t, f.h.Handle(context.Background(), nil, event(t, billing.LifecycleEvent{
		Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_5",
		Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})))
	require.Empty(t, f.notices)
}

// A hosted checkout page under a product path prefix still names its session
// ref, so the WhatsApp button rebuilds the same pay link.
func TestLifecycleHandler_CheckoutRefWithPathPrefix(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	f.coll.collect = billing.StartSubscriptionResult{
		PageURL: "https://stawicv.com/pay/c/renew1", SessionRef: "sess_renew1",
	}
	err := f.h.Handle(context.Background(), nil, event(t, billing.LifecycleEvent{
		Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_2",
		Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument},
	}))
	require.NoError(t, err)
	require.Len(t, f.notices, 1)
	require.Equal(t, "https://stawicv.com/pay/c/renew1", f.notices[0].PayURL)
	require.Equal(t, "renew1", f.notices[0].CheckoutRef)
}
