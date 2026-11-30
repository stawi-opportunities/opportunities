// Package market is the product's launch market: the countries whose
// listings the crawl engines keep when a board spans the world, East Africa
// first. Connectors filter with it (oracle_orc today; ATS location filters
// for Greenhouse and Workday can share it), so one list decides what "our
// market" means.
package market

import (
	"regexp"
	"slices"
	"strings"
)

// EastAfrica is the priority region, in priority order.
var eastAfrica = []string{"KE", "UG", "TZ", "RW", "ET", "SS", "SO", "BI", "CD"}

// rest is the rest of the launch market.
var rest = []string{"NG", "GH", "ZA"}

// Countries returns the market's ISO 3166-1 alpha-2 codes, East Africa
// first, in priority order.
func Countries() []string { return slices.Concat(eastAfrica, rest) }

// EastAfricaCountries returns the priority region's codes in priority order.
func EastAfricaCountries() []string { return slices.Clone(eastAfrica) }

// Contains reports whether an ISO-2 country code is in the market.
func Contains(code string) bool {
	cc := strings.ToUpper(strings.TrimSpace(code))
	return slices.Contains(eastAfrica, cc) || slices.Contains(rest, cc)
}

// IsEastAfrica reports whether an ISO-2 country code is in the priority
// region.
func IsEastAfrica(code string) bool {
	return slices.Contains(eastAfrica, strings.ToUpper(strings.TrimSpace(code)))
}

// namesRe matches free text naming Africa or a market country, or a
// market nationality ("Kenyan nationals only"), as a whole word: a remote
// role is in the market only when its text says so.
var namesRe = regexp.MustCompile(`(?i)\b(africa|african|` +
	`kenya|kenyans?|uganda|ugandans?|tanzania|tanzanians?|rwanda|rwandans?|ethiopia|ethiopians?|` +
	`south sudan|south sudanese|somalia|somalis?|somaliland|burundi|burundians?|` +
	`democratic republic of (the )?congo|d\.?r\.? ?congo|drc|congolese|` +
	`nigeria|nigerians?|ghana|ghanaians?|south africans?)\b`)

// NamedInText reports whether text names Africa or a market country.
func NamedInText(text string) bool { return namesRe.MatchString(text) }
