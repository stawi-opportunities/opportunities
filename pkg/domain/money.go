package domain

import (
	"regexp"
	"strconv"
	"strings"
)

// moneyNumberRe finds the first amount in a pay text: digits with optional
// grouping (commas, dots, spaces, apostrophes) and a k/m multiplier
// ("15,000", "Ksh 15,000/=", "15k", "1.5m", "KES 20 000 per month").
var moneyNumberRe = regexp.MustCompile(`(?i)(\d{1,3}(?:[ ,.']\d{3})+(?:[.,]\d{1,2})?|\d+(?:[.,]\d+)?)\s*([km])?\b`)

// ParseAmount reads the first amount in a pay text as boards and local
// classifieds write it: "15,000", "Ksh. 15,000/=", "KES 20 000 per month",
// "15k", "1,250.50", "15,000 - 20,000" (the first figure). It reports false
// when the text holds no figure. Comma groups of three digits are thousands;
// a lone comma before one or two digits is a decimal comma ("1,5").
func ParseAmount(s string) (float64, bool) {
	m := moneyNumberRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	num := strings.NewReplacer(" ", "", "'", "").Replace(m[1])
	num = normaliseSeparators(num)
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0, false
	}
	switch strings.ToLower(m[2]) {
	case "k":
		f *= 1_000
	case "m":
		f *= 1_000_000
	}
	return f, true
}

// normaliseSeparators turns grouped digits into a plain decimal number.
func normaliseSeparators(num string) string {
	comma, dot := strings.LastIndexByte(num, ','), strings.LastIndexByte(num, '.')
	switch {
	case comma >= 0 && dot >= 0:
		// The later separator is the decimal point: "1,250.50", "1.250,50".
		if dot > comma {
			return strings.ReplaceAll(num, ",", "")
		}
		return strings.Replace(strings.ReplaceAll(num, ".", ""), ",", ".", 1)
	case comma >= 0:
		if strings.Count(num, ",") == 1 && len(num)-comma-1 != 3 {
			return strings.Replace(num, ",", ".", 1) // decimal comma
		}
		return strings.ReplaceAll(num, ",", "")
	case strings.Count(num, ".") > 1:
		return strings.ReplaceAll(num, ".", "") // "1.250.000"
	}
	return num
}

// currencyAliases maps how East African (and common) pay texts name a
// currency onto ISO 4217. Keys are upper case with dots and spaces removed.
var currencyAliases = map[string]string{
	"KSH": "KES", "KSHS": "KES", "KSHS/=": "KES", "KES": "KES", "KENYASHILLING": "KES", "KENYASHILLINGS": "KES", "KENYANSHILLING": "KES", "KENYANSHILLINGS": "KES",
	"TSH": "TZS", "TSHS": "TZS", "TZS": "TZS", "TANZANIANSHILLING": "TZS", "TANZANIANSHILLINGS": "TZS",
	"USH": "UGX", "USHS": "UGX", "UGSH": "UGX", "UGX": "UGX", "UGANDANSHILLING": "UGX", "UGANDANSHILLINGS": "UGX",
	"RWF": "RWF", "FRW": "RWF", "RWFRW": "RWF",
	"ETB": "ETB", "BIRR": "ETB", "BR": "ETB",
	"$": "USD", "US$": "USD", "USD": "USD",
	"€": "EUR", "EUR": "EUR",
	"£": "GBP", "GBP": "GBP",
	"₦": "NGN", "NGN": "NGN",
}

// NormalizeCurrency returns the ISO 4217 code of a currency as a listing
// names it ("Ksh", "KShs.", "Tsh", "USh", "Birr", "Frw", "$"), the upper-cased
// text when it is already a three-letter code, and "" otherwise (a code the
// salary filters and JobPosting markup cannot use).
func NormalizeCurrency(s string) string {
	key := strings.ToUpper(strings.NewReplacer(".", "", " ", "").Replace(strings.TrimSpace(s)))
	if key == "" {
		return ""
	}
	if iso, ok := currencyAliases[key]; ok {
		return iso
	}
	if len(key) == 3 && strings.IndexFunc(key, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0 {
		return key
	}
	return ""
}
