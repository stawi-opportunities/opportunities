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

// The session is opened in the payer's tenancy when one is given (checkout
// then offers that partition's methods and receipts the payment there),
// with the amount, currency and methods the price names.
func TestHTTPCheckoutClient_CreateSessionSendsTenancyAndPrice(t *testing.T) {
	t.Parallel()
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/internal/v1/sessions", r.URL.Path)
		require.Equal(t, "tok", r.Header.Get("X-Checkout-Internal-Token"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		bodies = append(bodies, body)
		_ = json.NewEncoder(w).Encode(map[string]string{"ref": "sess_1", "page_url": "https://pay.test/c/sess_1"})
	}))
	t.Cleanup(srv.Close)
	c := billing.NewHTTPCheckoutClient(srv.URL, "tok", "https://stawicv.com/pay/")

	res, err := c.CreateSession(context.Background(), billing.CreateHostedSessionRequest{
		Name: "Stawi CV Starter", Amount: "1429.00", Currency: "KES", OrderRef: "chk_1",
		Methods: []string{"mobile_money"}, TenantID: "ten_cv", PartitionID: "part_cv",
		Alternatives: []billing.HostedAlternative{{MethodType: "card", Label: "Pay by card in USD (US$11)",
			URL: "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_ref=chk_1"}},
	})
	require.NoError(t, err)
	require.Equal(t, "sess_1", res.Ref)
	_, err = c.CreateSession(context.Background(), billing.CreateHostedSessionRequest{
		Name: "Stawi CV Starter", Amount: "11.00", Currency: "USD", OrderRef: "chk_2", Methods: []string{"card"},
	})
	require.NoError(t, err)

	require.Len(t, bodies, 2)
	require.Equal(t, "https://stawicv.com/pay", bodies[0]["public_base_url"])
	require.Equal(t, "https://stawicv.com/pay", bodies[1]["public_base_url"])
	require.Equal(t, "1429.00", bodies[0]["amount"])
	require.Equal(t, "KES", bodies[0]["currency"])
	require.Equal(t, []any{"mobile_money"}, bodies[0]["methods"])
	require.Equal(t, "ten_cv", bodies[0]["tenant_id"])
	require.Equal(t, "part_cv", bodies[0]["partition_id"])
	require.Equal(t, []any{map[string]any{"method_type": "card", "label": "Pay by card in USD (US$11)",
		"url": "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_ref=chk_1"}}, bodies[0]["alternatives"])
	require.NotContains(t, bodies[1], "alternatives")
	require.NotContains(t, bodies[1], "tenant_id", "no tenancy: checkout uses its own")
	require.NotContains(t, bodies[1], "partition_id")
}
