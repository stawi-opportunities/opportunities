package billing

import (
	"strconv"
	"strings"
)

// CurrencyUSD is the catalog currency and the charge currency outside the
// local-price countries.
const CurrencyUSD = "USD"

// localPrice is a country's charge currency and its whole-unit price per
// plan or product. Fincra charges whole units only, and its hosted checkout
// offers mobile money and bank transfer only in the payer's own currency, so
// these countries are charged locally. The prices are fixed (not converted
// at charge time) round equivalents of the USD catalog; changing one is a
// deliberate pricing decision.
type localPrice struct {
	Currency string
	Units    map[PlanID]int64
}

var localPrices = map[string]localPrice{
	"KE": {Currency: "KES", Units: map[PlanID]int64{PlanStarter: 1300, PlanManaged: 26000, ProductATSReport: 260}},
	"NG": {Currency: "NGN", Units: map[PlanID]int64{PlanStarter: 15000, PlanManaged: 300000, ProductATSReport: 3000}},
	"GH": {Currency: "GHS", Units: map[PlanID]int64{PlanStarter: 150, PlanManaged: 3000, ProductATSReport: 30}},
	"UG": {Currency: "UGX", Units: map[PlanID]int64{PlanStarter: 37000, PlanManaged: 740000, ProductATSReport: 7500}},
	"ZA": {Currency: "ZAR", Units: map[PlanID]int64{PlanStarter: 190, PlanManaged: 3700, ProductATSReport: 38}},
}

// Charge is what a checkout asks the payer for.
type Charge struct {
	// Amount is decimal major units ("1300.00", "10.00").
	Amount string
	// Currency is the ISO 4217 code.
	Currency string
}

// ChargeFor prices a plan for the payer's country (ISO 3166-1 alpha-2, e.g.
// the edge's CF-IPCountry). A country with a local price is charged in its
// currency; any other country, or a plan without a local price, in USD.
func ChargeFor(plan Plan, country string) Charge {
	if lp, ok := localPrices[strings.ToUpper(strings.TrimSpace(country))]; ok {
		if units, ok := lp.Units[plan.ID]; ok && units > 0 {
			return Charge{Amount: strconv.FormatInt(units, 10) + ".00", Currency: lp.Currency}
		}
	}
	return Charge{Amount: formatPlanAmount(plan), Currency: CurrencyUSD}
}

// ChargeIn prices a plan in the currency the payer chose: USD (card, where
// Fincra has no local card: KE, GH, UG) or the country's local currency.
// An empty or unknown choice is ChargeFor's default.
func ChargeIn(plan Plan, country, currency string) Charge {
	if strings.EqualFold(strings.TrimSpace(currency), CurrencyUSD) {
		return Charge{Amount: formatPlanAmount(plan), Currency: CurrencyUSD}
	}
	return ChargeFor(plan, country)
}

// ChargeOptions lists what a payer in country may pay a plan in, the
// default first: the local price where there is one, then USD (card).
func ChargeOptions(plan Plan, country string) []Charge {
	local := ChargeFor(plan, country)
	if local.Currency == CurrencyUSD {
		return []Charge{local}
	}
	return []Charge{local, {Amount: formatPlanAmount(plan), Currency: CurrencyUSD}}
}

// LocalCurrencies lists the countries charged locally and their currencies.
func LocalCurrencies() map[string]string {
	out := make(map[string]string, len(localPrices))
	for country, lp := range localPrices {
		out[country] = lp.Currency
	}
	return out
}
