//go:build integration

package service_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// TestCardAlternative_OneOffSessionLinksCardInUSD: a KES CV report session
// carries "Pay by card in USD" for the hosted page, pointing at the
// dashboard with the checkout id; the dashboard resolves it (by our id or
// checkout's session ref) only for the payer's own unpaid checkout.
//
//nolint:funlen // one purchase, every way the ref is resolved
func TestCardAlternative_OneOffSessionLinksCardInUSD(t *testing.T) {
	e := newLocalEnv(t)
	cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_alt")
	require.NoError(t, err)
	_, err = e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET bio = $2 WHERE id = $1`,
		cand.ID, strings.Repeat("Experienced farm manager and cook. ", 4))
	require.NoError(t, err)

	code, body, raw := e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "KE", nil)
	require.Equal(t, http.StatusOK, code, raw)
	ref := body["prompt_id"].(string)
	alts := e.sessions.last().Alternatives
	require.Len(t, alts, 1, "a KES session links card in USD")
	require.Equal(t, "card", alts[0].MethodType)
	require.Equal(t, "Pay by card in USD (US$7)", alts[0].Label)
	u, err := url.Parse(alts[0].URL)
	require.NoError(t, err)
	require.Equal(t, "https://stawicv.test/dashboard/", u.Scheme+"://"+u.Host+u.Path)
	require.Equal(t, "card", u.Query().Get(billing.CardAlternativeParam))
	require.Equal(t, ref, u.Query().Get(billing.CardAlternativeRefParam))

	for _, lookup := range []string{ref, "sess_" + ref} {
		code, body, raw = e.call(http.MethodGet, "/billing/checkout/alternative?ref="+url.QueryEscape(lookup), cand.ID, "KE", nil)
		require.Equal(t, http.StatusOK, code, raw)
		require.Equal(t, "ats_report", body["product"])
		require.Equal(t, "USD", body["currency"])
		require.Equal(t, "US$7", body["display"])
		require.Equal(t, ref, body["prompt_id"])
	}

	other, err := e.repo.EnsureByProfileID(e.ctx, "prof_other")
	require.NoError(t, err)
	code, _, raw = e.call(http.MethodGet, "/billing/checkout/alternative?ref="+url.QueryEscape(ref), other.ID, "KE", nil)
	require.Equal(t, http.StatusNotFound, code, "another payer's checkout is never resolved: %s", raw)

	// Paying by card in USD itself carries no alternative.
	code, _, raw = e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "KE", map[string]string{"currency": "USD"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Empty(t, e.sessions.last().Alternatives)

	// Once paid there is nothing to switch.
	require.NoError(t, e.act.Activate(e.ctx, ref, billing.StatusPaid, "", ""))
	code, body, raw = e.call(http.MethodGet, "/billing/checkout/alternative?ref="+url.QueryEscape(ref), cand.ID, "KE", nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Equal(t, "already_paid", body["title"])
}

// TestCardAlternative_NoneWhenAlreadyCardInUSD: where mobile money does not
// collect (Nigeria until pawaPay lists it), the seeker is charged by card
// in USD at once, so no alternative is linked.
func TestCardAlternative_NoneWhenAlreadyCardInUSD(t *testing.T) {
	e := newLocalEnv(t)
	cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_ng")
	require.NoError(t, err)
	_, err = e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET bio = $2 WHERE id = $1`,
		cand.ID, strings.Repeat("Experienced farm manager and cook. ", 4))
	require.NoError(t, err)

	code, body, raw := e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "NG", nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "US$7", body["display"])
	require.Equal(t, []string{"card"}, e.sessions.last().Methods)
	require.Empty(t, e.sessions.last().Alternatives)
}

// TestCardAlternative_SubscriptionCheckoutResolvesToItsPlan: a month of
// Starter in KES links card in USD by its checkout; the dashboard resolves
// that ref, or the plan, to "start Starter by card in USD" for the payer's
// own checkout only.
func TestCardAlternative_SubscriptionCheckoutResolvesToItsPlan(t *testing.T) {
	e := newLocalEnv(t)
	code, body, raw := e.call(http.MethodPost, "/billing/checkout", "prof_sub", "KE", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	ref := body["prompt_id"].(string)
	alts := e.invoices.last().Alternatives
	require.Len(t, alts, 1)
	require.Equal(t, "Pay by card in USD (US$11)", alts[0].Label)
	require.Equal(t, "https://stawicv.test/dashboard/?checkout_alternative=card&checkout_ref="+ref, alts[0].URL)

	for _, q := range []string{"ref=" + url.QueryEscape(ref), "plan=starter"} {
		code, body, raw = e.call(http.MethodGet, "/billing/checkout/alternative?"+q, "prof_sub", "KE", nil)
		require.Equal(t, http.StatusOK, code, raw)
		require.Equal(t, "plan", body["product"])
		require.Equal(t, "starter", body["plan_id"])
		require.Equal(t, "US$11", body["display"])
	}
	code, _, raw = e.call(http.MethodGet, "/billing/checkout/alternative?plan=starter", "prof_nobody", "KE", nil)
	require.Equal(t, http.StatusNotFound, code, "no checkout of the plan for this payer: %s", raw)

	// A USD subscription carries no alternative.
	code, _, raw = e.call(http.MethodPost, "/billing/checkout", "prof_sub_usd", "KE",
		map[string]string{"plan_id": "starter", "currency": "USD"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Empty(t, e.bill.starts[len(e.bill.starts)-1].Alternatives)
}

// TestCardAlternative_PlanLinkSkipsClosedCheckouts: a plan link resolves the
// payer's open checkout of the plan; failed or replaced checkouts are
// skipped, and a paid one behind them answers already_paid.
func TestCardAlternative_PlanLinkSkipsClosedCheckouts(t *testing.T) {
	e := newLocalEnv(t)
	code, body, raw := e.call(http.MethodPost, "/billing/checkout", "prof_plan", "KE", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	kes := body["prompt_id"].(string)
	// Switching to card in USD replaces (fails) the KES checkout.
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", "prof_plan", "KE",
		map[string]string{"plan_id": "starter", "currency": "USD"})
	require.Equal(t, http.StatusOK, code, raw)
	usd := body["prompt_id"].(string)

	resolve := func() (int, map[string]any, string) {
		return e.call(http.MethodGet, "/billing/checkout/alternative?plan=starter", "prof_plan", "KE", nil)
	}
	code, body, raw = resolve()
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, usd, body["prompt_id"], "the open checkout, not the replaced one")

	setStatus := func(prompt, status string) {
		_, err := e.db.ExecContext(e.ctx, `UPDATE candidate_checkouts SET status = $2 WHERE prompt_id = $1`, prompt, status)
		require.NoError(t, err)
	}
	setStatus(usd, "failed")
	code, _, raw = resolve()
	require.Equal(t, http.StatusNotFound, code, "only closed checkouts: nothing to switch: %s", raw)

	setStatus(kes, "paid")
	code, body, raw = resolve()
	require.Equal(t, http.StatusConflict, code, raw)
	require.Equal(t, "already_paid", body["title"])
}

// invoiceCollector stands in for service-billing's invoice + collection
// calls: each purchase is one invoice and one billing checkout session.
type invoiceCollector struct {
	mu       sync.Mutex
	collects []billing.CollectPaymentRequest
	voids    []string
	// bill, when set, is told which sessions are of voided invoices.
	bill *billingFake
}

func (c *invoiceCollector) CreateInvoice(_ context.Context, in billing.InvoiceRequest) (billing.Invoice, error) {
	return billing.Invoice{ID: "inv_" + in.SourceRef, State: billing.InvoiceStateIssued, TotalMinor: in.AmountMinor}, nil
}

func (c *invoiceCollector) CollectPayment(_ context.Context, in billing.CollectPaymentRequest) (billing.StartSubscriptionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.collects = append(c.collects, in)
	ref := "bsess_" + in.InvoiceID
	return billing.StartSubscriptionResult{PageURL: "https://pay.stawi.test/c/" + ref, SessionRef: ref, InvoiceID: in.InvoiceID}, nil
}

func (c *invoiceCollector) VoidInvoice(_ context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.voids = append(c.voids, id)
	if c.bill != nil {
		c.bill.set(func(f *billingFake) { f.voided["bsess_"+id] = true })
	}
	return nil
}

func (c *invoiceCollector) voided() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.voids...)
}

func (c *invoiceCollector) last() billing.CollectPaymentRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.collects[len(c.collects)-1]
}

// TestCardAlternative_InvoicedPurchaseLinksCardInUSD: a KES CV report
// invoiced in billing hands billing's checkout the same card-in-USD link
// the hosted session carried, and the hand-back resolves by the purchase
// id or by billing's session ref, over the real ledger.
func TestCardAlternative_InvoicedPurchaseLinksCardInUSD(t *testing.T) {
	e := newLocalEnv(t)
	cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_inv_alt")
	require.NoError(t, err)
	_, err = e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET bio = $2 WHERE id = $1`,
		cand.ID, strings.Repeat("Experienced farm manager and cook. ", 4))
	require.NoError(t, err)

	inv := &invoiceCollector{}
	gw := billing.NewPaymentGatewayWithCheckout(nil, e.sessions, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.test", Invoices: inv,
		Partition: billing.Partition{TenantID: "ten_cv", PartitionID: "part_cv"},
	})
	auth := httpmw.NewCandidateAuth(nil)
	e.mux = http.NewServeMux()
	e.mux.Handle("POST /me/tools/ats-report", auth(httpv1.ATSReportCheckoutHandler(httpv1.ATSReportDeps{
		DB: e.db, Gateway: gw, Store: e.store, Phones: e.phones(), Markets: marketsOf(kenyaMobileMoney)})))
	e.mux.Handle("GET /billing/checkout/alternative", auth(httpv1.CardAlternativeHandler(httpv1.BillingLifecycleDeps{
		Candidates: e.repo, Store: e.store})))

	code, body, raw := e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "KE", nil)
	require.Equal(t, http.StatusOK, code, raw)
	ref := body["prompt_id"].(string)
	row, err := e.store.GetByPromptID(e.ctx, ref)
	require.NoError(t, err)
	require.Equal(t, billing.KindInvoice, row.Kind)
	require.Equal(t, "bsess_inv_"+ref, row.BillingSessionRef)

	alts := inv.last().Alternatives
	require.Len(t, alts, 1, "a KES invoice links card in USD on billing's checkout")
	require.Equal(t, "card", alts[0].MethodType)
	require.Equal(t, "Pay by card in USD (US$7)", alts[0].Label)
	u, err := url.Parse(alts[0].URL)
	require.NoError(t, err)
	require.Equal(t, "https://stawicv.test/dashboard/", u.Scheme+"://"+u.Host+u.Path)
	require.Equal(t, ref, u.Query().Get(billing.CardAlternativeRefParam))

	for _, lookup := range []string{ref, row.BillingSessionRef} {
		code, body, raw = e.call(http.MethodGet, "/billing/checkout/alternative?ref="+url.QueryEscape(lookup), cand.ID, "KE", nil)
		require.Equal(t, http.StatusOK, code, "lookup %s: %s", lookup, raw)
		require.Equal(t, "ats_report", body["product"])
		require.Equal(t, "US$7", body["display"])
		require.Equal(t, ref, body["prompt_id"])
	}

	code, _, raw = e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "KE", map[string]string{"currency": "USD"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Empty(t, inv.last().Alternatives, "paying by card in USD itself carries no alternative")
}
