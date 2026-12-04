//go:build integration

package service_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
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
	require.Equal(t, "Pay by card in USD (US$2)", alts[0].Label)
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
		require.Equal(t, "US$2", body["display"])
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

// TestCardAlternative_NotWhereCardInUSDIsNotOffered: Nigeria pays NGN by
// mobile money or card and is not offered USD, so no alternative is linked
// and a hand-back ref resolves to card_not_offered.
func TestCardAlternative_NotWhereCardInUSDIsNotOffered(t *testing.T) {
	e := newLocalEnv(t)
	cand, err := e.repo.EnsureByProfileID(e.ctx, "prof_ng")
	require.NoError(t, err)
	_, err = e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET bio = $2 WHERE id = $1`,
		cand.ID, strings.Repeat("Experienced farm manager and cook. ", 4))
	require.NoError(t, err)

	code, body, raw := e.call(http.MethodPost, "/me/tools/ats-report", cand.ID, "NG", nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Empty(t, e.sessions.last().Alternatives)
	code, body, raw = e.call(http.MethodGet, "/billing/checkout/alternative?ref="+url.QueryEscape(body["prompt_id"].(string)),
		cand.ID, "NG", nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Equal(t, "card_not_offered", body["title"])
}

// TestCardAlternative_SubscriptionCheckoutResolvesToItsPlan: a KES Starter
// subscription asks billing to link card in USD by plan (billing's session
// ref is not known yet); the dashboard resolves the plan, or the session
// ref checkout hands back, to "start Starter by card in USD" for the payer's
// own checkout only.
func TestCardAlternative_SubscriptionCheckoutResolvesToItsPlan(t *testing.T) {
	e := newLocalEnv(t)
	code, body, raw := e.call(http.MethodPost, "/billing/checkout", "prof_sub", "KE", map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	ref := body["prompt_id"].(string)
	alts := e.bill.starts[0].Alternatives
	require.Len(t, alts, 1)
	require.Equal(t, "Pay by card in USD (US$10)", alts[0].Label)
	require.Equal(t, "https://stawicv.test/dashboard/?checkout_alternative=card&checkout_plan=starter", alts[0].URL)

	for _, q := range []string{"ref=" + url.QueryEscape(ref), "plan=starter"} {
		code, body, raw = e.call(http.MethodGet, "/billing/checkout/alternative?"+q, "prof_sub", "KE", nil)
		require.Equal(t, http.StatusOK, code, raw)
		require.Equal(t, "plan", body["product"])
		require.Equal(t, "starter", body["plan_id"])
		require.Equal(t, "US$10", body["display"])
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
