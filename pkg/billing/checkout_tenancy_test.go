package billing_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// checkoutStub records the body of POST /internal/v1/sessions.
func checkoutStub(t *testing.T, got *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/v1/sessions" {
			http.NotFound(w, r)
			return
		}
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, got))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ref":"sess-1","page_url":"https://pay.example.com/c/sess-1"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHostedCheckoutCarriesPayerTenancy(t *testing.T) {
	tests := []struct {
		name          string
		claims        *security.AuthenticationClaims
		wantTenant    any
		wantPartition any
	}{
		{
			name:          "payer of the opportunities partition",
			claims:        &security.AuthenticationClaims{TenantID: "d7gi6lkpf2t67dlsqre0", PartitionID: "d7gi6lkpf2t67dlsqreg"},
			wantTenant:    "d7gi6lkpf2t67dlsqre0",
			wantPartition: "d7gi6lkpf2t67dlsqreg",
		},
		{name: "no claims sends no tenancy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body map[string]any
			srv := checkoutStub(t, &body)
			gw := billing.NewPaymentGateway(nil, billing.GatewayOptions{
				PublicSiteURL:         "https://stawicv.com",
				CheckoutServiceURI:    srv.URL,
				CheckoutInternalToken: "token",
			})
			plan, ok := billing.PlanByID(billing.PlanStarter)
			require.True(t, ok)
			ctx := context.Background()
			if tt.claims != nil {
				ctx = tt.claims.ClaimsToContext(ctx)
			}

			res, err := gw.CreateCheckout(ctx, billing.CheckoutRequest{CandidateID: "cand-1", ProfileID: "prof-1", Plan: plan})

			require.NoError(t, err)
			assert.Equal(t, billing.StatusRedirect, res.Status)
			assert.Equal(t, tt.wantTenant, body["tenant_id"])
			assert.Equal(t, tt.wantPartition, body["partition_id"])
			assert.Equal(t, "10.00", body["amount"], "no country: USD")
			assert.Equal(t, "USD", body["currency"])
			assert.Contains(t, body["return_url"], "https://stawicv.com/dashboard/?billing=success")
		})
	}
}
