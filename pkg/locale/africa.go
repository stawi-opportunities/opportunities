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
