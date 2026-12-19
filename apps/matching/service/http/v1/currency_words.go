package v1

import (
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/currency"
)

// currencyForms are the ways people write a currency beside its ISO code. A
// name several countries use ("pesos", "shillings") means the one of the
// seeker's job or home country when that is among them, else the first.
// Signs with a letter come before the bare ones ("R$" is the real).
var currencyForms = []struct {
	re    *regexp.Regexp
	codes []string
}{
	{sign(`US\$`), []string{"USD"}},
	{sign(`R\$`), []string{"BRL"}},
	{sign(`CA?\$`), []string{"CAD"}},
	{sign(`AU?\$`), []string{"AUD"}},
	{sign(`NZ\$`), []string{"NZD"}},
	{sign(`SG?\$`), []string{"SGD"}},
	{sign(`HK\$`), []string{"HKD"}},
	{sign(`MX\$`), []string{"MXN"}},
	{sign(`(?:KSh|KES?H)s?\.?`), []string{"KES"}},
	{sign(`USh`), []string{"UGX"}},
	{sign(`TSh`), []string{"TZS"}},
	{sign(`GH(?:₵|S|C)`), []string{"GHS"}},
	{sign(`Rp\.?`), []string{"IDR"}},
	{sign(`RM`), []string{"MYR"}},
	{sign(`Rs\.?`), []string{"INR", "PKR", "LKR", "NPR", "MUR"}},
	{regexp.MustCompile(`\bR\s?\d`), []string{"ZAR"}},
	{regexp.MustCompile(`€`), []string{"EUR"}},
	{regexp.MustCompile(`£`), []string{"GBP", "EGP"}},
	{regexp.MustCompile(`₹`), []string{"INR"}},
	{regexp.MustCompile(`₦`), []string{"NGN"}},
	{regexp.MustCompile(`₵`), []string{"GHS"}},
	{regexp.MustCompile(`₱`), []string{"PHP"}},
	{regexp.MustCompile(`₩`), []string{"KRW"}},
	{regexp.MustCompile(`₫`), []string{"VND"}},
	{regexp.MustCompile(`₺`), []string{"TRY"}},
	{regexp.MustCompile(`₴`), []string{"UAH"}},
	{regexp.MustCompile(`฿`), []string{"THB"}},
	{regexp.MustCompile(`zł`), []string{"PLN"}},
	{regexp.MustCompile(`¥`), []string{"JPY", "CNY"}},
	{regexp.MustCompile(`\$`), []string{"USD"}},
	{word(`canadian dollars?`), []string{"CAD"}},
	{word(`australian dollars?`), []string{"AUD"}},
	{word(`dollars?|bucks|d[oó]lares|dólar`), []string{"USD"}},
	{word(`euros?`), []string{"EUR"}},
	{word(`pounds?|quid|sterling`), []string{"GBP", "EGP", "SDG", "SSP", "LBP"}},
	{word(`shillings?|shilingi|bob`), []string{"KES", "UGX", "TZS", "SOS"}},
	{word(`naira`), []string{"NGN"}},
	{word(`cedis?`), []string{"GHS"}},
	{word(`rands?`), []string{"ZAR"}},
	{word(`rupees?`), []string{"INR", "PKR", "LKR", "NPR", "MUR"}},
	{word(`rupiah`), []string{"IDR"}},
	{word(`ringgit`), []string{"MYR"}},
	{word(`taka`), []string{"BDT"}},
	{word(`reais|\d\s?real`), []string{"BRL"}},
	{word(`pesos?`), []string{"MXN", "COP", "ARS", "CLP", "PHP", "DOP", "UYU"}},
	{word(`francs?`), []string{"CHF", "RWF", "BIF", "CDF", "XOF", "XAF", "DJF", "GNF"}},
	{word(`birr`), []string{"ETB"}},
	{word(`kwacha`), []string{"ZMW", "MWK"}},
	{word(`dirhams?`), []string{"AED", "MAD"}},
	{word(`riyals?`), []string{"SAR", "QAR"}},
	{word(`rials?`), []string{"OMR", "YER", "IRR"}},
	{word(`dinars?`), []string{"KWD", "BHD", "JOD", "IQD", "TND", "DZD", "LYD", "RSD"}},
	{word(`kron(?:a|or|e|er)|kr`), []string{"SEK", "NOK", "DKK", "ISK"}},
	{word(`z[lł]ot(?:y|ych|e)`), []string{"PLN"}},
	{word(`yen`), []string{"JPY"}},
	{word(`yuan|rmb|renminbi`), []string{"CNY"}},
	{word(`won`), []string{"KRW"}},
	{word(`baht`), []string{"THB"}},
	{word(`lira`), []string{"TRY"}},
}

func sign(re string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\pL])` + re + `\s?\d`)
}

func word(re string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\pL])(?:` + re + `)(?:$|[^\pL])`)
}

// codeRe is an ISO code right before or after a figure: "USD 30000",
// "usd30000", "30k eur".
var codeRe = regexp.MustCompile(`(?i)(?:^|[^\pL])([a-z]{3})\.?\s?\d|\d\s?[km]?\+?\s?([a-z]{3})(?:$|[^\pL])`)

// codeWords are ISO codes that in lower case are ordinary words ("800 all in",
// "try 900").
var codeWords = []string{"all", "try", "top", "cup", "gel", "bam", "mop", "lak", "sos", "ron", "bob"}

// namedCurrency is the ISO code of the currency text names next to its pay
// figure, in any common form; "" when it names none. near are the currencies
// of the seeker's countries, which settle a name several countries share.
func namedCurrency(text string, near ...string) string {
	for _, m := range codeRe.FindAllStringSubmatch(text, -1) {
		code := m[1] + m[2]
		if code != strings.ToUpper(code) && slices.Contains(codeWords, strings.ToLower(code)) {
			continue
		}
		if unit, err := currency.ParseISO(code); err == nil {
			return unit.String()
		}
	}
	for _, form := range currencyForms {
		if !form.re.MatchString(text) {
			continue
		}
		for _, c := range near {
			if slices.Contains(form.codes, strings.ToUpper(c)) {
				return c
			}
		}
		return form.codes[0]
	}
	return ""
}
