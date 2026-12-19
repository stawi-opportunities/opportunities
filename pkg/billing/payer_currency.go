package billing

import (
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
	// Phones are the MSISDNs on the payer's profile (checkout prefills and
	// charges only those).
	Phones []string
	// Anonymous is a visitor whose profile is unknown (the public price
	// list): they may have a phone, so only the country decides.
	Anonymous bool
	// MobileMoney is where mobile money collects right now; empty when
	// unknown or unavailable (then no local price that needs it is chosen).
	MobileMoney []MobileMoneyLocality
}

// ChoosePayerPrice is ChoosePrice limited to prices a method can collect
// from this payer:
//   - an explicitly requested currency must be offered
//     (ErrCurrencyNotOffered otherwise); when no method can collect it from
//     the payer, the USD price (card) is charged instead;
//   - else the preferred currency, when offered and collectable;
//   - else the country's default when collectable, else USD.
func ChoosePayerPrice(plan Plan, country, requested, preferred string, payer PayerReach) (PriceChoice, error) {
	country = strings.ToUpper(strings.TrimSpace(country))
	if strings.TrimSpace(requested) != "" {
		p, err := PriceIn(plan, country, requested)
		if err != nil {
			return PriceChoice{}, err
		}
		if !collectable(p, country, payer) {
			return PriceChoice{Price: usdPrice(plan)}, nil
		}
		return PriceChoice{Price: p}, nil
	}
	if strings.TrimSpace(preferred) != "" {
		if p, err := PriceIn(plan, country, preferred); err == nil && collectable(p, country, payer) {
			return PriceChoice{Price: p, Preferred: true}, nil
		}
	}
	p, err := PriceIn(plan, country, "")
	if err != nil {
		return PriceChoice{}, err
	}
	if !collectable(p, country, payer) {
		return PriceChoice{Price: usdPrice(plan)}, nil
	}
	return PriceChoice{Price: p}, nil
}

// collectable reports whether a session for p offers the payer a method:
// USD and a local card collect from anyone; mobile money only from a payer
// with a phone (or a visitor who may have one) where it collects p's
// currency for the payer's country, matching the number's prefix.
func collectable(p Price, country string, payer PayerReach) bool {
	if p.Currency == CurrencyUSD {
		return true
	}
	l, ok := localityOfCurrency(p.Currency)
	if !ok {
		return true // not a locality price: the catalog's own methods
	}
	if slices.Contains(l.advertised(p.Methods), methodCard) {
		return true
	}
	if !slices.Contains(p.Methods, methodMobileMoney) {
		return false
	}
	return mobileMoneyServes(payer, country, p.Currency)
}

// mobileMoneyServes reports whether mobile money can charge the payer in
// currency in country.
func mobileMoneyServes(payer PayerReach, country, currency string) bool {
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
