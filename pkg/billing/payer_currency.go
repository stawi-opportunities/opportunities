package billing

import (
	"fmt"
	"slices"
	"strings"
)

// The currency of a new checkout follows the payment method the payer can
// actually use, fewest clicks first: a payer with a phone in a country where
// mobile money collects in the local currency gets the local price (mobile
// money, their number prefilled); everyone else gets the USD price, which
// the hosted checkout collects by card. A local price that only mobile money
// collects is never offered to a payer mobile money cannot charge (an
// email-only payer, or a country our mobile money rail does not serve right
// now): that session would offer them no way to pay.
//
// The hosted checkout routes the payment by the same rule, from the same
// source (pawaPay's live /capability): service-payment apps/checkout
// business.DecideDirect sends the mobile money prompt at once to a profile
// phone the rail serves in the session currency, and otherwise opens the
// card processor's page (USD). Should the two ever disagree (each caches
// the capability for a few minutes), a local-currency session whose phone
// mobile money cannot charge falls back to the checkout page, which offers
// the other ways to pay: never a dead end.

// methodMobileMoney is the hosted checkout's mobile money method key.
const methodMobileMoney = "mobile_money"

// MobileMoneyLocality is one country where mobile money collects right now:
// its ISO 3166-1 alpha-2 code, E.164 calling prefix (digits, no "+") and the
// currencies it collects there. It mirrors the payment service's live
// collection capability (service-payment pkg/collection.Locality).
type MobileMoneyLocality struct {
	Country    string   `json:"country"`
	Prefix     string   `json:"prefix"`
	Currencies []string `json:"currencies"`
}

// PayerReach is what decides which payment methods can charge the payer.
type PayerReach struct {
	Market
	// Phones are the MSISDNs on the payer's profile (checkout prefills and
	// charges only those).
	Phones []string
	// Anonymous is a visitor whose profile is unknown (the public price
	// list): they may have a phone, so only the country decides.
	Anonymous bool
}

// PriceAsk is what the payer asked to pay in.
type PriceAsk struct {
	// Currency is the currency they chose, "" for none.
	Currency string
	// Preferred is the currency saved on their profile, used when they
	// chose none.
	Preferred string
	// RateID is the rate of the local amount they were shown, "" when they
	// were shown none.
	RateID string
}

// PriceChoice is the price a new checkout charges and why.
type PriceChoice struct {
	Price
	// Preferred is true when the price is in the payer's preferred
	// currency because they named none (the preference was applied).
	Preferred bool
}

// ChoosePayerPrice is the price of plan for a payer in country, always one a
// method can collect from them:
//   - the currency they chose, which must be their country's or USD
//     (ErrCurrencyNotOffered otherwise); else their preferred one when it is
//     either; else their country's;
//   - USD by card when the local currency cannot be charged now (no usable
//     rate, mobile money not collecting there, or no phone it can charge).
//
// The local amount is worked out at the rate the payer was shown while that
// rate is honoured (fx.HonourWindow), else at the current one. When they
// were shown a local amount and any other price results, the error is
// ErrPriceChanged and the choice holds the new price to show them.
func ChoosePayerPrice(plan Plan, country string, ask PriceAsk, payer PayerReach) (PriceChoice, error) {
	requested, preferred := strings.TrimSpace(ask.Currency), strings.TrimSpace(ask.Preferred)
	local := LocalCurrency(country)
	choice := PriceChoice{Price: usdPrice(plan)}
	currency := local
	switch {
	case requested != "":
		currency = normCurrency(requested)
		if currency != CurrencyUSD && currency != local {
			return PriceChoice{}, fmt.Errorf("%w: %s in %s", ErrCurrencyNotOffered, plan.ID, currency)
		}
		if currency == CurrencyUSD {
			return choice, nil // asked for by name: no local amount is in question
		}
	case preferred != "" && (normCurrency(preferred) == CurrencyUSD || normCurrency(preferred) == local):
		currency = normCurrency(preferred)
		choice.Preferred = true
	}
	if currency != "" && currency != CurrencyUSD {
		p, ok := payer.localPrice(plan, country, ask.RateID)
		if ok {
			choice.Price = p
		} else {
			choice.Preferred = false
		}
	}
	if ask.RateID != "" && choice.Rate.RateID != ask.RateID {
		return choice, ErrPriceChanged
	}
	return choice, nil
}

// localPrice is plan's price in the local currency when mobile money can
// collect it from this payer now.
func (p PayerReach) localPrice(plan Plan, country, rateID string) (Price, bool) {
	rate, ok := p.chargeRate(country)
	if !ok || !mobileMoneyServes(p, country, rate.Currency) {
		return Price{}, false
	}
	if shown, ok := p.Rates.Shown(rate.Currency, rateID); ok {
		rate = ChargeRate(shown)
	}
	return localPrice(plan, rate)
}

// mobileMoneyServes reports whether mobile money can charge the payer in
// currency in country.
func mobileMoneyServes(payer PayerReach, country, currency string) bool {
	country = strings.TrimSpace(country)
	if !payer.Anonymous && len(payer.Phones) == 0 {
		return false
	}
	for _, loc := range payer.MobileMoney {
		if !containsFold(loc.Currencies, currency) {
			continue
		}
		// A locality without a country (one the rail names only by its
		// calling prefix) serves the numbers with that prefix.
		locCountry := strings.TrimSpace(loc.Country)
		if payer.Anonymous {
			if strings.EqualFold(locCountry, country) {
				return true
			}
			continue
		}
		if locCountry != "" && !strings.EqualFold(locCountry, country) {
			continue
		}
		prefix := digitsOf(loc.Prefix)
		if locCountry == "" && prefix == "" {
			continue
		}
		for _, ph := range payer.Phones {
			if n := digitsOf(ph); n != "" && (prefix == "" || strings.HasPrefix(n, prefix)) {
				return true
			}
		}
	}
	return false
}

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(v string) bool { return strings.EqualFold(strings.TrimSpace(v), s) })
}

// digitsOf is an MSISDN's digits without an international "00" prefix
// ("+256 700 000000" and "00256700000000" read 256700000000).
func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return strings.TrimPrefix(b.String(), "00")
}
