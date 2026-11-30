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

// placeholderEmployers are employer names that name nobody: boards and
// recruiters hide the real one, so two unrelated openings share the name.
var placeholderEmployers = map[string]bool{
	"confidential": true, "confidential company": true, "company confidential": true,
	"confidential employer": true, "confidential client": true, "our client": true, "my client": true,
	"client": true, "a client": true, "hiring company": true, "hiring organization": true,
	"hiring organisation": true, "hiring manager": true, "recruitment agency": true, "recruiting agency": true,
	"recruitment company": true, "recruitment firm": true, "staffing agency": true, "employer": true,
	"undisclosed": true, "undisclosed employer": true, "undisclosed company": true, "undisclosed client": true,
	"anonymous": true, "anonymous employer": true, "private employer": true, "private company": true,
	"not disclosed": true, "not specified": true, "unknown": true, "n a": true, "na": true, "tbd": true,
	"stealth startup": true, "stealth company": true, "a leading company": true, "leading company": true,
}

// vaguePlaces are places that cover many locations, so two listings naming
// one are not the same opening.
var vaguePlaces = map[string]bool{
	"multiple locations": true, "multiple": true, "various": true, "various locations": true,
	"nationwide": true, "africa": true, "emea": true, "europe": true, "work from home": true,
	"flexible": true, "anywhere": true, "worldwide": true, "global": true, "international": true,
	"apac": true, "latam": true, "asia": true, "north america": true, "middle east": true,
	"home based": true, "home office": true, "wfh": true, "all locations": true, "any location": true,
	"several locations": true, "multiple cities": true, "countrywide": true, "country wide": true,
}

func placeholderEmployer(company string) bool {
	return placeholderEmployers[company] || strings.Contains(company, "confidential") ||
		strings.Contains(company, "undisclosed")
}

func vaguePlace(place string) bool {
	return vaguePlaces[place] || strings.HasPrefix(place, "multiple locations") ||
		strings.HasPrefix(place, "various locations") || strings.HasPrefix(place, "work from home")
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
	if first != "" && !strings.Contains(first, "remote") && !vaguePlace(first) && first != "hybrid" {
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
// so listings without an employer or a place are never merged. Placeholder
// employers ("Confidential", "Our client") and vague places ("Multiple
// locations", "Africa", "Work from home") name nobody and nowhere in
// particular, and a remote listing with no country could be anywhere: none
// of these gets a key.
func BuildDedupeKey(kind, company, title, place, country string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	company, title = DedupeCompany(company), DedupeTitle(title)
	country = strings.ToUpper(strings.TrimSpace(country))
	if kind == "" || company == "" || title == "" || place == "" {
		return ""
	}
	if placeholderEmployer(company) || vaguePlace(NormalizeToken(place)) || (place == "remote" && country == "") {
		return ""
	}
	h := sha256.Sum256([]byte(strings.Join([]string{"v1", kind, company, title, place, country}, "|")))
	return hex.EncodeToString(h[:])
}
