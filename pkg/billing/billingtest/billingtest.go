// Package billingtest holds the exchange rates and mobile money markets
// tests price in.
package billingtest

import (
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
)

// RateID is the id of the rates below.
const RateID = "r-today"

// Quotes are rates seen on 2026-12-19, as if fetched now. At them Starter
// (USD 11) is KES 1,433, NGN 15,324, GHS 131 and UGX 47,770.
func Quotes() []fx.Quote {
	at := time.Now().Add(-time.Hour)
	var out []fx.Quote
	for currency, micros := range map[string]int64{
		"KES": 130_230_000, "NGN": 1_393_090_000, "GHS": 11_902_000, "UGX": 4_342_730_000,
		"EUR": 933_670, "INR": 92_210_000, "BRL": 5_704_900, "JPY": 161_660_000,
	} {
		out = append(out, fx.Quote{Currency: currency, RateID: RateID, Micros: micros, At: at})
	}
	return out
}

// Rates is a Rates of Quotes.
func Rates() fx.Rates { return fx.Fixed(fx.NewTable(Quotes(), time.Now())) }

// MobileMoney collects in the four enabled countries.
func MobileMoney() billing.StaticMobileMoney {
	return billing.StaticMobileMoney{
		{Country: "KE", Prefix: "254", Currencies: []string{"KES"}},
		{Country: "NG", Prefix: "234", Currencies: []string{"NGN"}},
		{Country: "GH", Prefix: "233", Currencies: []string{"GHS"}},
		{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}},
	}
}

// Markets charges mobile money in the enabled countries at Rates.
func Markets() billing.Markets { return billing.Markets{Rates: Rates(), MobileMoney: MobileMoney()} }
