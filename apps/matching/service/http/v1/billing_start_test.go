package v1_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

type countingStarter struct{ refs []string }

func (s *countingStarter) StartSession(_ context.Context, ref string) (billing.StartSessionResult, error) {
	s.refs = append(s.refs, ref)
	return billing.StartSessionResult{Outcome: billing.StartOutcomePush}, nil
}

// Purchases through the gateway (passes, one-time products) open a new
// session per tap, so their payment is never started from Upgrade, even
// when the result looks like a hosted subscription page.
func TestCheckoutHandler_GatewayCheckoutIsNeverStarted(t *testing.T) {
	t.Parallel()
	gw := &stubGateway{createResult: billing.CheckoutResult{
		Status: billing.StatusRedirect, Route: billing.RouteCheckout, Kind: billing.KindSubscription,
		RedirectURL: "https://pay.test/c/sess1",
	}}
	starter := &countingStarter{}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{
		Gateway: gw, Starter: starter, CheckoutPublicBaseURL: "https://pay.test",
	}))
	rec := httptest.NewRecorder()
	req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"starter"}`)
	req.Header.Set("CF-IPCountry", "US")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Empty(t, starter.refs)
}
