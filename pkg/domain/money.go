package domain

import (
	"regexp"
	"strconv"
	"strings"
)

// moneyNumberRe finds the first amount in a pay text: digits with optional
// grouping (commas, dots, spaces, apostrophes) and a multiplier ("15,000",
// "Ksh 15,000/=", "15k", "1.5m", "2 million", "KES 20 000 per month").
const moneyNumber = `(\d{1,3}(?:[ ,.']\d{3})+(?:[.,]\d{1,2})?|\d+(?:[.,]\d+)?)\s*(k|m|mn|million|bn|billion)?\b`

var moneyNumberRe = regexp.MustCompile(`(?i)` + moneyNumber)

// rangeTailRe is the second figure of a range right after the first
// ("80-120k", "50 to 70K"), whose multiplier applies to both.
var rangeTailRe = regexp.MustCompile(`(?i)^\s*(?:-|–|—|to)\s*` + moneyNumber)

// ParseAmount reads the first amount in a pay text as boards and local
// classifieds write it: "15,000", "Ksh. 15,000/=", "KES 20 000 per month",
// "15k", "1,250.50", "15,000 - 20,000" and "80-120k" (the first figure). It
// reports false when the text holds no figure. Comma groups of three digits
// are thousands; a lone comma before one or two digits is a decimal comma
// ("1,5").
func ParseAmount(s string) (float64, bool) {
	loc := moneyNumberRe.FindStringSubmatchIndex(s)
	if loc == nil {
		return 0, false
	}
	f, ok := amount(s[loc[2]:loc[3]])
	if !ok {
		return 0, false
	}
	unit := ""
	if loc[4] >= 0 {
		unit = s[loc[4]:loc[5]]
	} else if t := rangeTailRe.FindStringSubmatch(s[loc[1]:]); t != nil && t[2] != "" {
		// "80-120k": the closing figure's multiplier, when the opening
		// figure is the smaller one.
		if hi, ok := amount(t[1]); ok && f <= hi {
			unit = t[2]
		}
	}
	return f * multiplier(unit), true
}

func amount(num string) (float64, bool) {
	num = normaliseSeparators(strings.NewReplacer(" ", "", "'", "").Replace(num))
	f, err := strconv.ParseFloat(num, 64)
	return f, err == nil
}

func multiplier(unit string) float64 {
	switch strings.ToLower(unit) {
	case "k":
		return 1_000
	case "m", "mn", "million":
		return 1_000_000
	case "bn", "billion":
		return 1_000_000_000
	}
	return 1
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

// notCurrencies are three-letter words pay texts put where a currency goes
// that name none ("Shs" is the shilling of three countries).
var notCurrencies = map[string]bool{"SHS": true, "SH": true, "TBD": true, "TBC": true, "NIL": true, "N/A": true, "NA": true}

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
	if notCurrencies[key] {
		return ""
	}
	if len(key) == 3 && strings.IndexFunc(key, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0 {
		return key
	}
	return ""
}
