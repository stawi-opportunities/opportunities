package fx

import (
	"strconv"
	"strings"
)

// symbols are the currency signs people know their own currency by. A sign
// several currencies share ("$", "kr") is left out or told apart ("CA$");
// any other currency is written with its code ("KES 1,430").
var symbols = map[string]string{
	"EUR": "€", "GBP": "£", "JPY": "¥", "CNY": "CN¥", "INR": "₹", "BRL": "R$", "KRW": "₩", "PHP": "₱", "VND": "₫",
	"ILS": "₪", "TRY": "₺", "UAH": "₴", "PLN": "PLN ", "CAD": "CA$", "AUD": "A$", "NZD": "NZ$", "SGD": "S$",
	"HKD": "HK$", "MXN": "MX$", "TWD": "NT$", "ZAR": "R",
}

// About is roughly what usdCents is in country's own currency ("€10",
// "₹1,010"), for a price that is charged in US dollars: never the amount of
// a charge. "" when the country is unknown, uses the US dollar, or its rate
// is too old or missing.
func (t Table) About(country string, usdCents int64) string {
	q, ok := t.Rate(CurrencyOf(country))
	if !ok {
		return ""
	}
	amount := roughly(q.Hundredths(usdCents))
	if amount == "" {
		return ""
	}
	sign, ok := symbols[q.Currency]
	if !ok {
		sign = q.Currency + " "
	}
	return sign + amount
}

// roughly renders hundredths of a unit to about three digits: "0.42",
// "3.4", "103", "1,780", "178,000".
func roughly(hundredths int64) string {
	round := func(n, step int64) int64 { return (n + step/2) / step * step }
	switch {
	case hundredths <= 0:
		return ""
	case hundredths < 100:
		return "0." + pad2(hundredths)
	case hundredths < 995:
		tenths := round(hundredths, 10) / 10
		return strings.TrimSuffix(strconv.FormatInt(tenths/10, 10)+"."+strconv.FormatInt(tenths%10, 10), ".0")
	}
	units, step := round(hundredths, 100)/100, int64(1)
	for units/step >= 1000 {
		step *= 10
	}
	return thousands(round(units, step))
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
