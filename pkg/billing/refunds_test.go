package billing_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// The checkout's refund report (GET /internal/v1/sessions?order_ref=…&
// include=refunds) is read through the gateway.
func TestGetSessionRefund(t *testing.T) {
	t.Parallel()
	answers := map[string]map[string]string{
		"chk_full":    {"ref": "s1", "status": "completed", "refund_state": "full", "refunded_amount": "8.00", "refund_currency": "USD"},
		"chk_partial": {"ref": "s2", "status": "completed", "refund_state": "partial", "refunded_amount": "2.00", "refund_currency": "USD"},
		"chk_none":    {"ref": "s3", "status": "completed"},
		"chk_odd":     {"ref": "s4", "status": "completed", "refund_state": "weird"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/internal/v1/sessions", r.URL.Path)
		require.Equal(t, "refunds", r.URL.Query().Get("include"))
		require.Equal(t, "tok", r.Header.Get("X-Checkout-Internal-Token"))
		a, ok := answers[r.URL.Query().Get("order_ref")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not_found"})
			return
		}
		_ = json.NewEncoder(w).Encode(a)
	}))
	t.Cleanup(srv.Close)

	g := billing.NewPaymentGateway(nil, billing.GatewayOptions{CheckoutServiceURI: srv.URL, CheckoutInternalToken: "tok"})
	rr, ok := g.(billing.RefundReader)
	require.True(t, ok, "the production gateway reports refunds")
	ctx := context.Background()

	full, err := rr.CheckoutRefund(ctx, "chk_full")
	require.NoError(t, err)
	require.Equal(t, billing.RefundStatus{State: billing.RefundFull, Amount: "8.00", Currency: "USD"}, full)
	partial, err := rr.CheckoutRefund(ctx, "chk_partial")
	require.NoError(t, err)
	require.Equal(t, billing.RefundPartial, partial.State)
	none, err := rr.CheckoutRefund(ctx, "chk_none")
	require.NoError(t, err)
	require.Equal(t, billing.RefundNone, none.State)
	_, err = rr.CheckoutRefund(ctx, "chk_odd")
	require.Error(t, err, "an unknown state is not read as no refund")
	_, err = rr.CheckoutRefund(ctx, "chk_missing")
	require.Error(t, err)

	// A gateway without a checkout client cannot report refunds.
	bare := billing.NewPaymentGatewayWithCheckout(nil, &fakeCheckout{}, billing.GatewayOptions{})
	_, err = bare.(billing.RefundReader).CheckoutRefund(ctx, "chk_full")
	require.ErrorIs(t, err, billing.ErrRefundsUnsupported)
}

// A billing subscription checkout is keyed by its session ref, not a chk_*
// order ref: its refund is read at /internal/v1/sessions/{ref}.
func TestGetSessionRefund_BySessionRef(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "refunds", r.URL.Query().Get("include"))
		require.Empty(t, r.URL.Query().Get("order_ref"), "a session ref is not an order ref")
		require.Equal(t, "tok", r.Header.Get("X-Checkout-Internal-Token"))
		switch r.URL.EscapedPath() {
		case "/internal/v1/sessions/sess_sub_1":
			_ = json.NewEncoder(w).Encode(map[string]string{"ref": "sess_sub_1", "refund_state": "FULL",
				"refunded_amount": "10.00", "refund_currency": "USD"})
		case "/internal/v1/sessions/sess%2Fodd":
			_ = json.NewEncoder(w).Encode(map[string]string{"ref": "sess/odd"})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not_found"})
		}
	}))
	t.Cleanup(srv.Close)
	c := billing.NewHTTPCheckoutClient(srv.URL, "tok", "")
	ctx := context.Background()

	got, err := c.GetSessionRefund(ctx, " sess_sub_1 ")
	require.NoError(t, err)
	require.Equal(t, billing.RefundStatus{State: billing.RefundFull, Amount: "10.00", Currency: "USD"}, got)
	got, err = c.GetSessionRefund(ctx, "sess/odd")
	require.NoError(t, err, "the ref is path-escaped")
	require.Equal(t, billing.RefundNone, got.State)
	_, err = c.GetSessionRefund(ctx, "sess_missing")
	require.Error(t, err)
	_, err = c.GetSessionRefund(ctx, "  ")
	require.Error(t, err)
}
