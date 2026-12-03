package billing_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// sqlStateErr is a driver error carrying a SQLSTATE.
type sqlStateErr string

func (e sqlStateErr) Error() string    { return "sqlstate " + string(e) }
func (e sqlStateErr) SQLState() string { return string(e) }

// failingLedger fails every Create with err.
type failingLedger struct {
	err   error
	calls int
}

func (l *failingLedger) Create(context.Context, billing.Checkout) error {
	l.calls++
	return l.err
}

func paymentFailedEvent(t *testing.T, invoice string) []byte {
	t.Helper()
	return event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: invoice,
		Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})
}

func TestLifecycleHandler_PermanentFailuresAreNotRedelivered(t *testing.T) {
	t.Parallel()
	key := billing.ReceiptKey(billing.LifecyclePaymentFailed, "sub_1", "inv_p")
	tests := []struct {
		name        string
		collectErr  error
		remindErr   error
		wantErr     bool
		wantRelease bool
	}{
		{name: "invoice not collectable", collectErr: connect.NewError(connect.CodeFailedPrecondition, "void")},
		{name: "invoice gone", collectErr: connect.NewError(connect.CodeNotFound, "gone")},
		{name: "invoice rejected", collectErr: connect.NewError(connect.CodeInvalidArgument, "bad")},
		{name: "not allowed", collectErr: connect.NewError(connect.CodePermissionDenied, "denied")},
		{name: "notification rejects the reminder", remindErr: connect.NewError(connect.CodeInvalidArgument, "no contact")},
		{name: "billing unavailable is redelivered", collectErr: connect.NewError(connect.CodeUnavailable, "down"),
			wantErr: true, wantRelease: true},
		{name: "plain error is redelivered", collectErr: errors.New("timeout"), wantErr: true, wantRelease: true},
		{name: "notification unavailable is redelivered", remindErr: connect.NewError(connect.CodeUnavailable, "down"),
			wantErr: true, wantRelease: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLifecycleFixture()
			f.coll.collectErr = tc.collectErr
			f.remindErr = tc.remindErr
			err := f.h.Handle(context.Background(), nil, paymentFailedEvent(t, "inv_p"))
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if tc.wantRelease {
				require.Equal(t, []string{key}, f.mirror.released)
				return
			}
			require.Empty(t, f.mirror.released, "the receipt stays claimed")
			// A redelivery is a no-op: billing is not called again.
			require.NoError(t, f.h.Handle(context.Background(), nil, paymentFailedEvent(t, "inv_p")))
			require.Len(t, f.coll.collects, 1)
		})
	}
}

func TestLifecycleHandler_LedgerRejectionStillSendsReminder(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	ledger := &failingLedger{err: sqlStateErr("23502")}
	f.h.Ledger = ledger
	require.NoError(t, f.h.Handle(context.Background(), nil, paymentFailedEvent(t, "inv_l")))
	require.Equal(t, 1, ledger.calls)
	require.Len(t, f.notices, 1, "the pay link goes out without the ledger row")
	require.Empty(t, f.mirror.released)
}

func TestLifecycleHandler_LedgerOutageIsRedelivered(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	f.h.Ledger = &failingLedger{err: errors.New("connection refused")}
	require.Error(t, f.h.Handle(context.Background(), nil, paymentFailedEvent(t, "inv_o")))
	require.Empty(t, f.notices)
	require.Len(t, f.mirror.released, 1)
}

func TestLifecycleHandler_RefundedSubscriptionGetsNoRenewalReminder(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	ok, err := f.mirror.ClaimReceipt(context.Background(), billing.Receipt{Key: billing.RefundReceiptKey("sub_1"), Event: "refund"})
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, f.h.Handle(context.Background(), nil, paymentFailedEvent(t, "inv_r")))
	require.Empty(t, f.coll.collects, "no pay page for a refunded subscription")
	require.Empty(t, f.notices)
}

func TestLifecycleHandler_DropsEventsOfAnotherPartition(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		tenant      string
		partition   string
		wantApplied bool
	}{
		{name: "configured partition", tenant: "t_cv", partition: "p_cv", wantApplied: true},
		{name: "other partition", tenant: "t_cv", partition: "p_other"},
		{name: "other tenant", tenant: "t_other", partition: "p_cv"},
		{name: "unstamped", tenant: "", partition: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLifecycleFixture()
			f.h.Partition = billing.Partition{TenantID: "t_cv", PartitionID: "p_cv"}
			require.NoError(t, f.h.Handle(context.Background(), nil, event(t, billing.LifecycleEvent{
				Event: billing.LifecycleActivated, OccurredAt: lifecycleNow,
				TenantID: tc.tenant, PartitionID: tc.partition})))
			if tc.wantApplied {
				require.Len(t, f.mirror.changes, 1)
			} else {
				require.Empty(t, f.mirror.changes)
			}
		})
	}
}
