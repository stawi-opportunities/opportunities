package domain

import (
	"strings"
	"unicode/utf8"
)

// EmployerKey is the employer name as listings are grouped by it: entities
// decoded, ASCII letters lower-cased (other scripts keep their case), every
// run of non-letters folded to one space
// ("&" reads "and"), without a leading "the" and without trailing legal-form
// tokens ("Safaricom PLC" and "safaricom" share one key). Empty for a blank
// name.
//
// The opportunities.company_key generated column computes the same key in
// SQL (see jobqueue.OpportunityRecord.CompanyKey), so an indexed equality on
// the column finds a listing's colleagues. Both fold case for A-Z only and
// treat the same code points as letters, so they agree whatever locale the
// database runs in (production is C).
//
// The cross-source dedupe key (DedupeCompany) is this function after a
// Unicode lower-casing, so both share one set of token and placeholder rules.
func EmployerKey(name string) string {
	name = strings.ReplaceAll(asciiLower(DecodeEntities(name)), "&", " and ")
	tokens := strings.FieldsFunc(name, func(r rune) bool { return !employerRune(r) })
	if len(tokens) > 1 && tokens[0] == "the" {
		tokens = tokens[1:]
	}
	for len(tokens) > 1 && EmployerLegalSuffixes[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

// asciiLower folds A-Z only, as the SQL column does: a database in the C
// locale cannot case-fold anything else, and the key must not depend on it.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// employerRune reports whether r belongs to a token: ASCII letters and
// digits, and the letters of the other scripts (U+00C0 up, leaving out
// Latin-1 symbols, general punctuation and CJK punctuation). The column's
// regexp class is the same set, so Go and SQL agree in any database locale.
func employerRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		return true
	case r >= 0xC0 && r <= 0x1FFF, r >= 0x2070 && r <= 0x2FFF, r >= 0x3040:
		return true
	}
	return false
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
	// A single character names nobody: "C++" and "F#" fold to "c" and "f".
	if utf8.RuneCountInString(key) <= 1 || placeholderSet[key] {
		return true
	}
	for _, s := range PlaceholderEmployerSubstrings {
		if strings.Contains(key, s) {
			return true
		}
	}
	return false
}
