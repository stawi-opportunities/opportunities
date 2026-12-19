package v1

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// RatesRefresher runs one refresh of the exchange rates. *fx.Refresher
// implements it.
type RatesRefresher interface {
	Refresh(ctx context.Context) (fx.Result, error)
}

// RatesRefreshHandler serves POST /_admin/billing/rates/refresh, fired daily
// by Trustage: one synchronous pass. A failed pass answers 502 so Trustage
// retries; the last good rates stay in use meanwhile. refreshed (optional)
// is called after a good one.
func RatesRefreshHandler(r RatesRefresher, refreshed func()) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		res, err := r.Refresh(req.Context())
		if err != nil {
			util.Log(req.Context()).WithError(err).Error("_admin/billing/rates/refresh: exchange rates not refreshed; the last good ones stay in use")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "rates_refresh_failed", "exchange rates were not refreshed")
			return
		}
		if refreshed != nil {
			refreshed()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}
}
