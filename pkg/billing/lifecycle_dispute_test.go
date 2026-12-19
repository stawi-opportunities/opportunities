package billing_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// disputeEvent is subscription.suspended / subscription.reinstated of one
// dispute as service-billing publishes it.
func disputeEvent(t *testing.T, name, disputeID string, data map[string]any) []byte {
	t.Helper()
	if data == nil {
		data = map[string]any{"reason": "dispute", "dispute_id": disputeID, "invoice_id": "pay_1"}
	}
	return event(t, billing.LifecycleEvent{Event: name, Data: data})
}

func TestLifecycleHandler_Disputes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name    string
		payload func(t *testing.T) []byte
		want    []billing.SubscriptionChange
	}{
		{
			name:    "a dispute opened suspends, keyed by its dispute id",
			payload: func(t *testing.T) []byte { return disputeEvent(t, billing.LifecycleSuspended, "dp_1", nil) },
			want: []billing.SubscriptionChange{{
				Kind: billing.ChangeSuspended, DisputeID: "dp_1",
				Receipt: billing.Receipt{Key: billing.DisputeOpenedKey("sub_1", "dp_1"), Event: billing.LifecycleSuspended,
					SubscriptionID: "sub_1", InvoiceID: "pay_1"},
			}},
		},
		{
			name:    "a dispute won or withdrawn reinstates, keyed by its dispute id",
			payload: func(t *testing.T) []byte { return disputeEvent(t, billing.LifecycleReinstated, "dp_1", nil) },
			want: []billing.SubscriptionChange{{
				Kind: billing.ChangeReinstated, DisputeID: "dp_1",
				Receipt: billing.Receipt{Key: billing.DisputeClosedKey("sub_1", "dp_1"), Event: billing.LifecycleReinstated,
					SubscriptionID: "sub_1", InvoiceID: "pay_1"},
			}},
		},
		{
			name: "a suspension for another reason is not mirrored",
			payload: func(t *testing.T) []byte {
				return disputeEvent(t, billing.LifecycleSuspended, "", map[string]any{"reason": "fraud_review", "dispute_id": "dp_1"})
			},
		},
		{
			name: "a dispute event without a dispute id is dropped",
			payload: func(t *testing.T) []byte {
				return disputeEvent(t, billing.LifecycleSuspended, "", map[string]any{"reason": "dispute"})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newLifecycleFixture()
			require.NoError(t, f.h.Handle(ctx, nil, tt.payload(t)))
			require.Len(t, f.mirror.changes, len(tt.want))
			for i, w := range tt.want {
				got := f.mirror.changes[i]
				require.Equal(t, w.Kind, got.Kind)
				require.Equal(t, w.DisputeID, got.DisputeID)
				require.Equal(t, w.Receipt, got.Receipt)
				require.Equal(t, "cand_1", got.CandidateKey)
				require.Equal(t, "sub_1", got.SubscriptionID)
			}
		})
	}
}

// Opened and closed receipts of one dispute never collide, and differ per
// dispute and subscription.
func TestDisputeKeys(t *testing.T) {
	t.Parallel()
	keys := map[string]bool{}
	for _, k := range []string{
		billing.DisputeOpenedKey("sub_1", "dp_1"), billing.DisputeClosedKey("sub_1", "dp_1"),
		billing.DisputeOpenedKey("sub_1", "dp_2"), billing.DisputeOpenedKey("sub_2", "dp_1"),
	} {
		require.False(t, keys[k], k)
		keys[k] = true
	}
}
