package v1

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/fx"
)

type stubRefresher struct{ err error }

func (s stubRefresher) Refresh(context.Context) (fx.Result, error) { return fx.Result{}, s.err }

// A failed pass is a server error, so Trustage tries again, and the rates
// in use are kept.
func TestRatesRefreshHandler(t *testing.T) {
	for _, tc := range []struct {
		err       error
		status    int
		refreshed int
	}{{nil, http.StatusOK, 1}, {errors.New("source down"), http.StatusBadGateway, 0}} {
		n := 0
		rec := httptest.NewRecorder()
		RatesRefreshHandler(stubRefresher{tc.err}, func() { n++ }).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/_admin/billing/rates/refresh", nil))
		require.Equal(t, tc.status, rec.Code)
		require.Equal(t, tc.refreshed, n)
	}
}
