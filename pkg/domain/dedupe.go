package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// genderMarker matches the gender notes German-language boards append to
// titles, written differently by each board: "(m/w/d)", "(f/m/x)",
// "(all genders)", "m/w/d".
var genderMarker = regexp.MustCompile(`(?i)\(?\b(?:[mwfdxh]\s*/\s*){1,3}[mwfdxh]\b\)?|\((?:all genders|alle geschlechter|gn\*?)\)`)

// legalSuffixes are trailing company-name tokens one board writes and
// another drops ("Safaricom PLC", "Safaricom").
var legalSuffixes = map[string]bool{
	"ltd": true, "limited": true, "plc": true, "inc": true, "incorporated": true, "llc": true,
	"gmbh": true, "ag": true, "pty": true, "corp": true, "corporation": true, "co": true,
	"sa": true, "sas": true, "bv": true, "nv": true, "llp": true, "kg": true, "se": true,
}

// DedupeCompany is the employer as the cross-source key compares it:
// lower-cased, punctuation-folded, without a leading "the" or trailing
// legal-form tokens.
func DedupeCompany(company string) string {
	tokens := strings.Fields(NormalizeToken(strings.ReplaceAll(DecodeEntities(company), "&", " and ")))
	if len(tokens) > 1 && tokens[0] == "the" {
		tokens = tokens[1:]
	}
	for len(tokens) > 1 && legalSuffixes[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

// DedupeTitle is the title as the cross-source key compares it: entity
// decoded, without gender markers, lower-cased and punctuation-folded.
func DedupeTitle(title string) string {
	return NormalizeToken(genderMarker.ReplaceAllString(DecodeEntities(title), " "))
}

// DedupePlace is the place part of the cross-source key: the city, else the
// first segment of the location text when that segment is not just the
// country, else "remote" for a remote listing. Empty when the listing names
// no place more specific than a country: two boards' "Accountant, Kenya"
// may well be two different jobs.
func DedupePlace(city, locationText, country string, remote bool) string {
	if c := NormalizeToken(city); c != "" {
		return c
	}
	first, _, _ := strings.Cut(locationText, ",")
	if locale.CountryCode(first) != "" || strings.EqualFold(strings.TrimSpace(first), country) {
		first = ""
	}
	first = NormalizeToken(first)
	if first != "" && !strings.Contains(first, "remote") &&
		first != "anywhere" && first != "worldwide" && first != "hybrid" {
		return first
	}
	if remote {
		return "remote"
	}
	return ""
}

// BuildDedupeKey is the cross-source identity of a listing: the same kind,
// employer, title, place and country seen on two boards is one opportunity.
// The board's own posting id is deliberately not part of it (that is the
// within-source identity, BuildHardKey). Empty when any part is unknown,
// so listings without an employer or a place are never merged.
func BuildDedupeKey(kind, company, title, place, country string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	company, title = DedupeCompany(company), DedupeTitle(title)
	country = strings.ToUpper(strings.TrimSpace(country))
	if kind == "" || company == "" || title == "" || place == "" {
		return ""
	}
	h := sha256.Sum256([]byte(strings.Join([]string{"v1", kind, company, title, place, country}, "|")))
	return hex.EncodeToString(h[:])
}
