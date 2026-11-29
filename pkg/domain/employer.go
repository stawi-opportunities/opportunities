package domain

import (
	"strings"
	"unicode"
)

// EmployerKey is the employer name as listings are grouped by it: entities
// decoded, lower-cased, every run of non-alphanumerics folded to one space
// ("&" reads "and"), without a leading "the" and without trailing legal-form
// tokens ("Safaricom PLC" and "safaricom" share one key). Empty for a blank
// name.
//
// The opportunities.company_key generated column computes the same key in
// SQL (see jobqueue.OpportunityRecord.CompanyKey), so an indexed equality on
// the column finds a listing's colleagues. The two agree on ASCII names; the
// column leaves accented letters out of the key where the database locale
// does not class them as alphanumeric, which only ever merges more.
//
// The cross-source dedupe key (fix/country-dedupe, DedupeCompany) applies the
// same token rules: both should call this once they share a package.
func EmployerKey(name string) string {
	name = strings.ReplaceAll(strings.ToLower(DecodeEntities(name)), "&", " and ")
	tokens := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	if len(tokens) > 1 && tokens[0] == "the" {
		tokens = tokens[1:]
	}
	for len(tokens) > 1 && EmployerLegalSuffixes[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

// EmployerLegalSuffixes are trailing company-name tokens one board writes
// and another drops. Keep in step with the company_key column expression.
var EmployerLegalSuffixes = map[string]bool{
	"ltd": true, "limited": true, "plc": true, "inc": true, "incorporated": true, "llc": true,
	"gmbh": true, "ag": true, "pty": true, "corp": true, "corporation": true, "co": true,
	"sa": true, "sas": true, "bv": true, "nv": true, "llp": true, "kg": true, "se": true,
}

// PlaceholderEmployerKeys are employer keys that name nobody: boards and
// recruiters hide the real employer behind them, so unrelated openings share
// the name and must never be presented as "more from this company".
var PlaceholderEmployerKeys = []string{
	"confidential", "confidential company", "company confidential",
	"confidential employer", "confidential client", "our client", "my client",
	"client", "a client", "hiring company", "hiring organization",
	"hiring organisation", "hiring manager", "recruitment agency", "recruiting agency",
	"recruitment company", "recruitment firm", "staffing agency", "employer",
	"undisclosed", "undisclosed employer", "undisclosed company", "undisclosed client",
	"anonymous", "anonymous employer", "private employer", "private company",
	"not disclosed", "not specified", "unknown", "n a", "na", "tbd",
	"stealth startup", "stealth company", "a leading company", "leading company",
	"various", "multiple", "company", "organization", "organisation",
}

// PlaceholderEmployerSubstrings mark a key as a placeholder wherever they
// appear ("Confidential - Banking", "Undisclosed Client Ltd").
var PlaceholderEmployerSubstrings = []string{"confidential", "undisclosed"}

var placeholderSet = func() map[string]bool {
	m := make(map[string]bool, len(PlaceholderEmployerKeys))
	for _, k := range PlaceholderEmployerKeys {
		m[k] = true
	}
	return m
}()

// PlaceholderEmployer reports whether an employer key (see EmployerKey)
// names nobody in particular. A blank key is a placeholder too.
func PlaceholderEmployer(key string) bool {
	if key == "" || placeholderSet[key] {
		return true
	}
	for _, s := range PlaceholderEmployerSubstrings {
		if strings.Contains(key, s) {
			return true
		}
	}
	return false
}
