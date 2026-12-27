package billing_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// fakeSubReader serves GetSubscription from a queue of reads (the last
// one repeats).
type fakeSubReader struct {
	mu    sync.Mutex
	reads []billing.BillingSubscription
	err   error
	// errs, when set, is the error of each read in turn (nil: the read).
	errs []error
	n    int
}

func (r *fakeSubReader) GetSubscription(context.Context, string) (billing.BillingSubscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return billing.BillingSubscription{}, r.err
	}
	i := r.n
	r.n++
	if i < len(r.errs) && r.errs[i] != nil {
		return billing.BillingSubscription{}, r.errs[i]
	}
	return r.reads[min(i, len(r.reads)-1)], nil
}

type memLedger struct {
	rows []billing.Checkout
	err  error
}

func (l *memLedger) Create(_ context.Context, c billing.Checkout) error {
	if l.err != nil {
		return l.err
	}
	l.rows = append(l.rows, c)
	return nil
}

type pendingInvoice string

func (p pendingInvoice) LatestPendingRenewalInvoice(context.Context, string) (string, error) {
	return string(p), nil
}

var renewNow = time.Date(2027, 2, 20, 9, 0, 0, 0, time.UTC)

type renewFixture struct {
	r      *billing.Renewer
	reader *fakeSubReader
	coll   *fakeCollection
	mirror *fakeMirror
	ledger *memLedger
}

func newRenewFixture(reads ...billing.BillingSubscription) *renewFixture {
	f := &renewFixture{
		reader: &fakeSubReader{reads: reads},
		coll:   &fakeCollection{collect: billing.StartSubscriptionResult{PageURL: "https://pay.test/c/r1", SessionRef: "sess_r1"}},
		mirror: newFakeMirror(),
		ledger: &memLedger{},
	}
	f.r = &billing.Renewer{
		Reader: f.reader, Collection: f.coll, Mirror: f.mirror, Ledger: f.ledger,
		Plans: &memBindings{rows: []billing.PlanBinding{{BillingPlanID: "bp_kes", PlanCode: "starter",
			AmountCents: 130000, Currency: "KES"}}},
		ReturnURL:     "https://stawicv.test/dashboard/?billing=success",
		PublicBaseURL: "https://stawicv.com/pay",
		Now:           func() time.Time { return renewNow },
	}
	return f
}

func suspended(inv string) billing.BillingSubscription {
	return billing.BillingSubscription{ID: "sub_1", PlanID: "bp_kes", State: "4",
		CurrentPeriodEnd: renewNow.AddDate(0, 0, -10), SuspendedAt: "2027-02-10T09:00:00Z", LastRenewInvoiceID: inv}
}

func active(end time.Time) billing.BillingSubscription {
	return billing.BillingSubscription{ID: "sub_1", PlanID: "bp_kes", State: billing.BillingStateActive, CurrentPeriodEnd: end}
}

var renewTarget = billing.RenewTarget{CandidateID: "cand_1", PlanID: "starter", BillingSubscriptionID: "sub_1"}

func TestRenewer_OpensThePayPageOfTheOutstandingRenewal(t *testing.T) {
	t.Parallel()
	f := newRenewFixture(suspended("inv_r"))
	res, err := f.r.Renew(context.Background(), renewTarget)
	require.NoError(t, err)
	require.Equal(t, billing.RenewResult{Status: billing.RenewRedirect, PageURL: "https://pay.test/c/r1", SessionRef: "sess_r1"}, res)
	require.Len(t, f.coll.collects, 1)
	in := f.coll.collects[0]
	require.Equal(t, "inv_r", in.InvoiceID)
	require.Equal(t, "https://stawicv.test/dashboard/?billing=success", in.ReturnURL)
	require.Equal(t, billing.MethodsFor("KES"), in.Methods, "paid in the subscription's currency")
	require.Equal(t, "https://stawicv.com/pay", in.PublicBaseURL)
	require.Len(t, f.ledger.rows, 1)
	row := f.ledger.rows[0]
	require.Equal(t, billing.Checkout{PromptID: "sess_r1", CandidateID: "cand_1", PlanID: "starter",
		Route: string(billing.RouteCheckout), Status: billing.StatusPending, AmountCents: 130000, Currency: "KES",
		RedirectURL: "https://pay.test/c/r1", Kind: billing.KindSubscription, BillingSubscriptionID: "sub_1",
		BillingInvoiceID: "inv_r"}, row)
	require.Empty(t, f.mirror.changes)
}

func TestRenewer_Outcomes(t *testing.T) {
	t.Parallel()
	newEnd := renewNow.AddDate(0, 1, 0)
	inFlight := connect.NewError(connect.CodeFailedPrecondition, "approve the request on your phone")
	tests := []struct {
		name    string
		reads   []billing.BillingSubscription
		setup   func(f *renewFixture)
		wantErr error
		want    billing.RenewResult
		check   func(t *testing.T, f *renewFixture)
	}{
		{
			name:    "a PIN prompt is still in flight",
			reads:   []billing.BillingSubscription{suspended("inv_r")},
			setup:   func(f *renewFixture) { f.coll.collectErr = inFlight },
			wantErr: billing.ErrRenewalInFlight,
			check:   func(t *testing.T, f *renewFixture) { require.Empty(t, f.ledger.rows) },
		},
		{
			name:    "the invoice was voided: billing expired the subscription",
			reads:   []billing.BillingSubscription{suspended("inv_r"), {ID: "sub_1", State: billing.BillingStateExpired, CurrentPeriodEnd: renewNow.AddDate(0, 0, -60)}},
			setup:   func(f *renewFixture) { f.coll.collectErr = inFlight },
			wantErr: billing.ErrPlanEnded,
			check: func(t *testing.T, f *renewFixture) {
				require.Len(t, f.mirror.changes, 1)
				require.Equal(t, billing.ChangeCancelled, f.mirror.changes[0].Kind)
				require.True(t, f.mirror.changes[0].Ended)
			},
		},
		{
			name:  "the PIN prompt already succeeded and billing reactivated",
			reads: []billing.BillingSubscription{suspended("inv_r"), active(newEnd)},
			setup: func(f *renewFixture) { f.coll.collect = billing.StartSubscriptionResult{AlreadyComplete: true} },
			want:  billing.RenewResult{Status: billing.RenewActive, PeriodEnd: newEnd},
			check: func(t *testing.T, f *renewFixture) {
				require.Len(t, f.mirror.changes, 1)
				ch := f.mirror.changes[0]
				require.Equal(t, billing.ChangePaid, ch.Kind)
				require.Equal(t, newEnd, ch.PeriodEnd)
				require.Equal(t, "inv_r", ch.PaidInvoiceID)
				require.Equal(t, "starter", ch.PlanCode)
			},
		},
		{
			name:  "paid but billing has not reactivated yet",
			reads: []billing.BillingSubscription{suspended("inv_r")},
			setup: func(f *renewFixture) { f.coll.collect = billing.StartSubscriptionResult{AlreadyComplete: true} },
			want:  billing.RenewResult{Status: billing.RenewConfirming},
			check: func(t *testing.T, f *renewFixture) { require.Empty(t, f.mirror.changes) },
		},
		{
			name:  "billing reactivated already (event missed): restored, nothing collected",
			reads: []billing.BillingSubscription{active(newEnd)},
			want:  billing.RenewResult{Status: billing.RenewActive, PeriodEnd: newEnd},
			check: func(t *testing.T, f *renewFixture) {
				require.Empty(t, f.coll.collects)
				require.Len(t, f.mirror.changes, 1)
			},
		},
		{
			name:    "no outstanding invoice",
			reads:   []billing.BillingSubscription{suspended("")},
			wantErr: billing.ErrNoOutstandingRenewal,
			check:   func(t *testing.T, f *renewFixture) { require.Empty(t, f.coll.collects) },
		},
		{
			name:  "older billing names no invoice: the open renewal pay link's",
			reads: []billing.BillingSubscription{{ID: "sub_1", PlanID: "bp_kes", State: billing.BillingStateActive, CurrentPeriodEnd: renewNow.AddDate(0, 0, -3)}},
			setup: func(f *renewFixture) { f.r.Pending = pendingInvoice("inv_old") },
			want:  billing.RenewResult{Status: billing.RenewRedirect, PageURL: "https://pay.test/c/r1", SessionRef: "sess_r1"},
			check: func(t *testing.T, f *renewFixture) { require.Equal(t, "inv_old", f.coll.collects[0].InvoiceID) },
		},
		{
			name:    "the ledger row cannot be written",
			reads:   []billing.BillingSubscription{suspended("inv_r")},
			setup:   func(f *renewFixture) { f.ledger.err = errors.New("db down") },
			wantErr: errors.New("record renewal checkout"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRenewFixture(tc.reads...)
			if tc.setup != nil {
				tc.setup(f)
			}
			res, err := f.r.Renew(context.Background(), renewTarget)
			switch {
			case tc.wantErr == nil:
				require.NoError(t, err)
				require.Equal(t, tc.want, res)
			case errors.Is(err, tc.wantErr):
			default:
				require.ErrorContains(t, err, tc.wantErr.Error())
			}
			if tc.check != nil {
				tc.check(t, f)
			}
		})
	}
}

func TestRenewer_RefusesWithoutASubscriptionOrBilling(t *testing.T) {
	t.Parallel()
	f := newRenewFixture(suspended("inv_r"))
	_, err := f.r.Renew(context.Background(), billing.RenewTarget{CandidateID: "cand_1"})
	require.ErrorIs(t, err, billing.ErrNotPaused)
	_, err = (&billing.Renewer{}).Renew(context.Background(), renewTarget)
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
	f.reader.err = errors.New("billing down")
	_, err = f.r.Renew(context.Background(), renewTarget)
	require.Error(t, err)
}

// Without a ledger the pay page still opens; only the checkout row is skipped.
func TestRenewer_WithoutALedgerStillOpensThePayPage(t *testing.T) {
	t.Parallel()
	f := newRenewFixture(suspended("inv_r"))
	f.r.Ledger = nil
	res, err := f.r.Renew(context.Background(), renewTarget)
	require.NoError(t, err)
	require.Equal(t, billing.RenewRedirect, res.Status)
	require.Equal(t, "https://pay.test/c/r1", res.PageURL)
	require.Empty(t, f.ledger.rows)
}

// Billing ending or losing the subscription releases the paused row and
// answers ErrPlanEnded; an invoice it no longer collects is not "in flight".
func TestRenewer_EndedLostOrUnpayable(t *testing.T) {
	t.Parallel()
	notFound := fmt.Errorf("billing: subscription sub_1: %w", billing.ErrSubscriptionNotFound)
	refused := connect.NewError(connect.CodeFailedPrecondition, "invoice cannot be collected")
	void := connect.NewError(connect.CodeFailedPrecondition, "invoice is void")
	oldBilling := billing.BillingSubscription{ID: "sub_1", PlanID: "bp_kes", State: billing.BillingStateActive,
		CurrentPeriodEnd: renewNow.AddDate(0, 0, -3)}
	moved := suspended("inv_new")
	tests := []struct {
		name     string
		reads    []billing.BillingSubscription
		readErrs []error
		setup    func(f *renewFixture)
		wantErr  error
		wantKind billing.ChangeKind
	}{
		{name: "billing has no such subscription", reads: []billing.BillingSubscription{{}},
			readErrs: []error{notFound}, wantErr: billing.ErrPlanEnded, wantKind: billing.ChangeGone},
		{name: "lost between the read and the collection", reads: []billing.BillingSubscription{suspended("inv_r")},
			readErrs: []error{nil, notFound}, setup: func(f *renewFixture) { f.coll.collectErr = refused },
			wantErr: billing.ErrPlanEnded, wantKind: billing.ChangeGone},
		{name: "cancelled in billing", reads: []billing.BillingSubscription{{ID: "sub_1", State: billing.BillingStateCancelled,
			CurrentPeriodEnd: renewNow.AddDate(0, 0, -5)}}, wantErr: billing.ErrPlanEnded, wantKind: billing.ChangeCancelled},
		{name: "an old pay link's invoice was voided (older billing)", reads: []billing.BillingSubscription{oldBilling},
			setup: func(f *renewFixture) {
				f.r.Pending = pendingInvoice("inv_old")
				f.coll.collectErr = refused
			}, wantErr: billing.ErrNoOutstandingRenewal},
		{name: "billing moved on to another renewal invoice", reads: []billing.BillingSubscription{suspended("inv_r"), moved},
			setup: func(f *renewFixture) { f.coll.collectErr = refused }, wantErr: billing.ErrNoOutstandingRenewal},
		{name: "billing says the invoice is void", reads: []billing.BillingSubscription{suspended("inv_r")},
			setup: func(f *renewFixture) { f.coll.collectErr = void }, wantErr: billing.ErrNoOutstandingRenewal},
		{name: "billing has no such invoice", reads: []billing.BillingSubscription{suspended("inv_r")},
			setup:   func(f *renewFixture) { f.coll.collectErr = connect.NewError(connect.CodeNotFound, "no invoice") },
			wantErr: billing.ErrNoOutstandingRenewal},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRenewFixture(tc.reads...)
			f.reader.errs = tc.readErrs
			if tc.setup != nil {
				tc.setup(f)
			}
			_, err := f.r.Renew(context.Background(), renewTarget)
			require.ErrorIs(t, err, tc.wantErr)
			require.NotErrorIs(t, err, billing.ErrRenewalInFlight)
			if tc.wantKind == "" {
				require.Empty(t, f.mirror.changes)
				return
			}
			require.Len(t, f.mirror.changes, 1)
			require.Equal(t, tc.wantKind, f.mirror.changes[0].Kind)
			require.Equal(t, "sub_1", f.mirror.changes[0].SubscriptionID)
		})
	}
}

// An old pay link's invoice refused with billing's in-flight answer is a
// payment in progress, not "nothing to pay".
func TestRenewer_OldPayLinkWithAPaymentInFlight(t *testing.T) {
	t.Parallel()
	f := newRenewFixture(billing.BillingSubscription{ID: "sub_1", PlanID: "bp_kes", State: billing.BillingStateActive,
		CurrentPeriodEnd: renewNow.AddDate(0, 0, -3)})
	f.r.Pending = pendingInvoice("inv_old")
	f.coll.collectErr = connect.NewError(connect.CodeFailedPrecondition,
		"a payment request is pending: approve the request on your phone or retry in a few minutes")
	_, err := f.r.Renew(context.Background(), renewTarget)
	require.ErrorIs(t, err, billing.ErrRenewalInFlight)
	require.NotErrorIs(t, err, billing.ErrNoOutstandingRenewal)
}
