package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// genderMarker matches the gender notes German-language boards append to
// titles, written differently by each board: "(m/w/d)", "(f/m/x)",
// "(all genders)", "m/w/d".
var genderMarker = regexp.MustCompile(`(?i)\(?\b(?:[mwfdxh]\s*/\s*){1,3}[mwfdxh]\b\)?|\((?:all genders|alle geschlechter|gn\*?)\)`)

// DedupeCompany is the employer as the cross-source key compares it. It is
// EmployerKey, the one canonical employer normaliser (the SQL company_key
// column mirrors it), applied after a Unicode-aware lower-casing: SQL is
// confined to ASCII folding for locale independence, but a Go-side key can
// also match "ÉCOLE" with "École" across boards.
func DedupeCompany(company string) string {
	return EmployerKey(strings.Map(func(r rune) rune {
		if r == '\u2122' || r == '\u2120' { // ™ ℠ fold like ®: a mark, not a letter
			return ' '
		}
		return r
	}, strings.ToLower(company)))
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
	return buildDedupeKey(kind, DedupeCompany(company), title, place, country)
}

func buildDedupeKey(kind, company, title, place, country string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	title = DedupeTitle(title)
	country = strings.ToUpper(strings.TrimSpace(country))
	if kind == "" || company == "" || title == "" || place == "" {
		return ""
	}
	// One character is no employer for a cross-source merge: "C++" and "F#"
	// fold to "c" and "f". (PlaceholderEmployer, used for "more from this
	// company", deliberately keeps them: "X Corp" is key "x".)
	if utf8.RuneCountInString(company) <= 1 || PlaceholderEmployer(company) || vaguePlace(NormalizeToken(place)) || (place == "remote" && country == "") {
		return ""
	}
	h := sha256.Sum256([]byte(strings.Join([]string{"v1", kind, company, title, place, country}, "|")))
	return hex.EncodeToString(h[:])
}
