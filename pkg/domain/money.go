package domain

import (
	"regexp"
	"strconv"
	"strings"
)

// moneyNumber is one figure as pay texts write it: digits with optional
// grouping (commas, dots, spaces, apostrophes) and a multiplier ("15,000",
// "15k", "1.5m", "2 million", "20 000").
const moneyNumber = `(\d{1,3}(?:[ ,.']\d{3})+(?:[.,]\d{1,2})?|\d+(?:[.,]\d+)?)\s*(k|m|mn|million|bn|billion)?\b`

var moneyNumberRe = regexp.MustCompile(`(?i)` + moneyNumber)

// rangeTailRe is the second figure of a range right after the first
// ("80-120k", "50 to 70K"), whose multiplier applies to both.
// The second figure may repeat the currency ("$2,000 - $3,000"); "and"
// joins a range only after "between" ("between 20,000 and 30,000").
var rangeTailRe = regexp.MustCompile(`(?i)^\s*(-|–|—|to|and)\s*(?:kes|kshs?\.?|ugx|tzs|tshs?|ushs?|shs?\.?|rwf|frw|etb|usd|us\$|eur|gbp|ngn|\$|€|£|₦)?\s*` + moneyNumber)

// betweenRe ends the text before a range written "between X and Y".
var betweenRe = regexp.MustCompile(`(?i)\bbetween\s*(?:kes|kshs?\.?|ugx|tzs|usd|us\$|\$|€|£)?\s*$`)

var (
	// phoneRe finds phone numbers, which ads put beside the pay: a local
	// number (0 then 8+ more digits, grouped or not) or an international
	// one (+ or a 25x country code, 12+ digits).
	phoneRe = regexp.MustCompile(`\+\d[\d\s-]{7,}\d|\b0\d(?:[\s-]?\d){7,}\b|\b25\d(?:[\s-]?\d){9,}\b`)
	// numberChainRe is a code of hyphenated numbers: "8-4-4" (Kenya's
	// school system), dates "12-05-2026".
	numberChainRe = regexp.MustCompile(`\d+(?:\s?[-/]\s?\d+){2,}`)
	// durationTailRe: the figure counts time, not money ("3 years", "6
	// months contract", "40 hrs").
	durationTailRe = regexp.MustCompile(`(?i)^\s*\+?\s*(?:years?|yrs?|months?|mos?|weeks?|wks?|days?|hours?|hrs?|miaka|mwaka|miezi|mwezi|siku)\b`)
	// currencyRe names a currency, beside a figure.
	currencyRe = regexp.MustCompile(`(?i)(?:\b(?:kes|kshs?|shs?|tshs?|tzs|ushs?|ugx|rwf|frw|etb|birr|usd|us\$|eur|gbp|ngn|zar|ghs|ksh\.)|[$€£₦]|/=)`)
	// payCueRe says the text around a figure is about pay.
	payCueRe  = regexp.MustCompile(`(?i)\b(?:salary|salaries|mshahara|pay|paid|wages?|stipend|allowance|remuneration|compensation|gross|net|monthly|per\s+(?:month|day|week|hour|annum|year)|kwa\s+(?:mwezi|siku|wiki)|p\.?m)\b`)
	lettersRe = regexp.MustCompile(`\pL`)
)

// payWindow is how far (bytes) before or after a figure a currency or pay
// word must be for the figure to read as pay in running text.
const payWindow = 30

// ParsePayRange reads the first pay figure, or range of figures, in a pay
// text as boards and local classifieds write it: "15,000", "Ksh. 15,000/=",
// "KES 20 000 per month", "15k", "1,250.50", "15,000 - 20,000",
// "80-120k" (both ends 1,000s). lo == hi for a single figure.
//
// A bare figure ("15000") is pay. In running text a figure is pay only
// next to a currency or a pay word ("salary", "mshahara", "per month"),
// and never when it is a phone number ("0722 123456", "+254…"), a year
// ("2025"), a duration ("3-5 years"), a code ("8-4-4"), or an unformatted
// 7+ digit run without a currency beside it. ok is false when no figure is
// pay: a wrong figure is worse than none, since the catalogue keeps the
// highest pay a listing has shown.
func ParsePayRange(s string) (lo, hi float64, ok bool) {
	text := phoneRe.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat(" ", len(m)) })
	chains := numberChainRe.FindAllStringIndex(text, -1)
	inChain := func(at int) bool {
		for _, c := range chains {
			if at >= c[0] && at < c[1] {
				return true
			}
		}
		return false
	}
	prose := lettersRe.MatchString(currencyRe.ReplaceAllString(payCueRe.ReplaceAllString(text, ""), ""))
	for _, loc := range moneyNumberRe.FindAllStringSubmatchIndex(text, -1) {
		numStart, numEnd, end := loc[2], loc[3], loc[1]
		raw := text[numStart:numEnd]
		if inChain(numStart) {
			continue
		}
		f, fok := amount(raw)
		if !fok {
			continue
		}
		unit := ""
		if loc[4] >= 0 {
			unit = text[loc[4]:loc[5]]
		}
		top, topUnit := f, unit
		if t := rangeTailRe.FindStringSubmatchIndex(text[end:]); t != nil &&
			(!strings.EqualFold(text[end+t[2]:end+t[3]], "and") || betweenRe.MatchString(text[:numStart])) {
			if h, hok := amount(text[end+t[4] : end+t[5]]); hok {
				if t[6] >= 0 {
					topUnit = text[end+t[6] : end+t[7]]
				}
				// "80-120k": the closing multiplier applies to the
				// opening figure when that has none and is smaller.
				if unit == "" && topUnit != "" && f <= h {
					unit = topUnit
				}
				top = h
				end += t[1]
			}
		}
		if durationTailRe.MatchString(text[end:]) {
			continue
		}
		if prose && !payContext(text, numStart, end, raw, unit) {
			continue
		}
		lo, hi = f*multiplier(unit), top*multiplier(topUnit)
		if hi < lo {
			hi = lo
		}
		return lo, hi, true
	}
	return 0, 0, false
}

// payContext reports whether the figure at text[start:end] (raw digits,
// unit its multiplier) reads as pay in running text.
func payContext(text string, start, end int, raw, unit string) bool {
	near := func(re *regexp.Regexp, width int) bool {
		from, to := max(0, start-width), min(len(text), end+width)
		return re.MatchString(text[from:to])
	}
	currency := near(currencyRe, 8)
	plain := !strings.ContainsAny(raw, " ,.'")
	if plain && unit == "" {
		if len(raw) == 4 && (strings.HasPrefix(raw, "19") || strings.HasPrefix(raw, "20")) && !currency {
			return false // a year
		}
		if len(raw) >= 7 && !currency {
			return false // an id, a reference, an unspaced number
		}
	}
	return currency || unit != "" || near(payCueRe, payWindow) || near(currencyRe, payWindow)
}

// ParseAmount is the lower end of the first pay figure or range in s (see
// ParsePayRange): the value for a minimum-pay field.
func ParseAmount(s string) (float64, bool) {
	lo, _, ok := ParsePayRange(s)
	return lo, ok
}

// ParseMaxAmount is the upper end of the first pay figure or range in s:
// the value for a maximum-pay field ("KES 15,000 - 20,000" → 20,000).
func ParseMaxAmount(s string) (float64, bool) {
	_, hi, ok := ParsePayRange(s)
	return hi, ok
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

// shillingByCountry resolves "Shs"/"Sh", the shilling of several
// countries, by the listing's country.
var shillingByCountry = map[string]string{"KE": "KES", "UG": "UGX", "TZ": "TZS", "SO": "SOS"}

// NormalizeCurrencyIn is NormalizeCurrency with the listing's country
// (ISO alpha-2) resolving a bare shilling ("Shs 15,000" in Kampala is UGX).
func NormalizeCurrencyIn(s, country string) string {
	key := strings.ToUpper(strings.NewReplacer(".", "", " ", "", "/=", "").Replace(strings.TrimSpace(s)))
	if key == "SHS" || key == "SH" {
		return shillingByCountry[strings.ToUpper(strings.TrimSpace(country))]
	}
	return NormalizeCurrency(s)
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
	if notCurrencies[key] {
		return ""
	}
	if len(key) == 3 && strings.IndexFunc(key, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0 {
		return key
	}
	return ""
}
