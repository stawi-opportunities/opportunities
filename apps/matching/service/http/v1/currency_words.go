package v1

import (
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// currencyForm is one way people write a currency beside its ISO code.
type currencyForm struct {
	// find reports whether the text uses the form next to a figure, and the
	// country it is said to be of ("Ugandan shillings" → UG), "" when none is.
	find func(text string) (country string, found bool)
	// codes are the currencies the form can mean. It means the one of the
	// country it names, else the one of the seeker's job or home country when
	// that is among them, else the first.
	codes []string
	// localOnly forms mean nothing when none of the seeker's countries uses
	// them: "francs" from France are not Swiss.
	localOnly bool
}

// dollarCodes are the currencies called dollars where they are used, besides
// the US dollar. Not Liberia's: pay there is quoted in either.
var dollarCodes = []string{
	"USD", "AUD", "CAD", "NZD", "SGD", "HKD", "TWD", "JMD", "TTD", "BBD", "BSD", "BZD", "BMD", "BND", "FJD", "GYD",
	"KYD", "NAD", "SBD", "SRD", "XCD",
}

var pesoCodes = []string{"MXN", "COP", "ARS", "CLP", "PHP", "DOP", "UYU", "CUP"}

// currencyForms are tried in order: signs with a letter come before the bare
// ones ("R$" is the real).
var currencyForms = []currencyForm{
	{find: sign(`US\$`), codes: []string{"USD"}},
	{find: sign(`R\$`), codes: []string{"BRL"}},
	{find: sign(`CA?\$`), codes: []string{"CAD"}},
	{find: sign(`AU?\$`), codes: []string{"AUD"}},
	{find: sign(`NZ\$`), codes: []string{"NZD"}},
	{find: sign(`SG?\$`), codes: []string{"SGD"}},
	{find: sign(`HK\$`), codes: []string{"HKD"}},
	{find: sign(`NT\$`), codes: []string{"TWD"}},
	{find: sign(`MX\$`), codes: []string{"MXN"}},
	{find: sign(`(?:KSh|KES?H)s?\.?`), codes: []string{"KES"}},
	{find: sign(`USh(?:s\.?|\.)?`), codes: []string{"UGX"}},
	{find: sign(`TSh(?:s\.?|\.)?`), codes: []string{"TZS"}},
	{find: sign(`GH(?:₵|S|C)`), codes: []string{"GHS"}},
	{find: sign(`Rp\.?`), codes: []string{"IDR"}},
	{find: sign(`RM`), codes: []string{"MYR"}},
	{find: sign(`Rs\.?`), codes: []string{"INR", "PKR", "LKR", "NPR", "MUR"}},
	{find: symbol(`\bR\s?\d`), codes: []string{"ZAR"}},
	{find: symbol(`€`), codes: []string{"EUR"}},
	{find: symbol(`£`), codes: []string{"GBP", "EGP"}},
	{find: symbol(`₹`), codes: []string{"INR"}},
	{find: symbol(`₦`), codes: []string{"NGN"}},
	{find: symbol(`₵`), codes: []string{"GHS"}},
	{find: symbol(`₱`), codes: []string{"PHP"}},
	{find: symbol(`₩`), codes: []string{"KRW"}},
	{find: symbol(`₫`), codes: []string{"VND"}},
	{find: symbol(`₺`), codes: []string{"TRY"}},
	{find: symbol(`₴`), codes: []string{"UAH"}},
	{find: symbol(`฿`), codes: []string{"THB"}},
	{find: symbol(`zł`), codes: []string{"PLN"}},
	{find: symbol(`¥`), codes: []string{"JPY", "CNY"}},
	{find: word(`ksh?s?`), codes: []string{"KES"}},
	{find: word(`ushs?`), codes: []string{"UGX"}},
	{find: word(`tshs?`), codes: []string{"TZS"}},
	{find: word(`liberian dollars?`), codes: []string{"LRD"}},
	{find: word(`dollars?|bucks`), codes: dollarCodes},
	{find: word(`d[oó]lar(?:es)?`), codes: []string{"USD"}},
	{find: word(`euros?`), codes: []string{"EUR"}},
	{find: word(`pounds?|quid|sterling`), codes: []string{"GBP", "EGP", "SDG", "SSP", "LBP", "SYP"}},
	{find: word(`shillings?|shilingi|bob|shs?`), codes: []string{"KES", "UGX", "TZS", "SOS"}},
	{find: symbol(`\d\s?/=`), codes: []string{"KES", "UGX", "TZS"}, localOnly: true},
	{find: word(`naira`), codes: []string{"NGN"}},
	{find: word(`cedis?`), codes: []string{"GHS"}},
	{find: word(`rands?`), codes: []string{"ZAR"}},
	{find: word(`rupees?|rs`), codes: []string{"INR", "PKR", "LKR", "NPR", "MUR", "SCR"}},
	{find: word(`rupiah`), codes: []string{"IDR"}},
	{find: word(`ringgit|rm`), codes: []string{"MYR"}},
	{find: word(`taka`), codes: []string{"BDT"}},
	{find: word(`reais`), codes: []string{"BRL"}},
	{find: wordAfter(`real`), codes: []string{"BRL"}},
	{find: word(`pesos?`), codes: pesoCodes},
	{find: word(`(?:f\s?)?cfa(?:\s+francs?)?|francs?\s+cfa`), codes: []string{"XOF", "XAF"}},
	{find: word(`francs?`), codes: []string{"CHF", "RWF", "BIF", "CDF", "XOF", "XAF", "DJF", "GNF", "KMF"}, localOnly: true},
	{find: word(`birr`), codes: []string{"ETB"}},
	{find: word(`kwacha`), codes: []string{"ZMW", "MWK"}},
	{find: word(`dirhams?`), codes: []string{"AED", "MAD"}},
	{find: word(`riyals?`), codes: []string{"SAR", "QAR"}},
	{find: word(`rials?`), codes: []string{"OMR", "YER", "IRR"}},
	{find: word(`dinars?`), codes: []string{"KWD", "BHD", "JOD", "IQD", "TND", "DZD", "LYD", "RSD"}},
	{find: word(`kron(?:a|or|e|er)|kr`), codes: []string{"SEK", "NOK", "DKK", "ISK"}},
	{find: word(`z[lł]ot(?:y|ych|e)`), codes: []string{"PLN"}},
	{find: word(`yen`), codes: []string{"JPY"}},
	{find: word(`yuan|rmb|renminbi`), codes: []string{"CNY"}},
	{find: wordAfter(`won`), codes: []string{"KRW"}},
	{find: word(`baht`), codes: []string{"THB"}},
	{find: word(`lira`), codes: []string{"TRY"}},
	// Last, so that "$30000 pesos" is read by its word.
	{find: symbol(`\$`), codes: slices.Concat(dollarCodes, pesoCodes)},
}

func symbol(re string) func(string) (string, bool) {
	r := regexp.MustCompile(re)
	return func(text string) (string, bool) { return "", r.MatchString(text) }
}

func sign(re string) func(string) (string, bool) {
	return symbol(`(?i)(?:^|[^\pL])` + re + `\s?\d`)
}

// figure ends a pay figure, in digits or words ("thirty thousand").
const figure = `(?:\d|(?:^|[^\pL])(?:hundred|thousand|million|lakh|crore))`

// word finds a currency's name right beside a figure, on either side: "30000
// shillings", "30k a month in Kenya shillings", "euros 2000"; or said to be
// what the pay is in: "paid in euros".
func word(name string) func(string) (string, bool) {
	after := wordAfter(name)
	before := regexp.MustCompile(`(?i)(?:^|[^\pL])((?:\pL+\s+){0,3}?)(?:` + name +
		`)[^\pL\d]{0,3}(?:(?:about|around|approximately|at least|from|between|up to|minimum|over)\s+)?\d`)
	in := regexp.MustCompile(`(?i)(?:^|[^\pL])in\s+((?:\pL+\s+){0,3}?)(?:` + name + `)(?:$|[^\pL])`)
	return func(text string) (string, bool) {
		if country, ok := after(text); ok {
			return country, true
		}
		if m := before.FindStringSubmatch(text); m != nil {
			_, country := splitNationality(strings.Fields(m[1]))
			return country, true
		}
		if m := in.FindStringSubmatch(text); m != nil {
			if between, country := splitNationality(strings.Fields(m[1])); len(between) == 0 {
				return country, true
			}
		}
		return "", false
	}
}

// wordAfter finds a name only after a figure, for names that are ordinary
// words before one ("won", "a real 3000").
func wordAfter(name string) func(string) (string, bool) {
	re := regexp.MustCompile(`(?i)` + figure + `[^\pL\d]*((?:\pL+[^\pL\d]+){0,6}?)(?:` + name + `)(?:$|[^\pL'’]|['’]s)`)
	return func(text string) (string, bool) {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			between, country := splitNationality(wordsRe.FindAllString(m[1], -1))
			if !slices.ContainsFunc(between, func(w string) bool { return !payWords[strings.ToLower(w)] }) {
				return country, true
			}
		}
		return "", false
	}
}

var wordsRe = regexp.MustCompile(`\pL+`)

// payWords may stand between a figure and its currency: "30 thousand a month
// net in euros".
var payWords = setOfWords(`k m mn mil thousand grand million lakh lakhs lac lacs crore crores hundred
	a an per each every hour hourly day daily week weekly month monthly year yearly annum annually
	in of net netto neto gross brutto bruto basic before after tax or more plus minimum min at least`)

func setOfWords(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(s) {
		set[w] = true
	}
	return set
}

// nationalities are what people call the currencies several countries share
// by, beside the country names and the demonyms of countryNameTable.
var nationalities = map[string]string{
	"us": "US", "nz": "NZ", "singaporean": "SG", "jamaican": "JM", "trinidad": "TT", "trinidadian": "TT",
	"bahamian": "BS", "barbadian": "BB", "belizean": "BZ", "bruneian": "BN", "fijian": "FJ", "guyanese": "GY",
	"surinamese": "SR", "taiwanese": "TW", "somali": "SO", "english": "GB", "south sudanese": "SS", "lebanese": "LB",
	"syrian": "SY", "pakistani": "PK", "sri lankan": "LK", "nepali": "NP", "nepalese": "NP", "mauritian": "MU",
	"seychellois": "SC", "mexican": "MX", "colombian": "CO", "argentine": "AR", "argentinian": "AR", "chilean": "CL",
	"philippine": "PH", "filipino": "PH", "dominican": "DO", "uruguayan": "UY", "cuban": "CU", "swiss": "CH",
	"burundian": "BI", "djiboutian": "DJ", "guinean": "GN", "comorian": "KM", "omani": "OM", "yemeni": "YE",
	"iranian": "IR", "kuwaiti": "KW", "bahraini": "BH", "jordanian": "JO", "iraqi": "IQ", "libyan": "LY",
	"serbian": "RS", "swedish": "SE", "norwegian": "NO", "danish": "DK", "icelandic": "IS",
}

// splitNationality takes the country off the end of the words before a
// currency's name: "month in New Zealand" → [month in], "NZ".
func splitNationality(words []string) (rest []string, country string) {
	for i := max(0, len(words)-3); i < len(words); i++ {
		name := strings.ToLower(strings.Join(words[i:], " "))
		if cc := nationalities[name]; cc != "" {
			return words[:i], cc
		}
		if cc := countryNameTable()[name]; cc != "" {
			return words[:i], cc
		}
	}
	return words, ""
}

// currentCurrencies are the ISO codes wages are paid in somewhere today.
var currentCurrencies = sync.OnceValue(func() map[string]bool {
	codes := map[string]bool{"ZWG": true} // beside the US dollar in Zimbabwe
	for _, cc := range locale.ValidCountryCodes() {
		if c := locale.Currency(cc); c != "" {
			codes[c] = true
		}
	}
	return codes
})

// codeRe is an ISO code right before or after a figure: "USD 30000",
// "usd30000", "30k eur".
var codeRe = regexp.MustCompile(`(?i)(?:^|[^\pL])([a-z]{3})\.?\s?\d|\d\s?(?:[km]|thousand|million|lakh)?\+?\s?([a-z]{3})(?:$|[^\pL])`)

// codeWords are ISO codes that in lower case are ordinary words ("800 all in",
// "try 900"), unless they are the seeker's own currency.
var codeWords = []string{"all", "try", "top", "cup", "gel", "bam", "mop", "lak", "sos", "ron", "bob", "mad", "pen", "cop"}

// namedCurrency is the ISO code of the currency text names next to its pay
// figure, in any common form; "" when it names none. near are the currencies
// of the seeker's countries, which settle a name several countries share.
func namedCurrency(text string, near ...string) string {
	for _, m := range codeRe.FindAllStringSubmatch(text, -1) {
		written := m[1] + m[2]
		code := strings.ToUpper(written)
		if !currentCurrencies()[code] {
			continue
		}
		if written != code && slices.Contains(codeWords, strings.ToLower(code)) && !slices.Contains(near, code) {
			continue
		}
		return code
	}
	for _, form := range currencyForms {
		country, ok := form.find(text)
		if !ok {
			continue
		}
		if c := locale.Currency(country); c != "" && slices.Contains(form.codes, c) {
			return c
		}
		for _, c := range near {
			if slices.Contains(form.codes, c) {
				return c
			}
		}
		if form.localOnly {
			return ""
		}
		return form.codes[0]
	}
	return ""
}
