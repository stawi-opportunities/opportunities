package locale

import (
	"regexp"
	"strings"
)

// remoteWords mark a role as remote; openRegionWords are qualifiers that
// still include Africa. Anything else left in a remote location names
// another market ("Remote, US", "Remote - Europe").
var (
	remoteWords     = regexp.MustCompile(`\b(remote|anywhere|worldwide|global|distributed|work from home|wfh)\b`)
	openRegionWords = regexp.MustCompile(`\b(africa|african|emea|mea|sub-saharan|ssa)\b`)
	locationParts   = regexp.MustCompile(`\s+(?:or|and)\s+|[;/&|,]`)
	locationNoise   = regexp.MustCompile(`[\s,;:/|()\[\]\-–—.+&]+|\b(and|or|in|based|only|first|friendly|position|role|team|time ?zones?|timezone)\b`)
)

// AfricaEligible reports whether a listing someone in Africa can take: it is
// located in an African country (country, when known, decides; else the
// location text), one of several places it names is, or it is a remote role
// open to Africa ("Remote", "Anywhere", "Remote - EMEA", "Remote, Africa").
// A role tied to another market ("Remote, US", "Remote - Europe") or with no
// usable location is not.
func AfricaEligible(locationText, country string) bool {
	loc := strings.ToLower(strings.TrimSpace(locationText))
	if country == "" {
		country = InferCountry(loc)
	}
	if country != "" {
		return IsAfrican(country)
	}
	for _, part := range locationParts.Split(loc, -1) {
		if c := InferCountry(part); c != "" && IsAfrican(c) {
			return true
		}
	}
	if openRegionWords.MatchString(loc) {
		return true
	}
	if !remoteWords.MatchString(loc) {
		return false // no usable location
	}
	rest := remoteWords.ReplaceAllString(loc, " ")
	rest = locationNoise.ReplaceAllString(rest, " ")
	return strings.TrimSpace(rest) == ""
}

// IsAfrican reports whether an ISO-3166 alpha-2 country is in Africa.
func IsAfrican(country string) bool {
	return strings.HasSuffix(string(RegionOf(country)), "_africa")
}
