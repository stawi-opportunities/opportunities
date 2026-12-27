package billing_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

var errNotPaid = connect.NewError(connect.CodeFailedPrecondition, "checkout session is not completed")

// fakeSessions reports every hosted checkout session in one status.
type fakeSessions struct {
	status string
	err    error
}

func (f fakeSessions) GetSession(_ context.Context, ref string) (billing.HostedSessionStatus, error) {
	return billing.HostedSessionStatus{Ref: ref, Status: f.status}, f.err
}

// monthsFixture sells plans with mobile money months on the real gateway.
type monthsFixture struct {
	coll     *fakeCollection
	invoices *fakeInvoices
	pending  *fakePending
	sessions fakeSessions
}

func newMonthsFixture(rows ...billing.Checkout) *monthsFixture {
	return &monthsFixture{
		coll: &fakeCollection{confirmErr: errNotPaid, cancelState: "CANCELLED",
			startRes: billing.StartSubscriptionResult{PageURL: "https://pay.test/c/card", SessionRef: "sess_card", SubscriptionID: "sub_card"}},
		invoices: &fakeInvoices{collect: billing.StartSubscriptionResult{PageURL: "https://pay.test/c/month", SessionRef: "sess_month"}},
		pending:  &fakePending{rows: rows, last: "chk_last"},
		sessions: fakeSessions{status: "pending"},
	}
}

func (f *monthsFixture) start(plan billing.Plan, price billing.Price) (billing.CheckoutResult, error) {
	gateway := billing.NewPaymentGatewayWithCheckout(nil, &fakeCheckout{}, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.test", Invoices: f.invoices})
	return billing.NewSubscriptionCheckout(f.coll, currencyBindings(), "https://stawicv.test").
		WithPending(f.pending).WithMonths(gateway, f.invoices, f.sessions).
		Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", ProfileID: "prof_1", Plan: plan, Country: "KE", Price: price})
}

// openMonth is a month of plan the candidate opened age ago and has not paid.
func openMonth(prompt string, plan billing.PlanID, amount int64, age time.Duration) billing.Checkout {
	return billing.Checkout{PromptID: prompt, PlanID: string(plan), Status: billing.StatusPending, Kind: billing.KindInvoice,
		Currency: "KES", AmountCents: amount, RedirectURL: "https://pay.test/c/" + prompt, BillingInvoiceID: "inv_" + prompt,
		BillingSessionRef: "sess_" + prompt, CreatedAt: time.Now().Add(-age)}
}

func openCard(prompt string, plan billing.PlanID) billing.Checkout {
	return billing.Checkout{PromptID: prompt, PlanID: string(plan), Status: billing.StatusPending, Kind: billing.KindSubscription,
		Currency: "USD", AmountCents: 1100, RedirectURL: "https://pay.test/c/" + prompt, BillingSubscriptionID: "sub_" + prompt,
		CreatedAt: time.Now().Add(-time.Minute)}
}

// By mobile money a plan is one month's invoice at the day's rate, with what
// it was worked out from; by card it is a subscription in US dollars that
// renews by itself.
func TestMonths_MobileMoneyIsOneInvoicePerMonth(t *testing.T) {
	t.Parallel()
	f := newMonthsFixture()
	res, err := f.start(starterPlan(t), priceIn(t, starterPlan(t), "KE", ""))
	require.NoError(t, err)
	require.Equal(t, billing.KindInvoice, res.Kind)
	require.Equal(t, int64(143300), res.AmountMinor)
	require.Equal(t, "KES", res.Currency)
	require.True(t, billing.StartsDirect(res), "the only payable checkout: its prompt may go out at once")
	require.Empty(t, f.coll.starts, "nothing renews by itself")
	require.Len(t, f.invoices.creates, 1)
	in := f.invoices.creates[0]
	require.Equal(t, int64(143300), in.AmountMinor)
	require.Equal(t, "US$11", in.Data["usd_amount"])
	require.Equal(t, "130.23", in.Data["fx_rate"])
	require.NotEmpty(t, in.Data["fx_rate_id"])
	require.NotEmpty(t, in.Data["fx_rate_at"])
	require.Equal(t, []string{"mobile_money"}, f.invoices.collects[0].Methods)

	f = newMonthsFixture()
	res, err = f.start(starterPlan(t), priceIn(t, starterPlan(t), "KE", "USD"))
	require.NoError(t, err)
	require.Equal(t, billing.KindSubscription, res.Kind)
	require.Equal(t, int64(1100), res.AmountMinor)
	require.Equal(t, "cv_usd", f.coll.starts[0].CatalogVersionID)
	require.Empty(t, f.invoices.creates)
}

// Two taps that both found nothing open raise one invoice; the next month's
// purchase is another one, as is a new attempt after a failed one.
func TestMonths_OnePurchaseOneInvoice(t *testing.T) {
	t.Parallel()
	price := priceIn(t, starterPlan(t), "KE", "")
	f := newMonthsFixture()
	first, err := f.start(starterPlan(t), price)
	require.NoError(t, err)
	second, err := f.start(starterPlan(t), price)
	require.NoError(t, err)
	require.Equal(t, first.PromptID, second.PromptID, "a double tap shares the invoice and its checkout")
	f.pending.last = first.PromptID
	next, err := f.start(starterPlan(t), price)
	require.NoError(t, err)
	require.NotEqual(t, first.PromptID, next.PromptID)

	for name, earlier := range map[string]billing.Invoice{
		"voided":              {ID: "inv_old", State: billing.InvoiceStateVoided, TotalMinor: price.AmountMinor},
		"priced at that rate": {ID: "inv_old", State: billing.InvoiceStateIssued, TotalMinor: price.AmountMinor + 500},
	} {
		f := newMonthsFixture()
		f.invoices.existing = map[string]billing.Invoice{first.PromptID: earlier}
		res, err := f.start(starterPlan(t), price)
		require.NoError(t, err, name)
		require.NotEqual(t, first.PromptID, res.PromptID, name)
		require.NotEqual(t, "inv_old", f.invoices.collects[0].InvoiceID, "%s: never charged at another amount", name)
		require.Equal(t, earlier.State != billing.InvoiceStateVoided, len(f.invoices.voids) == 1, name)
	}
}

// At most one plan checkout is payable, months and card subscriptions
// together. An open one is offered again, at its own amount, only when it
// costs no more than the amount shown now.
func TestMonths_OnePayableCheckout(t *testing.T) {
	t.Parallel()
	starter := starterPlan(t)
	managed, _ := billing.PlanByID(billing.PlanManaged)
	kes, usd := priceIn(t, starter, "KE", ""), priceIn(t, starter, "KE", "USD")
	paid := billing.ConfirmPaymentResult{Paid: true}
	voided := billing.ConfirmPaymentResult{InvoiceState: "VOIDED"}
	for _, tc := range []struct {
		name       string
		row        billing.Checkout
		plan       billing.Plan
		price      billing.Price
		sessions   fakeSessions
		confirm    *billing.ConfirmPaymentResult
		voidErr    error
		wantPrompt string // "" for a new month
		wantAmount int64
		wantVoid   bool
		wantCancel bool
		wantErr    error
	}{
		{name: "same month again", row: openMonth("m", "starter", 143300, time.Minute), plan: starter, price: kes, wantPrompt: "m", wantAmount: 143300},
		{name: "the rate rose: the cheaper open one", row: openMonth("m", "starter", 140000, time.Minute), plan: starter, price: kes, wantPrompt: "m", wantAmount: 140000},
		{name: "the rate fell: never more than shown", row: openMonth("m", "starter", 150000, time.Minute), plan: starter, price: kes, wantAmount: 143300, wantVoid: true},
		{name: "too old to offer again", row: openMonth("m", "starter", 143300, time.Hour), plan: starter, price: kes, wantAmount: 143300, wantVoid: true},
		{name: "month, then card", row: openMonth("m", "starter", 143300, time.Minute), plan: starter, price: usd, wantPrompt: "sess_card", wantAmount: 1100, wantVoid: true},
		{name: "card, then month", row: openCard("c", "starter"), plan: starter, price: kes, wantAmount: 143300, wantCancel: true},
		{name: "other plan", row: openMonth("m", "starter", 143300, time.Minute), plan: managed, price: priceIn(t, managed, "KE", ""), wantAmount: 1263200, wantVoid: true},
		{name: "PIN request on the phone", row: openMonth("m", "starter", 143300, time.Minute), plan: managed, price: priceIn(t, managed, "KE", ""),
			sessions: fakeSessions{status: "processing"}, wantErr: billing.ErrPaymentInProgress},
		{name: "paid, not applied yet", row: openMonth("m", "starter", 143300, time.Minute), plan: starter, price: usd, confirm: &paid, wantErr: billing.ErrPaymentInProgress},
		{name: "paid while it was being closed", row: openMonth("m", "starter", 143300, time.Minute), plan: starter, price: usd, voidErr: errNotPaid, wantErr: billing.ErrPaymentInProgress},
		{name: "already voided", row: openMonth("m", "starter", 143300, time.Minute), plan: starter, price: usd, confirm: &voided, wantPrompt: "sess_card", wantAmount: 1100},
		{name: "session unreadable", row: openMonth("m", "starter", 143300, time.Minute), plan: starter, price: usd,
			sessions: fakeSessions{err: errors.New("checkout down")}, wantErr: errors.New("checkout down")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newMonthsFixture(tc.row)
			if tc.sessions != (fakeSessions{}) {
				f.sessions = tc.sessions
			}
			if tc.confirm != nil {
				f.coll.confirm, f.coll.confirmErr = *tc.confirm, nil
			}
			f.invoices.voidErr = tc.voidErr
			res, err := f.start(tc.plan, tc.price)
			if tc.wantErr != nil {
				require.ErrorContains(t, err, tc.wantErr.Error())
				require.Empty(t, f.invoices.creates, "nothing new to pay")
				require.Empty(t, f.coll.starts)
				require.Empty(t, f.pending.resolved)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantAmount, res.AmountMinor)
			require.LessOrEqual(t, res.AmountMinor, tc.price.AmountMinor, "never more than shown")
			if tc.wantPrompt != "" {
				require.Equal(t, tc.wantPrompt, res.PromptID)
			} else {
				require.Len(t, f.invoices.creates, 1)
			}
			if tc.wantVoid {
				require.Equal(t, []string{tc.row.BillingInvoiceID}, f.invoices.voids)
			} else {
				require.Empty(t, f.invoices.voids)
			}
			require.Equal(t, tc.wantCancel, len(f.coll.cancels) == 1)
		})
	}
}

// Without months wired a local amount is refused: it is never sold as a
// subscription that would renew at another price.
func TestMonths_NotWired(t *testing.T) {
	t.Parallel()
	coll := &fakeCollection{}
	_, err := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(&fakePending{}).
		Start(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: starterPlan(t), Country: "KE", Price: priceIn(t, starterPlan(t), "KE", "")})
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
	require.Empty(t, coll.starts)
}

// A month replaced by another checkout and then paid on its old page grants
// nothing: billing holds the money for a refund, and operators are told.
func TestActivator_PaymentOfAReplacedMonthIsRefundDue(t *testing.T) {
	t.Parallel()
	for state, wantErr := range map[string]error{"VOIDED": nil, "ISSUED": billing.ErrPaymentNotSettled} {
		store := newFakeStore()
		store.rows["chk_m"] = billing.Checkout{PromptID: "chk_m", CandidateID: "cand_1", PlanID: "starter", Status: billing.StatusFailed,
			Error: "replaced by a newer checkout", Kind: billing.KindInvoice, BillingInvoiceID: "inv_m", BillingSessionRef: "sess_m"}
		grants := &fakeActivator{}
		coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{InvoiceID: "inv_m", InvoiceState: state}}
		act := billing.NewActivator(store, grants).WithSubscriptions(coll, nil, newFakeMirror())
		require.ErrorIs(t, act.Activate(context.Background(), "chk_m", billing.StatusPaid, "", ""), wantErr, state)
		require.Equal(t, wantErr == nil, store.outcomes["chk_m"] == billing.OutcomeRefundDue, state)
		require.Zero(t, grants.calls, state)
	}
}
