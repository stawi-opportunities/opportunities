//go:build integration

package service_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// hostedSessions stands in for checkout's internal session API.
type hostedSessions struct {
	mu       sync.Mutex
	sessions []billing.CreateHostedSessionRequest
	done     map[string]bool
}

func (h *hostedSessions) CreateSession(_ context.Context, req billing.CreateHostedSessionRequest) (billing.CreateHostedSessionResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sessions = append(h.sessions, req)
	return billing.CreateHostedSessionResult{Ref: "sess_" + req.OrderRef, PageURL: "https://pay.test/c/sess_" + req.OrderRef}, nil
}

func (h *hostedSessions) GetSession(_ context.Context, ref string) (billing.HostedSessionStatus, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := "pending"
	if h.done[ref] {
		st = "completed"
	}
	return billing.HostedSessionStatus{Ref: ref, Status: st, OrderRef: ref}, nil
}

func (h *hostedSessions) last() billing.CreateHostedSessionRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions[len(h.sessions)-1]
}

type localEnv struct {
	t        *testing.T
	ctx      context.Context
	db       *sql.DB
	repo     *repository.CandidateRepository
	bill     *billingFake
	sessions *hostedSessions
	act      *billing.Activator
	rec      *billing.Reconciler
	store    *billing.Store
	mux      *http.ServeMux
	gw       billing.Gateway
	subs     *billing.SubscriptionCheckout
	invoices *invoiceCollector
	starter  *startRecorder

	mu sync.Mutex
	// phoneNumbers are on every seeker's profile (a Kenyan number unless a
	// test changes it): mobile money can charge them in KES.
	phoneNumbers []string
}

// newLocalEnv wires checkout (hosted sessions + billing subscriptions), the
// CV report checkout, /billing/plans and activation with receipts the way
// cmd/main.go does, over a migrated database, with Starter published in USD.
func newLocalEnv(t *testing.T) *localEnv {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(_ context.Context, _ bool) *gorm.DB { return g }
	repo := repository.NewCandidateRepository(dbFn)
	store := billing.NewStore(db)
	bindings := billing.NewBindingStore(dbFn)
	require.NoError(t, bindings.ReplaceCurrent(ctx, "USD", []billing.PlanBinding{{BillingPlanID: "bp_usd", PlanCode: "starter",
		CatalogID: billing.SeekerCatalogID, CatalogVersionID: "cv_usd", SpecHash: "h1", AmountCents: 1100, Currency: "USD"}}))

	e := &localEnv{t: t, ctx: ctx, db: db, repo: repo, bill: newBillingFake(), sessions: &hostedSessions{done: map[string]bool{}},
		phoneNumbers: []string{"+254700000001"}, starter: &startRecorder{}}
	gw := billing.NewPaymentGatewayWithCheckout(nil, e.sessions, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.test", Partition: billing.Partition{TenantID: "ten_cv", PartitionID: "part_cv"},
	})
	e.act = billing.NewActivator(store, repo).WithSubscriptions(e.bill, e.bill, repo)
	e.store = store
	e.rec = billing.NewReconciler(store, gw, e.act, 100)
	subs := billing.NewSubscriptionCheckout(e.bill, bindings, "https://stawicv.test").WithPending(store)
	e.invoices = &invoiceCollector{bill: e.bill}
	subs.WithMonths(billing.NewPaymentGatewayWithCheckout(nil, e.sessions, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.test", Invoices: e.invoices}), e.invoices, e.sessions)
	e.gw, e.subs = gw, subs
	auth := httpmw.NewCandidateAuth(nil)
	e.mux = http.NewServeMux()
	e.mux.Handle("GET /billing/plans", httpv1.PlansHandler(httpv1.PlansDeps{Phones: e.phones(), Markets: marketsOf(kenyaMobileMoney)}))
	e.mux.Handle("POST /billing/checkout", auth(httpv1.CheckoutHandler(httpv1.CheckoutDeps{
		Gateway: gw, Store: store, Candidates: repo, Subscriptions: subs, Phones: e.phones(), Markets: marketsOf(kenyaMobileMoney),
		Starter: e.starter, CheckoutPublicBaseURL: "https://pay.test"})))
	e.mux.Handle("POST /me/tools/ats-report", auth(httpv1.ATSReportCheckoutHandler(httpv1.ATSReportDeps{
		DB: db, Gateway: gw, Store: store, Phones: e.phones(), Markets: marketsOf(kenyaMobileMoney),
		Starter: e.starter, CheckoutPublicBaseURL: "https://pay.test"})))
	e.mux.Handle("GET /billing/checkout/alternative", auth(httpv1.CardAlternativeHandler(httpv1.BillingLifecycleDeps{
		Candidates: repo, Store: store})))
	return e
}

// kenyaMobileMoney is a mobile money rail that collects KES in Kenya.
var kenyaMobileMoney = billing.StaticMobileMoney{{Country: "KE", Prefix: "254", Currencies: []string{"KES"}}}

// marketsOf charges mobile money where mm collects, at the rates of
// billingtest (KES 130.23 a dollar).
func marketsOf(mm billing.MobileMoneyCapability) billing.Markets {
	return billing.Markets{Rates: billingtest.Rates(), MobileMoney: mm}
}

// payerPhones answers every profile with the env's phone numbers.
type payerPhones struct{ e *localEnv }

func (p payerPhones) PayerPhones(context.Context, string) []string {
	p.e.mu.Lock()
	defer p.e.mu.Unlock()
	return p.e.phoneNumbers
}

func (e *localEnv) phones() httpv1.PayerPhones { return payerPhones{e} }

// setPhones sets the phone numbers every seeker's profile holds.
func (e *localEnv) setPhones(numbers ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.phoneNumbers = numbers
}

func (e *localEnv) call(method, path, sub, country string, body any) (int, map[string]any, string) {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(e.t, json.NewEncoder(&buf).Encode(body))
	}
	r := httptest.NewRequest(method, path, &buf)
	r.Header.Set("X-Candidate-ID", sub)
	r.Header.Set("CF-IPCountry", country)
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

func (e *localEnv) ledger(prompt string) (int64, string, string) {
	e.t.Helper()
	var amount int64
	var currency, country string
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT amount_cents, currency, country FROM candidate_checkouts WHERE prompt_id = $1`, prompt).
		Scan(&amount, &currency, &country))
	return amount, currency, country
}

// A Kenyan seeker sees and is charged KES 1,433 for a month of Starter by
// mobile money: one invoice, the ledger records the KES amount with its rate
// and US dollar price, and the month is granted once however often activation
// fires. Card in USD opens a USD, card-only subscription; Nigeria, where
// mobile money does not collect here, is charged by card in USD.
func TestLocalPricing_SubscriptionInTheSeekersCurrency(t *testing.T) {
	e := newLocalEnv(t)

	code, plans, raw := e.call(http.MethodGet, "/billing/plans", "", "KE", nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "KES", plans["currency"])
	starter := plans["plans"].([]any)[0].(map[string]any)
	require.Equal(t, "starter", starter["id"])
	require.Equal(t, "KES 1,433", starter["price"].(map[string]any)["display"])
	require.Len(t, starter["prices"], 2, "KES, then card in USD")
	require.Equal(t, "US$11", starter["prices"].([]any)[1].(map[string]any)["display"])

	code, body, raw := e.call(http.MethodPost, "/billing/checkout", "prof_ke", "KE", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	ref := body["prompt_id"].(string)
	require.Equal(t, "KES", body["currency"])
	require.InDelta(t, 143300, body["amount_minor"], 0)
	amount, currency, country := e.ledger(ref)
	require.Equal(t, int64(143300), amount)
	require.Equal(t, "KES", currency)
	require.Equal(t, "KE", country)
	require.Empty(t, e.bill.starts, "a month, not a subscription that renews at a fixed price")
	require.Equal(t, []string{"mobile_money"}, e.invoices.last().Methods)
	row, err := e.store.GetByPromptID(e.ctx, ref)
	require.NoError(t, err)
	require.Equal(t, billing.KindInvoice, row.Kind)
	require.Equal(t, int64(1100), row.USDCents)
	require.Equal(t, billingtest.RateID, row.RateID)
	require.Equal(t, int64(130_230_000), row.RateMicros)
	session := row.BillingSessionRef

	// Paid on the hosted page; webhook, status poll and reconciler all fire.
	e.bill.set(func(f *billingFake) { f.paid[session] = true })
	for range 3 {
		require.NoError(t, e.act.Activate(e.ctx, ref, billing.StatusPaid, "", ""))
	}
	cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_ke")
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPaid, cand.Subscription)
	require.Equal(t, "starter", cand.PlanID)
	require.NotNil(t, cand.CurrentPeriodEnd)
	require.WithinDuration(t, time.Now().AddDate(0, 1, 0), *cand.CurrentPeriodEnd, 48*time.Hour, "one month, once")

	// Card in USD instead.
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", "prof_ke_card", "KE",
		map[string]string{"plan_id": "starter", "currency": "USD"})
	require.Equal(t, http.StatusOK, code, raw)
	amount, currency, _ = e.ledger(body["prompt_id"].(string))
	require.Equal(t, int64(1100), amount)
	require.Equal(t, "USD", currency)
	require.Equal(t, "bp_usd", e.bill.starts[0].PlanID)
	require.Equal(t, "USD", e.bill.starts[0].Currency)
	require.Equal(t, []string{"card"}, e.bill.starts[0].Methods)

	// A seeker who opens a KES checkout and then switches to card in USD has
	// one open checkout: the KES month's invoice is voided in billing and
	// its ledger row failed.
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", "prof_switch", "KE", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	kesRef := body["prompt_id"].(string)
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", "prof_switch", "KE",
		map[string]string{"plan_id": "starter", "currency": "USD"})
	require.Equal(t, http.StatusOK, code, raw)
	require.NotEqual(t, kesRef, body["prompt_id"])
	require.Len(t, e.invoices.voided(), 1, "the KES month is voided")
	stale, err := e.store.GetByPromptID(e.ctx, kesRef)
	require.NoError(t, err)
	require.Equal(t, billing.StatusFailed, stale.Status)
	var open int
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM candidate_checkouts c JOIN candidate_profiles p
	  ON p.id = c.candidate_id WHERE p.profile_id = 'prof_switch' AND c.status = 'pending'`).Scan(&open))
	require.Equal(t, 1, open)

	// Paid on the KES page but not yet confirmed: switching to USD starts
	// nothing (409) and the paid KES month is kept.
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", "prof_paid", "KE", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	paidRow, err := e.store.GetByPromptID(e.ctx, body["prompt_id"].(string))
	require.NoError(t, err)
	e.bill.set(func(f *billingFake) { f.paid[paidRow.BillingSessionRef] = true })
	code, _, raw = e.call(http.MethodPost, "/billing/checkout", "prof_paid", "KE",
		map[string]string{"plan_id": "starter", "currency": "USD"})
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "payment_in_progress")
	require.Len(t, e.invoices.voided(), 1, "the paid month is not voided")

	// A currency the country is not offered is refused before anything is
	// started.
	code, _, raw = e.call(http.MethodPost, "/billing/checkout", "prof_ng", "NG",
		map[string]string{"plan_id": "starter", "currency": "KES"})
	require.Equal(t, http.StatusBadRequest, code, raw)
	require.Contains(t, raw, "currency_not_offered")
	require.Len(t, e.bill.starts, 2)
	// Nigeria: card in USD, never an NGN page with no way to pay.
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", "prof_ng", "NG", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "USD", body["currency"])
	require.Equal(t, "bp_usd", e.bill.starts[2].PlanID)
	var n int
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM candidate_checkouts`).Scan(&n))
	require.Equal(t, 6, n)
}

// The CV report is a one-time hosted checkout in the local currency (KES
// 912 on mobile money, in the product partition)
// or by card in USD; the paid one is activated once with the charged amount on its ledger row.
func TestLocalPricing_OneTimeReportInLocalCurrency(t *testing.T) {
	e := newLocalEnv(t)
	cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_rep")
	require.NoError(t, err)
	_, err = e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET bio = $2 WHERE id = $1`,
		cand.ID, strings.Repeat("Experienced farm manager and cook. ", 4))
	require.NoError(t, err)

	code, body, raw := e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "KE", nil)
	require.Equal(t, http.StatusOK, code, raw)
	ref := body["prompt_id"].(string)
	require.Equal(t, "KES 912", body["display"])
	s := e.sessions.last()
	require.Equal(t, "912.00", s.Amount)
	require.Equal(t, "KES", s.Currency)
	require.Equal(t, []string{"mobile_money"}, s.Methods)
	require.Equal(t, "ten_cv", s.TenantID)
	require.Equal(t, "part_cv", s.PartitionID)
	require.Empty(t, e.starter.refs, "a mobile money checkout stays on the checkout page")
	amount, currency, _ := e.ledger(ref)
	require.Equal(t, int64(91200), amount)
	require.Equal(t, "KES", currency)

	code, body, raw = e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "KE", map[string]string{"currency": "USD"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "US$7", body["display"])
	require.Equal(t, []string{"card"}, e.sessions.last().Methods)
	require.Equal(t, []string{"sess_" + e.sessions.last().OrderRef}, e.starter.refs,
		"a card-only checkout is started on the buyer's tap")
	amount, currency, _ = e.ledger(body["prompt_id"].(string))
	require.Equal(t, int64(700), amount)
	require.Equal(t, "USD", currency)

	// Nigeria: mobile money does not collect here, so card in USD.
	code, body, raw = e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "NG", nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "US$7", body["display"])
	require.Equal(t, []string{"card"}, e.sessions.last().Methods)
	require.Len(t, e.starter.refs, 2, "the Nigeria card-only checkout is started too")
	amount, currency, _ = e.ledger(body["prompt_id"].(string))
	require.Equal(t, int64(700), amount)
	require.Equal(t, "USD", currency)

	code, _, raw = e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "ZA", map[string]string{"currency": "ZAR"})
	require.Equal(t, http.StatusBadRequest, code, raw)

	// The KES session is paid: the reconciler activates it, twice is once.
	e.sessions.mu.Lock()
	e.sessions.done[ref] = true
	e.sessions.mu.Unlock()
	for range 2 {
		_, err = e.rec.Run(e.ctx)
		require.NoError(t, err)
	}
	require.NoError(t, e.act.Activate(e.ctx, ref, billing.StatusPaid, "", ""))
	row, err := e.store.GetByPromptID(e.ctx, ref)
	require.NoError(t, err)
	require.Equal(t, billing.StatusPaid, row.Status)
	require.NotNil(t, row.ActivatedAt)
	require.Equal(t, int64(91200), row.AmountCents)
	require.Equal(t, "KES", row.Currency)
}

// The checkout currency is one a method can collect from the seeker, over
// the real ledger: with no mobile money in Kenya a Kenyan with a phone gets
// the USD card subscription, so does an email-only seeker even where mobile
// money collects, and an explicit KES request that no method would collect
// becomes USD too. Nothing is started in KES.
func TestLocalPricing_CurrencyFollowsTheMethodThatCanCharge(t *testing.T) {
	e := newLocalEnv(t)
	gw, subs := e.gw, e.subs
	noKenya := billing.StaticMobileMoney{{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}}}
	auth := httpmw.NewCandidateAuth(nil)
	e.mux = http.NewServeMux()
	e.mux.Handle("GET /billing/plans", httpv1.PlansHandler(httpv1.PlansDeps{Phones: e.phones(), Markets: marketsOf(noKenya)}))
	e.mux.Handle("POST /billing/checkout", auth(httpv1.CheckoutHandler(httpv1.CheckoutDeps{
		Gateway: gw, Store: e.store, Candidates: e.repo, Subscriptions: subs, Phones: e.phones(), Markets: marketsOf(noKenya)})))

	code, plans, raw := e.call(http.MethodGet, "/billing/plans", "", "KE", nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "USD", plans["currency"], "the page shows what checkout charges")

	for i, tc := range []struct {
		name, profile string
		body          map[string]string
	}{
		{"Kenyan with a phone", "prof_ke_phone", map[string]string{"plan_id": "starter"}},
		{"Kenyan asking for KES", "prof_ke_kes", map[string]string{"plan_id": "starter", "currency": "KES"}},
	} {
		code, body, raw := e.call(http.MethodPost, "/billing/checkout", tc.profile, "KE", tc.body)
		require.Equal(t, http.StatusOK, code, "%s: %s", tc.name, raw)
		require.Equal(t, "USD", body["currency"], tc.name)
		amount, currency, _ := e.ledger(body["prompt_id"].(string))
		require.Equal(t, int64(1100), amount, tc.name)
		require.Equal(t, "USD", currency, tc.name)
		require.Equal(t, "bp_usd", e.bill.starts[i].PlanID, tc.name)
		require.Equal(t, []string{"card"}, e.bill.starts[i].Methods, tc.name)
	}

	// Mobile money in Kenya, but the seeker has only an email: card in USD.
	e.setPhones()
	e.mux.Handle("POST /billing/checkout/mm", auth(httpv1.CheckoutHandler(httpv1.CheckoutDeps{
		Gateway: gw, Store: e.store, Candidates: e.repo, Subscriptions: subs, Phones: e.phones(), Markets: marketsOf(kenyaMobileMoney)})))
	code, body, raw := e.call(http.MethodPost, "/billing/checkout/mm", "prof_ke_email", "KE", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "USD", body["currency"])
	require.Equal(t, []string{"card"}, e.bill.starts[2].Methods)
}

// startRecorder records the sessions whose payment is started at once.
type startRecorder struct {
	mu   sync.Mutex
	refs []string
}

func (s *startRecorder) StartSession(_ context.Context, ref string) (billing.StartSessionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs = append(s.refs, ref)
	return billing.StartSessionResult{Outcome: billing.StartOutcomePush}, nil
}

// changingRates is a rate table a test changes.
type changingRates struct{ table fx.Table }

func (r *changingRates) Table(context.Context) fx.Table { return r.table }

func (r *changingRates) TableWith(context.Context, string, string) fx.Table { return r.table }

// A month by mobile money, then the next one at another day's rate: each is
// charged exactly what was shown before it, paying early adds the month
// after the one that is running, and the phone is never prompted for an
// amount the seeker has not seen.
func TestLocalPricing_NextMonthAtAnotherRate(t *testing.T) {
	e := newLocalEnv(t)
	now := time.Now()
	rates := &changingRates{table: fx.NewTable([]fx.Quote{{Currency: "KES", RateID: "r1", Micros: 130_230_000, At: now.Add(-time.Hour)}}, now)}
	prompts := &startRecorder{}
	e.mux.Handle("POST /buy", httpmw.NewCandidateAuth(nil)(httpv1.CheckoutHandler(httpv1.CheckoutDeps{
		Gateway: e.gw, Store: e.store, Candidates: e.repo, Subscriptions: e.subs, Phones: e.phones(), Starter: prompts,
		Markets: billing.Markets{Rates: rates, MobileMoney: kenyaMobileMoney}})))
	buy := func(profile, rateID string) (int, map[string]any, string) {
		return e.call(http.MethodPost, "/buy", profile, "KE", map[string]string{"plan_id": "managed", "currency": "KES", "rate_id": rateID})
	}
	pay := func(prompt string) *domain.CandidateProfile {
		row, err := e.store.GetByPromptID(e.ctx, prompt)
		require.NoError(t, err)
		e.bill.set(func(f *billingFake) { f.paid[row.BillingSessionRef] = true })
		require.NoError(t, e.act.Activate(e.ctx, prompt, billing.StatusPaid, "", ""))
		cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_month")
		require.NoError(t, err)
		require.Equal(t, "managed", cand.PlanID, "the team sees the plan as for a card subscriber")
		require.Equal(t, domain.SubscriptionPaid, cand.Subscription)
		return cand
	}

	code, body, raw := buy("prof_unseen", "")
	require.Equal(t, http.StatusOK, code, raw)
	require.Empty(t, prompts.refs, "no amount was shown: the pay page opens first")

	code, body, raw = buy("prof_month", "r1")
	require.Equal(t, http.StatusOK, code, raw)
	require.InDelta(t, 1263200, body["amount_minor"], 0)
	require.Len(t, prompts.refs, 1, "the amount was shown: the prompt goes out from the tap")
	again, againBody, raw := buy("prof_month", "r1")
	require.Equal(t, http.StatusOK, again, raw)
	require.Equal(t, body["prompt_id"], againBody["prompt_id"], "a second tap pays the same checkout")
	pay(body["prompt_id"].(string))

	code, _, raw = buy("prof_month", "r1")
	require.Equal(t, http.StatusConflict, code, "the month has just started: %s", raw)

	// Five days before the end, two days after the rate changed.
	end := now.Add(5 * 24 * time.Hour).UTC().Truncate(time.Second)
	_, err := e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET current_period_end = $1 WHERE profile_id = 'prof_month'`, end)
	require.NoError(t, err)
	replaced := now.Add(-48 * time.Hour)
	rates.table = fx.NewTable([]fx.Quote{
		{Currency: "KES", RateID: "r2", Micros: 140_000_000, At: now.Add(-time.Hour)},
		{Currency: "KES", RateID: "r1", Micros: 130_230_000, At: now.Add(-72 * time.Hour), ReplacedAt: &replaced},
	}, now)
	code, body, raw = buy("prof_month", "r1")
	require.Equal(t, http.StatusConflict, code, raw)
	require.Equal(t, "price_changed", body["title"])
	shown := body["price"].(map[string]any)
	require.Equal(t, "KES 13,580", shown["display"])

	code, body, raw = buy("prof_month", shown["rate_id"].(string))
	require.Equal(t, http.StatusOK, code, raw)
	require.InDelta(t, 1358000, body["amount_minor"], 0)
	cand := pay(body["prompt_id"].(string))
	require.WithinDuration(t, end.AddDate(0, 1, 0), *cand.CurrentPeriodEnd, 72*time.Hour, "added after the running month")
	require.True(t, cand.CurrentPeriodEnd.After(end.AddDate(0, 0, 27)), "no paid day is lost")
}
