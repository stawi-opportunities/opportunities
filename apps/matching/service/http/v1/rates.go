package v1

import (
	"encoding/json"
	"net/http"

	"github.com/stawi-opportunities/opportunities/pkg/fx"
)

// RatesHandler serves GET /billing/rates: the usable exchange rates, for the
// ATS service to price job posts from the same table. Public information, no
// caller data.
func RatesHandler(rates fx.Rates) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(fx.QuotesResponse{Quotes: rates.Table(r.Context()).Quotes()})
	}
}
