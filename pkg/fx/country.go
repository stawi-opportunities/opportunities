package fx

import (
	"strings"
	"sync"

	"golang.org/x/text/currency"
	"golang.org/x/text/language"
)

// countryOverrides corrects the currency data built into x/text where it is
// behind: countries that adopted the euro, redenominated currencies, and
// countries that use the US dollar beside a nominal currency of their own.
var countryOverrides = map[string]string{
	"BG": "EUR", "HR": "EUR",
	"CW": "XCG", "SX": "XCG",
	"LS": "LSL", "MR": "MRU", "SL": "SLE", "ST": "STN", "VE": "VES",
	"HT": "HTG", "BT": "BTN", "NA": "NAD",
	"PA": USD, "ZW": USD,
}

// CurrencyOf is the currency people in country (ISO 3166-1 alpha-2) use, or
// "" when the country is unknown (the edge sends XX, or T1 for Tor).
func CurrencyOf(country string) string {
	country = strings.ToUpper(strings.TrimSpace(country))
	if len(country) != 2 || country == "XX" {
		return ""
	}
	if c, ok := countryOverrides[country]; ok {
		return c
	}
	region, err := language.ParseRegion(country)
	if err != nil || !region.IsCountry() {
		return ""
	}
	unit, ok := currency.FromRegion(region)
	if !ok {
		return ""
	}
	return unit.String()
}

// known is every currency CurrencyOf can answer: the ones worth storing.
var known = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			if c := CurrencyOf(string([]rune{a, b})); c != "" && c != USD {
				out[c] = true
			}
		}
	}
	return out
})
