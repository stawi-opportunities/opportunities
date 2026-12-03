package billing

import "strings"

// A signed-in payer may keep a preferred currency on their profile
// (pkg/preferences). It only changes which offered price a new checkout
// defaults to; it never widens what the payer's country is offered, and a
// subscription keeps the currency it started in (renewals price from the
// subscription's plan binding, never from a preference).

// PriceChoice is the price a new checkout charges and why.
type PriceChoice struct {
	Price
	// Preferred is true when the price is in the payer's preferred
	// currency because they named none (the preference was applied).
	Preferred bool
}

// ChoosePrice is the price of plan for a payer in country:
//   - an explicitly requested currency wins and must be offered
//     (ErrCurrencyNotOffered otherwise);
//   - else the payer's preferred currency, when the country is offered it;
//   - else the country's default.
func ChoosePrice(plan Plan, country, requested, preferred string) (PriceChoice, error) {
	if strings.TrimSpace(requested) != "" {
		p, err := PriceIn(plan, country, requested)
		if err != nil {
			return PriceChoice{}, err
		}
		return PriceChoice{Price: p}, nil
	}
	if strings.TrimSpace(preferred) != "" {
		if p, err := PriceIn(plan, country, preferred); err == nil {
			return PriceChoice{Price: p, Preferred: true}, nil
		}
	}
	p, err := PriceIn(plan, country, "")
	if err != nil {
		return PriceChoice{}, err
	}
	return PriceChoice{Price: p}, nil
}

// OfferedCurrencies lists the currencies a payer in country may pay in,
// the default first: the local currency, then USD by card where the
// locality offers it (the prices of the starter plan, which every
// locality prices).
func OfferedCurrencies(country string) []Price {
	plan, ok := PlanByID(PlanStarter)
	if !ok {
		return []Price{{Currency: CurrencyUSD, Methods: CheckoutMethods()}}
	}
	return PriceOptions(plan, country)
}

// CurrencyOffered reports whether a payer in country may pay in currency.
func CurrencyOffered(country, currency string) bool {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	for _, p := range OfferedCurrencies(country) {
		if p.Currency == currency {
			return true
		}
	}
	return false
}
