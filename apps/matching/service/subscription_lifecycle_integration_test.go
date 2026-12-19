//go:build integration

package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// billingFake stands in for service-billing (CollectionService +
// GetSubscription) and checkout's refund signal.
type billingFake struct {
	mu        sync.Mutex
	n         int
	subs      map[string]billing.BillingSubscription
	confirms  map[string]int
	paid      map[string]bool // session ref -> settled
	voided    map[string]bool // session ref of an invoice ("bsess_*") -> voided
	cancels   []string
	collects  []string
	refunds   map[string]billing.RefundStatus
	starts    []billing.StartSubscriptionRequest
	sessionOf map[string]string // session ref -> subscription id
	cancelErr error             // CancelSubscription answer (recorded either way)
	// collectErr fails CollectPayment; collectDone answers it with
	// AlreadyComplete (the renewal was already paid).
	collectErr  error
	collectDone bool
}

func newBillingFake() *billingFake {
	return &billingFake{subs: map[string]billing.BillingSubscription{}, confirms: map[string]int{},
		paid: map[string]bool{}, voided: map[string]bool{}, refunds: map[string]billing.RefundStatus{}, sessionOf: map[string]string{}}
}

func (f *billingFake) StartSubscription(_ context.Context, in billing.StartSubscriptionRequest) (billing.StartSubscriptionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	sub := "sub_e2e_" + string(rune('a'+f.n))
	ref := "sess_e2e_" + string(rune('a'+f.n)) + "0000"
	f.starts = append(f.starts, in)
	f.subs[sub] = billing.BillingSubscription{ID: sub, ProfileID: in.ProfileID, PlanID: in.PlanID, State: billing.BillingStatePending}
	f.sessionOf[ref] = sub
	return billing.StartSubscriptionResult{PageURL: "https://pay.test/c/" + ref, SessionRef: ref,
		InvoiceID: "inv_signup_" + sub, SubscriptionID: sub}, nil
}

func (f *billingFake) ConfirmPayment(_ context.Context, ref string) (billing.ConfirmPaymentResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms[ref]++
	if strings.HasPrefix(ref, "bsess_") { // a purchase's invoice, no subscription
		switch {
		case !f.paid[ref]:
			return billing.ConfirmPaymentResult{}, connect.NewError(connect.CodeFailedPrecondition, "checkout session is not completed")
		case f.voided[ref]:
			return billing.ConfirmPaymentResult{InvoiceState: "VOIDED"}, nil
		}
		return billing.ConfirmPaymentResult{InvoiceState: "PAID", Paid: true}, nil
	}
	sub := f.sessionOf[ref]
	if !f.paid[ref] {
		return billing.ConfirmPaymentResult{SubscriptionID: sub, InvoiceState: "ISSUED"}, nil
	}
	s := f.subs[sub]
	if s.State == billing.BillingStateCancelled && s.CurrentPeriodEnd.IsZero() {
		// Paid after it was closed: held for a refund, never activated.
		return billing.ConfirmPaymentResult{SubscriptionID: sub, SubscriptionState: s.State, InvoiceState: "VOIDED"}, nil
	}
	if s.State == billing.BillingStatePending {
		s.State = billing.BillingStateActive
		s.CurrentPeriodEnd = time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
		f.subs[sub] = s
	}
	return billing.ConfirmPaymentResult{SubscriptionID: sub, SubscriptionState: s.State, InvoiceState: "PAID", Paid: true}, nil
}

func (f *billingFake) CancelSubscription(_ context.Context, id string) (billing.CancelSubscriptionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, id)
	if f.cancelErr != nil {
		return billing.CancelSubscriptionResult{}, f.cancelErr
	}
	s := f.subs[id]
	if s.State == billing.BillingStatePending {
		s.State = billing.BillingStateCancelled // never paid: ends now
	} else {
		s.CancelAtPeriodEnd = true
	}
	f.subs[id] = s
	return billing.CancelSubscriptionResult{SubscriptionID: id, SubscriptionState: s.State}, nil
}

func (f *billingFake) CollectPayment(_ context.Context, in billing.CollectPaymentRequest) (billing.StartSubscriptionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collects = append(f.collects, in.InvoiceID)
	if f.collectErr != nil {
		return billing.StartSubscriptionResult{}, f.collectErr
	}
	if f.collectDone {
		return billing.StartSubscriptionResult{AlreadyComplete: true, InvoiceID: in.InvoiceID}, nil
	}
	return billing.StartSubscriptionResult{PageURL: "https://pay.test/c/renew_" + in.InvoiceID, SessionRef: "sess_r_" + in.InvoiceID}, nil
}

func (f *billingFake) GetSubscription(_ context.Context, id string) (billing.BillingSubscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.subs[id]
	if !ok {
		return billing.BillingSubscription{}, billing.ErrSubscriptionNotFound
	}
	return s, nil
}

func (f *billingFake) GetSessionRefund(_ context.Context, ref string) (billing.RefundStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refunds[ref], nil
}

func (f *billingFake) set(fn func(f *billingFake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

type subsEnv struct {
	*lifecycleEnv
	bill     *billingFake
	bindings *billing.BindingStore
	consumer *billing.LifecycleHandler
	notices  []billing.RenewalNotice
}

// newSubsEnv wires checkout, status, cancel, /me/subscription, the
// lifecycle consumer and the reconciler the way cmd/main.go does with
// BILLING_SUBSCRIPTIONS_URI set, over a migrated database.
func newSubsEnv(t *testing.T) *subsEnv {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(_ context.Context, _ bool) *gorm.DB { return g }
	repo := repository.NewCandidateRepository(dbFn)
	store := billing.NewStore(db)
	bill := newBillingFake()
	bindings := billing.NewBindingStore(dbFn)
	require.NoError(t, bindings.ReplaceCurrent(ctx, billing.CurrencyUSD, []billing.PlanBinding{
		{BillingPlanID: "bp_starter", PlanCode: "starter", CatalogID: billing.SeekerCatalogID, CatalogVersionID: "cv_1",
			SpecHash: "h", AmountCents: 1000, Currency: "USD"},
		{BillingPlanID: "bp_managed", PlanCode: "managed", CatalogID: billing.SeekerCatalogID, CatalogVersionID: "cv_1",
			SpecHash: "hm", AmountCents: 9700, Currency: "USD"},
	}))
	act := billing.NewActivator(store, repo).WithSubscriptions(bill, bill, repo)
	gw := &lifecycleGateway{statuses: map[string]billing.StatusResult{}}
	subCheckout := billing.NewSubscriptionCheckout(bill, bindings, "https://stawicv.test").WithPending(store)
	auth := httpmw.NewCandidateAuth(nil)

	mux := http.NewServeMux()
	mux.Handle("POST /billing/checkout", auth(httpv1.CheckoutHandler(httpv1.CheckoutDeps{
		Gateway: gw, Store: store, Candidates: repo, Subscriptions: subCheckout})))
	mux.Handle("GET /billing/checkout/status", auth(httpv1.CheckoutStatusHandler(httpv1.CheckoutStatusDeps{
		Gateway: gw, Store: store, Activator: act, Candidates: repo})))
	life := httpv1.BillingLifecycleDeps{Candidates: repo, Store: store, Collection: bill}
	mux.Handle("POST /billing/cancel", auth(httpv1.CancelHandler(life)))
	mux.Handle("POST /billing/change-plan", auth(httpv1.ChangePlanHandler(life)))
	mux.Handle("GET /me/subscription", auth(httpv1.SubscriptionHandler(httpv1.SubscriptionDeps{Candidates: repo})))
	mux.Handle("POST /billing/renew", auth(httpv1.RenewHandler(httpv1.RenewDeps{Candidates: repo,
		Renewer: &billing.Renewer{Reader: bill, Collection: bill, Mirror: repo, Plans: bindings,
			Ledger: store, Pending: store, ReturnURL: subCheckout.ReturnURL()}})))

	e := &subsEnv{
		lifecycleEnv: &lifecycleEnv{t: t, ctx: ctx, db: db, repo: repo, gw: gw, mux: mux,
			rec: billing.NewReconciler(store, gw, act, 100).WithFinalizer(repo).
				WithSubscriptionSync(bill, repo).WithRefundWatch(bill, store, repo, bill)},
		bill: bill, bindings: bindings,
	}
	e.consumer = &billing.LifecycleHandler{
		Mirror: repo, Plans: bindings, Collection: bill, ReturnURL: subCheckout.ReturnURL(), Ledger: store,
		Remind: func(_ context.Context, n billing.RenewalNotice) error {
			e.notices = append(e.notices, n)
			return nil
		},
	}
	return e
}

func (e *subsEnv) deliver(evt billing.LifecycleEvent) {
	e.t.Helper()
	raw, err := json.Marshal(evt)
	require.NoError(e.t, err)
	require.NoError(e.t, e.consumer.Handle(e.ctx, nil, raw))
}

// subscribe runs checkout → hosted page paid → status poll for profile
// sub and returns the candidate and the billing subscription id.
func (e *subsEnv) subscribe(sub string) (*domain.CandidateProfile, string, string) {
	e.t.Helper()
	return e.subscribeTo(sub, "starter")
}

func (e *subsEnv) subscribeTo(sub, plan string) (*domain.CandidateProfile, string, string) {
	e.t.Helper()
	cand, err := e.repo.EnsureByProfileID(e.ctx, sub)
	require.NoError(e.t, err)
	e.exec(`INSERT INTO candidate_match_indexes (candidate_id, embedding, daily_cap, weekly_cap)
	        VALUES ($1, array_fill(0.1::real, ARRAY[1024])::vector, 1, 3) ON CONFLICT DO NOTHING`, sub)

	code, body, raw := e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": plan})
	require.Equal(e.t, http.StatusOK, code, raw)
	require.Equal(e.t, "redirect", body["status"])
	ref := body["prompt_id"].(string)
	require.Contains(e.t, body["redirect_url"], ref)

	var kind, billingSub, invoice, ledgerCand string
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT kind, billing_subscription_id, billing_invoice_id, candidate_id FROM candidate_checkouts WHERE prompt_id=$1`, ref).
		Scan(&kind, &billingSub, &invoice, &ledgerCand))
	require.Equal(e.t, billing.KindSubscription, kind)
	require.Equal(e.t, cand.ID, ledgerCand)
	require.NotEmpty(e.t, billingSub)
	require.NotEmpty(e.t, invoice)

	// Session completes but billing has not settled yet: activation backs off.
	e.gw.set(ref, billing.StatusResult{Status: billing.StatusPaid})
	code, _, raw = e.call(http.MethodGet, "/billing/checkout/status?prompt_id="+ref, sub, nil)
	require.Equal(e.t, http.StatusOK, code, raw)
	require.NotEqual(e.t, domain.SubscriptionPaid, e.row(cand.ID).Subscription, "not paid before billing settles")

	e.bill.set(func(f *billingFake) { f.paid[ref] = true })
	e.exec(`UPDATE candidate_checkouts SET next_activation_at = NULL WHERE prompt_id = $1`, ref)
	res, err := e.rec.Run(e.ctx)
	require.NoError(e.t, err)
	require.GreaterOrEqual(e.t, res.Activated, 1)
	return e.row(cand.ID), billingSub, ref
}

func TestSubscriptionLifecycle_CheckoutConfirmEventsCancel(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_subscriber"
	cand, billingSub, ref := e.subscribe(sub)

	require.Equal(t, domain.SubscriptionPaid, cand.Subscription)
	require.Equal(t, billingSub, cand.BillingSubscriptionID)
	require.Equal(t, "starter", cand.PlanID)
	require.NotNil(t, cand.CurrentPeriodEnd)
	require.Equal(t, []int{2, 5}, e.caps(sub), "starter caps")
	require.Equal(t, 2, e.bill.confirms[ref], "one unsettled try, one confirm")
	start := e.bill.starts[0]
	require.Equal(t, sub, start.ProfileID)
	require.Equal(t, cand.ID, start.ExternalEntityID)
	require.Equal(t, "bp_starter", start.PlanID)
	require.Equal(t, "cv_1", start.CatalogVersionID)

	code, body, raw := e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "subscription", body["kind"])
	require.Equal(t, true, body["renews"])
	require.Equal(t, "active", body["status"])

	// Subscribed: no second checkout, no local plan switch.
	code, _, raw = e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "already_subscribed")
	code, _, raw = e.call(http.MethodPost, "/billing/change-plan", sub, map[string]string{"plan_id": "managed"})
	require.Equal(t, http.StatusConflict, code, raw)

	// Renewal billed (twice, same invoice): period moves to billing's end once.
	next := cand.CurrentPeriodEnd.AddDate(0, 1, 0).UTC().Truncate(time.Second)
	billed := billing.LifecycleEvent{Event: billing.LifecycleBilled, SubscriptionID: billingSub, ProfileID: sub,
		PlanID: "bp_starter", State: "ACTIVE", ExternalEntityID: cand.ID, ExternalEntityType: billing.ExternalEntityTypeSeeker,
		InvoiceID: "inv_renew_1", Data: map[string]any{"currentPeriodEnd": next.Format(time.RFC3339)}}
	e.deliver(billed)
	require.True(t, next.Equal(*e.row(cand.ID).CurrentPeriodEnd))
	// An older event replayed late never shortens the period.
	older := billed
	older.InvoiceID = "inv_signup_old"
	older.Data = map[string]any{"currentPeriodEnd": cand.CurrentPeriodEnd.UTC().Format(time.RFC3339)}
	e.deliver(older)
	e.deliver(billed)
	require.True(t, next.Equal(*e.row(cand.ID).CurrentPeriodEnd))
	// Billing re-emits billed for the same invoice once the renewal sweep
	// advances the period: the later end is applied.
	further := next.AddDate(0, 1, 0)
	billed.Data = map[string]any{"currentPeriodEnd": further.Format(time.RFC3339)}
	e.deliver(billed)
	require.True(t, further.Equal(*e.row(cand.ID).CurrentPeriodEnd))
	next = further

	// Renewal could not be charged (mobile money): pay link, once.
	failed := billed
	failed.Event, failed.InvoiceID = billing.LifecyclePaymentFailed, "inv_renew_2"
	failed.Data = map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument, "currentPeriodEnd": next.Format(time.RFC3339)}
	e.deliver(failed)
	e.deliver(failed)
	require.Equal(t, []string{"inv_renew_2"}, e.bill.collects)
	require.Len(t, e.notices, 1)
	require.Equal(t, "https://pay.test/c/renew_inv_renew_2", e.notices[0].PayURL)
	require.Equal(t, sub, e.notices[0].ProfileID)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)
	// The renewal pay page is a ledger row the reconciler confirms and
	// the refund watch covers.
	var rKind, rSub, rInv, rCand string
	var rAmount int64
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT kind, billing_subscription_id, billing_invoice_id, candidate_id, amount_cents
	    FROM candidate_checkouts WHERE prompt_id = 'sess_r_inv_renew_2'`).Scan(&rKind, &rSub, &rInv, &rCand, &rAmount))
	require.Equal(t, []string{billing.KindSubscription, billingSub, "inv_renew_2", cand.ID}, []string{rKind, rSub, rInv, rCand})
	require.EqualValues(t, 1000, rAmount)

	// Billing gives up collecting before the period ends (dunning): the
	// paid period is never cut short.
	pastDue := failed
	pastDue.Event = billing.LifecyclePastDue
	e.deliver(pastDue)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)
	code, body, _ = e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "active", body["status"])

	// The renewal is paid after all.
	paidLate := billed
	paidLate.InvoiceID = "inv_renew_2"
	e.deliver(paidLate)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)

	// Cancel renewal: billing cancels at period end; access stays.
	code, body, raw = e.call(http.MethodPost, "/billing/cancel", sub, map[string]string{"reason": "found_job"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, []string{billingSub}, e.bill.cancels)
	require.Equal(t, next.Format(time.RFC3339), body["access_until"])
	row := e.row(cand.ID)
	require.True(t, row.CancelAtPeriodEnd)
	require.Equal(t, domain.SubscriptionPaid, row.Subscription)
	code, body, _ = e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, false, body["renews"])

	// Billing finalises after the period: the plan ends.
	ended := billed
	ended.Event, ended.State, ended.InvoiceID = billing.LifecycleCancelled, "CANCELLED", ""
	ended.Data = map[string]any{"currentPeriodEnd": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}
	e.deliver(ended)
	row = e.row(cand.ID)
	require.Equal(t, domain.SubscriptionCancelled, row.Subscription)
	require.Empty(t, row.PlanID)
	require.Equal(t, []int{1, 3}, e.caps(sub), "free caps")
}

// Managed is sold, paid and activated like Starter, at its own price.
func TestSubscriptionLifecycle_ManagedPurchase(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_managed"
	cand, billingSub, ref := e.subscribeTo(sub, "managed")

	require.Equal(t, domain.SubscriptionPaid, cand.Subscription)
	require.Equal(t, billingSub, cand.BillingSubscriptionID)
	require.Equal(t, "managed", cand.PlanID)
	require.Equal(t, "bp_managed", e.bill.starts[0].PlanID)
	var amount int64
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`SELECT amount_cents FROM candidate_checkouts WHERE prompt_id = $1`, ref).Scan(&amount))
	require.EqualValues(t, 9700, amount)

	code, body, raw := e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "managed", body["plan"])
	require.Equal(t, "active", body["status"])
	require.Equal(t, true, body["renews"])
}

// Starter to Managed never charges twice: no second checkout while Starter
// is paid for, even with its renewal cancelled; Managed once it has ended.
func TestSubscriptionLifecycle_StarterToManaged(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_moves_up"
	cand, starterSub, _ := e.subscribe(sub)
	managed := map[string]string{"plan_id": "managed"}

	refused := func() {
		t.Helper()
		code, _, raw := e.call(http.MethodPost, "/billing/checkout", sub, managed)
		require.Equal(t, http.StatusConflict, code, raw)
		require.Contains(t, raw, "already_subscribed")
		require.Len(t, e.bill.starts, 1)
	}
	refused()
	code, _, raw := e.call(http.MethodPost, "/billing/cancel", sub, map[string]string{"reason": "switching"})
	require.Equal(t, http.StatusOK, code, raw)
	refused()

	// The paid month ends in billing; the reconciler mirrors it.
	e.bill.set(func(f *billingFake) {
		s := f.subs[starterSub]
		s.State, s.CurrentPeriodEnd = billing.BillingStateCancelled, time.Now().UTC().Add(-time.Minute)
		f.subs[starterSub] = s
	})
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionCancelled, e.row(cand.ID).Subscription)

	moved, managedSub, _ := e.subscribeTo(sub, "managed")
	require.Equal(t, "managed", moved.PlanID)
	require.Equal(t, managedSub, moved.BillingSubscriptionID)
	require.Equal(t, 1, e.cancelsOf(starterSub))
}

// A buyer opens one plan, goes back and pays for the other: only the one
// they paid for is granted and charged for, however late the first page is
// paid. An already paid first plan refuses the second.
func TestSubscriptionLifecycle_ChangesPlanBeforePaying(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		age                 time.Duration
		expired             bool
	}{
		{"Starter then Managed", "starter", "managed", 0, false},
		{"Managed then Starter", "managed", "starter", 0, false},
		{"Starter hours ago, then Managed", "starter", "managed", 5 * time.Hour, false},
		{"Starter whose session expired, then Managed", "starter", "managed", 5 * time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSubsEnv(t)
			const sub = "prof_undecided"
			code, body, raw := e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": tc.first})
			require.Equal(t, http.StatusOK, code, raw)
			firstRef := body["prompt_id"].(string)
			firstSub := e.bill.sessionOf[firstRef]
			_, err := e.db.ExecContext(e.ctx, `UPDATE candidate_checkouts SET created_at = now() - make_interval(secs => $2),
				status = CASE WHEN $3 THEN 'failed' ELSE status END WHERE prompt_id = $1`, firstRef, tc.age.Seconds(), tc.expired)
			require.NoError(t, err)

			cand, secondSub, _ := e.subscribeTo(sub, tc.second)
			require.Equal(t, tc.second, cand.PlanID)
			require.Equal(t, 1, e.cancelsOf(firstSub), "the first checkout was closed")
			require.Equal(t, billing.BillingStateCancelled, e.bill.subs[firstSub].State)

			// The first page is paid after all: nothing changes.
			e.bill.set(func(f *billingFake) { f.paid[firstRef] = true })
			e.gw.set(firstRef, billing.StatusResult{Status: billing.StatusPaid})
			_, err = e.rec.Run(e.ctx)
			require.NoError(t, err)
			row := e.row(cand.ID)
			require.Equal(t, tc.second, row.PlanID)
			require.Equal(t, secondSub, row.BillingSubscriptionID)
			require.Zero(t, e.cancelsOf(secondSub))
			require.Equal(t, billing.OutcomeRefundDue, e.outcome(firstRef), "handled, not retried")
		})
	}

	// The closed request is approved before anything else was paid: the
	// payer is refunded and can still buy.
	t.Run("Closed request approved late, nothing else paid", func(t *testing.T) {
		e := newSubsEnv(t)
		const sub = "prof_late_approval"
		buy := func(plan string) string {
			code, body, raw := e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": plan})
			require.Equal(t, http.StatusOK, code, raw)
			return body["prompt_id"].(string)
		}
		first := buy("starter")
		second := buy("managed")
		e.bill.set(func(f *billingFake) { f.paid[first] = true })
		e.gw.set(first, billing.StatusResult{Status: billing.StatusPaid})
		code, _, raw := e.call(http.MethodGet, "/billing/checkout/status?prompt_id="+first, sub, nil)
		require.Equal(t, http.StatusOK, code, raw)
		_, err := e.rec.Run(e.ctx)
		require.NoError(t, err)
		require.Equal(t, billing.OutcomeRefundDue, e.outcome(first))
		require.Equal(t, second, buy("managed"), "not blocked: the open checkout is offered again")
	})

	t.Run("Starter already paid", func(t *testing.T) {
		e := newSubsEnv(t)
		const sub = "prof_paid_first"
		code, body, raw := e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
		require.Equal(t, http.StatusOK, code, raw)
		e.bill.set(func(f *billingFake) { f.paid[body["prompt_id"].(string)] = true })
		code, _, raw = e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "managed"})
		require.Equal(t, http.StatusConflict, code, raw)
		require.Contains(t, raw, "payment_in_progress")
		require.Len(t, e.bill.starts, 1)
		require.Empty(t, e.bill.cancels)
	})
}

func TestSubscriptionLifecycle_ReconcilerReadsBillingWhenEventsAreLost(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_sync"
	cand, billingSub, _ := e.subscribe(sub)

	// Billing renewed the subscription but the billed event never arrived.
	renewed := time.Now().UTC().AddDate(0, 2, 0).Truncate(time.Second)
	e.bill.set(func(f *billingFake) {
		s := f.subs[billingSub]
		s.CurrentPeriodEnd = renewed
		f.subs[billingSub] = s
	})
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.SubscriptionsSynced)
	require.True(t, renewed.Equal(*e.row(cand.ID).CurrentPeriodEnd))

	// Billing cancelled and expired it; the cancelled event was lost.
	e.bill.set(func(f *billingFake) {
		s := f.subs[billingSub]
		s.State, s.CurrentPeriodEnd = billing.BillingStateCancelled, time.Now().UTC().Add(-time.Minute)
		f.subs[billingSub] = s
	})
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionCancelled, e.row(cand.ID).Subscription)
}

func TestSubscriptionLifecycle_FullRefundEndsPeriodOnceAndNeverRenews(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_refund"
	cand, billingSub, ref := e.subscribe(sub)

	// Partial refund: recorded only.
	e.bill.set(func(f *billingFake) {
		f.refunds[ref] = billing.RefundStatus{State: billing.RefundPartial, Amount: "3.00"}
	})
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.RefundsPartial)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)
	var state, amount string
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT refund_state, refunded_amount FROM candidate_checkouts WHERE prompt_id=$1`, ref).
		Scan(&state, &amount))
	require.Equal(t, "partial", state)
	require.Equal(t, "3.00", amount)

	// Full refund seen by the watch: recorded only; billing's
	// subscription.refunded event owns a subscription payment's period.
	e.bill.set(func(f *billingFake) {
		f.refunds[ref] = billing.RefundStatus{State: billing.RefundFull, Amount: "10.00"}
	})
	res, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Zero(t, res.RefundsApplied)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)
	require.Empty(t, e.bill.cancels)

	// The event: free plan now, renewal cancelled in billing.
	var invoice string
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT billing_invoice_id FROM candidate_checkouts WHERE prompt_id=$1`, ref).
		Scan(&invoice))
	refunded := billing.LifecycleEvent{Event: billing.LifecycleRefunded, SubscriptionID: billingSub, ExternalEntityID: cand.ID,
		ExternalEntityType: billing.ExternalEntityTypeSeeker, InvoiceID: invoice,
		Data: map[string]any{"period_start": time.Now().UTC().Format(time.RFC3339),
			"period_end": e.row(cand.ID).BillingPeriodEnd.UTC().Format(time.RFC3339), "refund_state": "full",
			"refunded_amount": "10.00", "currency": "USD"}}
	e.deliver(refunded)
	row := e.row(cand.ID)
	require.Equal(t, domain.SubscriptionFree, row.Subscription)
	require.Empty(t, row.PlanID)
	require.False(t, row.CurrentPeriodEnd.After(time.Now()))
	require.Equal(t, []int{1, 3}, e.caps(sub))
	require.Equal(t, []string{billingSub}, e.bill.cancels)
	e.deliver(refunded)
	require.Equal(t, domain.SubscriptionFree, e.row(cand.ID).Subscription, "a redelivery applies nothing")

	// Replays: further sweeps, a late billed event and the sync never
	// re-grant it or cancel twice.
	res, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Zero(t, res.RefundsApplied)
	e.deliver(billing.LifecycleEvent{Event: billing.LifecycleBilled, SubscriptionID: billingSub, ExternalEntityID: cand.ID,
		ExternalEntityType: billing.ExternalEntityTypeSeeker, InvoiceID: "inv_signup_" + billingSub, State: "ACTIVE",
		Data: map[string]any{"currentPeriodEnd": time.Now().AddDate(0, 1, 0).UTC().Format(time.RFC3339)}})
	e.deliver(billing.LifecycleEvent{Event: billing.LifecycleBilled, SubscriptionID: billingSub, ExternalEntityID: cand.ID,
		ExternalEntityType: billing.ExternalEntityTypeSeeker, InvoiceID: "inv_other", State: "ACTIVE",
		Data: map[string]any{"currentPeriodEnd": time.Now().AddDate(0, 1, 0).UTC().Format(time.RFC3339)}})
	require.Equal(t, domain.SubscriptionFree, e.row(cand.ID).Subscription)
	for _, c := range e.bill.cancels {
		require.Equal(t, billingSub, c, "only the refunded subscription is cancelled")
	}
}

func TestSubscriptionLifecycle_ConcurrentRefundSweepsApplyOnce(t *testing.T) {
	e := newSubsEnv(t)
	cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_refund_race")
	require.NoError(t, err)
	_, err = e.repo.ActivateSubscription(e.ctx, cand.ID, "chk_race_pass", "starter")
	require.NoError(t, err)
	e.exec(`INSERT INTO candidate_checkouts (prompt_id, candidate_id, plan_id, status, paid_at, activated_at)
	        VALUES ('chk_race_pass', $1, 'starter', 'paid', now(), now())`, cand.ID)
	var wg sync.WaitGroup
	applied := make(chan bool, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := e.repo.ApplyFullRefund(e.ctx, "chk_race_pass")
			require.NoError(t, err)
			applied <- out.Applied
		}()
	}
	wg.Wait()
	close(applied)
	n := 0
	for a := range applied {
		if a {
			n++
		}
	}
	require.Equal(t, 1, n)
	require.Equal(t, domain.SubscriptionFree, e.row(cand.ID).Subscription)
}

func TestSubscriptionLifecycle_PassHoldersKeepTheirPass(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_pass_holder"
	cand, err := e.repo.EnsureByProfileID(e.ctx, sub)
	require.NoError(t, err)
	_, err = e.repo.ActivateSubscription(e.ctx, cand.ID, "chk_old_pass", "starter")
	require.NoError(t, err)
	e.exec(`INSERT INTO candidate_checkouts (prompt_id, candidate_id, plan_id, status, paid_at, activated_at)
	        VALUES ('chk_old_pass', $1, 'starter', 'paid', now(), now())`, cand.ID)

	code, body, raw := e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "pass", body["kind"])
	require.Equal(t, false, body["renews"])

	// The pass is not migrated by a reconcile, and cancel only stops reminders.
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)
	code, _, raw = e.call(http.MethodPost, "/billing/cancel", sub, map[string]string{})
	require.Equal(t, http.StatusOK, code, raw)
	require.Empty(t, e.bill.cancels)
	require.True(t, e.row(cand.ID).CancelAtPeriodEnd)

	// A full refund of the pass ends it now.
	e.bill.set(func(f *billingFake) {
		f.refunds["chk_old_pass"] = billing.RefundStatus{State: billing.RefundFull}
	})
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.RefundsApplied)
	require.Equal(t, domain.SubscriptionFree, e.row(cand.ID).Subscription)
	require.Empty(t, e.bill.cancels, "a pass has no billing subscription to cancel")
}

// deferRefund subscribes profile sub, reports its signup refunded in full
// at checkout and runs the watch: the refund is recorded and left to
// billing's subscription.refunded event.
func (e *subsEnv) deferRefund(sub string) (*domain.CandidateProfile, string, string) {
	e.t.Helper()
	cand, billingSub, ref := e.subscribe(sub)
	e.bill.set(func(f *billingFake) {
		f.refunds[ref] = billing.RefundStatus{State: billing.RefundFull, Amount: "10.00"}
	})
	_, err := e.rec.Run(e.ctx)
	require.NoError(e.t, err)
	require.Equal(e.t, domain.SubscriptionPaid, e.row(cand.ID).Subscription, "deferred to the event")
	return cand, billingSub, ref
}

func (e *subsEnv) outcome(ref string) string {
	e.t.Helper()
	var out string
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT activation_outcome FROM candidate_checkouts WHERE prompt_id = $1`, ref).Scan(&out))
	return out
}

func (e *subsEnv) cancelsOf(sub string) int {
	e.bill.mu.Lock()
	defer e.bill.mu.Unlock()
	n := 0
	for _, c := range e.bill.cancels {
		if c == sub {
			n++
		}
	}
	return n
}

// When billing's subscription.refunded never arrives, the reconciler
// applies the recorded refund itself after the grace window: once, through
// the event's own path, with the subscription cancelled; a late event is
// then a no-op.
func TestSubscriptionLifecycle_MissedRefundEventFallsBackAfterGrace(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_refund_missed"
	cand, billingSub, ref := e.deferRefund(sub)

	// Within the grace window: untouched.
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Zero(t, res.RefundEventsMissed)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)
	require.Zero(t, e.cancelsOf(billingSub))

	// Past it: applied once, renewal cancelled.
	e.exec(`UPDATE candidate_checkouts SET refund_checked_at = now() - interval '53 hours' WHERE prompt_id = $1`, ref)
	res, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.RefundEventsMissed)
	require.Equal(t, 1, res.RefundsApplied)
	row := e.row(cand.ID)
	require.Equal(t, domain.SubscriptionFree, row.Subscription)
	require.False(t, row.CurrentPeriodEnd.After(time.Now()))
	require.Equal(t, []int{1, 3}, e.caps(sub))
	require.Equal(t, 1, e.cancelsOf(billingSub))

	res, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Zero(t, res.RefundEventsMissed)
	require.Equal(t, 1, e.cancelsOf(billingSub), "the cancel is recorded done")

	// The event arriving late changes nothing (its cancel is a no-op for billing).
	var invoice string
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT billing_invoice_id FROM candidate_checkouts WHERE prompt_id=$1`, ref).
		Scan(&invoice))
	e.deliver(billing.LifecycleEvent{Event: billing.LifecycleRefunded, SubscriptionID: billingSub, ExternalEntityID: cand.ID,
		ExternalEntityType: billing.ExternalEntityTypeSeeker, InvoiceID: invoice,
		Data: map[string]any{"period_end": time.Now().AddDate(0, 1, 0).UTC().Format(time.RFC3339), "refund_state": "full"}})
	require.Equal(t, domain.SubscriptionFree, e.row(cand.ID).Subscription)
	var applied int
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`SELECT count(*) FROM billing_lifecycle_receipts WHERE key = $1`,
		billing.ReceiptKey(billing.LifecycleRefunded, billingSub, invoice)).Scan(&applied))
	require.Equal(t, 1, applied, "one per-invoice receipt: the fallback's")
}

// The fallback keeps a later renewal: the refunded signup's period is the
// first billing period end after it was paid.
func TestSubscriptionLifecycle_MissedSignupRefundAfterRenewalKeepsIt(t *testing.T) {
	e := newSubsEnv(t)
	cand, billingSub, ref := e.deferRefund("prof_refund_missed_renewed")
	// Billing renewed it a month on; the paid period moved with it.
	renewed := e.row(cand.ID).BillingPeriodEnd.AddDate(0, 1, 0)
	e.bill.set(func(f *billingFake) {
		s := f.subs[billingSub]
		s.CurrentPeriodEnd = renewed
		f.subs[billingSub] = s
	})
	e.deliver(billing.LifecycleEvent{Event: billing.LifecycleBilled, SubscriptionID: billingSub, ExternalEntityID: cand.ID,
		ExternalEntityType: billing.ExternalEntityTypeSeeker, InvoiceID: "inv_renewal_1", State: "ACTIVE",
		Data: map[string]any{"currentPeriodEnd": renewed.Format(time.RFC3339)}})
	e.exec(`UPDATE candidate_checkouts SET refund_checked_at = now() - interval '53 hours' WHERE prompt_id = $1`, ref)

	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.RefundEventsMissed)
	row := e.row(cand.ID)
	require.Equal(t, domain.SubscriptionPaid, row.Subscription, "the renewed month was not refunded")
	require.True(t, renewed.Equal(*row.CurrentPeriodEnd))
	require.Equal(t, 1, e.cancelsOf(billingSub), "it still never renews again")
}

// Billing answering NotFound to the cancel of a refunded subscription
// leaves nothing to retry, from the event and from the reconciler.
func TestSubscriptionLifecycle_RefundCancelNotFoundIsDone(t *testing.T) {
	e := newSubsEnv(t)
	cand, billingSub, ref := e.deferRefund("prof_refund_cancel_gone")
	e.bill.set(func(f *billingFake) { f.cancelErr = connect.NewError(connect.CodeNotFound, "no such subscription") })
	var invoice string
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT billing_invoice_id FROM candidate_checkouts WHERE prompt_id=$1`, ref).
		Scan(&invoice))
	e.deliver(billing.LifecycleEvent{Event: billing.LifecycleRefunded, SubscriptionID: billingSub, ExternalEntityID: cand.ID,
		ExternalEntityType: billing.ExternalEntityTypeSeeker, InvoiceID: invoice,
		Data: map[string]any{"period_end": e.row(cand.ID).BillingPeriodEnd.UTC().Format(time.RFC3339), "refund_state": "full"}})
	require.Equal(t, domain.SubscriptionFree, e.row(cand.ID).Subscription)
	require.Equal(t, 1, e.cancelsOf(billingSub))

	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Zero(t, res.Errors)
	require.Equal(t, 2, e.cancelsOf(billingSub), "the retry pass asks once")
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 2, e.cancelsOf(billingSub), "then it is done")
}
