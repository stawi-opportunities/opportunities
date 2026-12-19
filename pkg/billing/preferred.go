package billing

// A signed-in payer may keep a preferred currency on their profile
// (pkg/preferences). It only changes which offered price a new checkout
// defaults to; it never widens what the payer's country is offered, and a
// subscription keeps the currency it started in (renewals price from the
// subscription's plan binding, never from a preference).

// OfferedCurrencies lists the currencies a payer in country may prefer, the
// default first: their own where mobile money may collect it, then USD. It
// does not depend on whether mobile money can be charged at this moment.
func OfferedCurrencies(country string) []string {
	if local := LocalCurrency(country); local != "" {
		return []string{local, CurrencyUSD}
	}
	return []string{CurrencyUSD}
}

// CurrencyOffered reports whether a payer in country may prefer currency.
func CurrencyOffered(country, currency string) bool {
	currency = normCurrency(currency)
	return currency == CurrencyUSD || currency == LocalCurrency(country)
}
