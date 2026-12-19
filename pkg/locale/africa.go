package locale

import (
	"regexp"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/market"
)

// remoteWords mark a role as remote; openRegionWords are qualifiers that
// still include Africa. Anything else left in a remote location names
// another market ("Remote, US", "Remote - Europe").
var (
	remoteWords     = regexp.MustCompile(`\b(remote|anywhere|worldwide|global|distributed|work from home|wfh)\b`)
	openRegionWords = regexp.MustCompile(`\b(africa|african|emea|mea|sub-saharan|ssa)\b`)
	// eatWords name East Africa Time. They count only beside a remote
	// arrangement and with nothing else named: UTC+3 is also Moscow,
	// Istanbul and Riyadh.
	eatWords      = regexp.MustCompile(`\b(eat|e\.a\.t|east africa time)\b|\b(utc|gmt) ?\+ ?0?3(:00)?\b`)
	locationParts = regexp.MustCompile(`\s+(?:or|and)\s+|[;/&|,]`)
	locationNoise = regexp.MustCompile(`[\s,;:/|()\[\]\-–—.+&]+|\b(and|or|in|based|only|first|friendly|position|role|team|time ?zones?|timezone)\b`)
)

// AfricaEligible reports whether a listing someone in Africa can take: it is
// located in an African country (country, when known, decides; else the
// location text), one of several places it names is, or it is a remote role
// open to Africa ("Remote", "Anywhere", "Remote - EMEA", "Remote, Africa",
// "Remote (EAT)", "UTC+3"). A role tied to another market ("Remote, US",
// "Remote - Europe") or with no usable location is not.
func AfricaEligible(locationText, country string) bool {
	ok, _ := AfricaMatch(locationText, country)
	return ok
}

// AfricaMatch is AfricaEligible plus whether the location was recognised at
// all: known is false for a location naming no country, region or remote
// arrangement the rules know (a small town, "Countries of Operations",
// empty), which a source of an African employer may keep.
func AfricaMatch(locationText, country string) (eligible, known bool) {
	loc := strings.ToLower(strings.TrimSpace(locationText))
	if country == "" {
		country = InferCountry(loc)
	}
	if country != "" {
		return IsAfrican(country), true
	}
	named := false
	for _, part := range locationParts.Split(loc, -1) {
		if c := InferCountry(part); c != "" {
			if IsAfrican(c) {
				return true, true
			}
			named = true
		}
	}
	if openRegionWords.MatchString(loc) {
		return true, true
	}
	if !remoteWords.MatchString(loc) {
		return false, named || eatWords.MatchString(loc) // a place elsewhere, or nothing recognised
	}
	// Remote: open to Africa when nothing else is named, East Africa Time
	// included ("Remote (EAT)", "Remote, UTC+3"); "Remote, Eastern Europe
	// (UTC+3)" names another market.
	rest := remoteWords.ReplaceAllString(loc, " ")
	rest = eatWords.ReplaceAllString(rest, " ")
	rest = locationNoise.ReplaceAllString(rest, " ")
	return strings.TrimSpace(rest) == "", true
}

// IsAfrican reports whether an ISO-3166 alpha-2 country is in Africa
// (market.IsAfrica, the one list of African countries).
func IsAfrican(country string) bool { return market.IsAfrica(country) }

// africanPlaces holds African country names and aliases (four letters or
// longer: three-letter codes such as "ken" or "mar" read as words in a URL
// slug) and the African towns of the inference rules, folded, keyed by
// their word count up to africanPlaceMaxWords.
// africanContextPlaces are African towns whose names other places share
// (Alexandria, Virginia; Monrovia, California; Tripoli, Lebanon). The
// global inference rules leave them out, so a US or Lebanese listing on a
// worldwide board is never read as African; they count only here, where
// the text is already an African board's or slug's (link filters, duty
// stations).
var africanContextPlaces = map[string]string{
	"alexandria": "EG",
	"monrovia":   "LR",
	"tripoli":    "LY",
}

var africanPlaces, africanPlaceMaxWords = func() (map[string]string, int) {
	set := map[string]string{}
	for name, code := range africanContextPlaces {
		set[name] = code
	}
	for name, code := range countryByName {
		if len(name) >= 4 && IsAfrican(code) {
			set[name] = code
		}
	}
	for _, rule := range inferRules {
		if !IsAfrican(rule.code) {
			continue
		}
		for _, alt := range rule.alts {
			if f := foldCountry(strings.ReplaceAll(alt, `\.`, ".")); f != "" && set[f] == "" {
				set[f] = rule.code
			}
		}
	}
	most := 1
	for name := range set {
		most = max(most, len(strings.Fields(name)))
	}
	return set, most
}()

// NamesAfricanPlace reports whether text (a URL path or slug, words split
// by hyphens, underscores or slashes) names an African country, or a town
// the inference rules place in Africa, as whole words ("…-nairobi-kenya-
// jid-113082", "/job/Dar-es-Salaam-…"). It is a cheap pre-filter on a
// listing's URL before its page is fetched: it errs toward yes, and the
// page's own location still decides.
func NamesAfricanPlace(text string) bool { return AfricanCountryIn(text) != "" }

// AfricanCountryIn is the country of the first African country or town
// text names as whole words, longest name first at each position ("NOA
// Zambia (DC)" is ZM, though DC is also a US district); empty when it
// names none.
func AfricanCountryIn(text string) string {
	words := strings.Fields(foldCountry(text))
	for i := range words {
		for n := min(africanPlaceMaxWords, len(words)-i); n >= 1; n-- {
			if code := africanPlaces[strings.Join(words[i:i+n], " ")]; code != "" {
				return code
			}
		}
	}
	return ""
}

// ambiguousSlugNames are country names that are more often something else in
// a URL slug: the US state, New Jersey.
var ambiguousSlugNames = map[string]bool{"georgia": true, "jersey": true}

// CountryIn is the country text (a URL path or slug, read as words) names,
// whatever the country: the first African place, as AfricanCountryIn reads
// it, else the one country its country names or, with none, its known towns
// agree on. Empty when it names none or several.
func CountryIn(text string) string {
	if code := AfricanCountryIn(text); code != "" {
		return code
	}
	words := strings.Fields(foldCountry(text))
	found := ""
	for i := 0; i < len(words); {
		step := 1
		for n := min(countryNameMaxWords, len(words)-i); n >= 1; n-- {
			name := strings.Join(words[i:i+n], " ")
			code := countryByName[name]
			if code == "" || len(name) < 4 || ambiguousSlugNames[name] {
				continue
			}
			if found != "" && found != code {
				return ""
			}
			found, step = code, n
			break
		}
		i += step
	}
	if found != "" {
		return found
	}
	return cityCountry(strings.Join(words, " "))
}

var countryNameMaxWords = func() int {
	most := 1
	for name := range countryByName {
		most = max(most, len(strings.Fields(name)))
	}
	return most
}()
