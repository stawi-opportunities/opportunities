package domain

import "strings"

// LegacyDedupeKey is the cross-source key as it was computed before
// DedupeCompany was merged into EmployerKey. Rows in opportunity_dedupe_keys
// registered under it keep matching: the identity lookup accepts either key
// until every live posting has re-registered under BuildDedupeKey (each
// sighting of a posting re-registers and retires its old key). Empty when
// the legacy key equals BuildDedupeKey, or no key applies.
//
// Remove once a full crawl cycle has passed since this shipped.
func LegacyDedupeKey(kind, company, title, place, country string) string {
	legacy := buildDedupeKey(kind, legacyDedupeCompany(company), title, place, country)
	if legacy == BuildDedupeKey(kind, company, title, place, country) {
		return ""
	}
	return legacy
}

var legacySuffixes = map[string]bool{
	"ltd": true, "limited": true, "plc": true, "inc": true, "incorporated": true, "llc": true,
	"gmbh": true, "ag": true, "pty": true, "corp": true, "corporation": true, "co": true,
	"sa": true, "sas": true, "bv": true, "nv": true, "llp": true, "kg": true, "se": true,
}

func legacyDedupeCompany(company string) string {
	tokens := strings.Fields(NormalizeToken(strings.ReplaceAll(DecodeEntities(company), "&", " and ")))
	if len(tokens) > 1 && tokens[0] == "the" {
		tokens = tokens[1:]
	}
	for len(tokens) > 1 && legacySuffixes[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}
