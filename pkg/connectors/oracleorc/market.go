package oracleorc

import (
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/market"
)

// remoteTerms mark a home-based or remote role (UN agencies list such roles
// under the location "Home Based").
var remoteTerms = []string{"home based", "home-based", "homebased", "remote"}

const workplaceRemote = "ORA_REMOTE"

// countryOf is the ISO-2 country of one location: the code ORC reports when
// it is a real country (UN tenants use pseudo-codes such as "U2" for home
// based), else the country named in the location text, else "".
func countryOf(code, name string) string {
	if cc := strings.ToUpper(strings.TrimSpace(code)); len(cc) == 2 && locale.CountryCode(cc) == cc {
		return cc
	}
	return locale.InferCountry(name)
}

// marketStatus reports whether a requisition is located in a market
// country (pkg/market), or is remote and open to Africa. known is false
// when the row gives no country for any location and is not remote: whether
// it belongs to the market cannot be told, so a pass that drops it is not a
// full view.
func marketStatus(r summary) (in, known bool) {
	located := false
	if cc := countryOf(r.PrimaryLocationCountry, r.PrimaryLocation); cc != "" {
		located = true
		if market.Contains(cc) {
			return true, true
		}
	}
	for _, l := range r.SecondaryLocations {
		if cc := countryOf(l.CountryCode, l.Name); cc != "" {
			located = true
			if market.Contains(cc) {
				return true, true
			}
		}
	}
	names := r.locationNames()
	if !remote(r.WorkplaceTypeCode, r.Title, names, located) {
		return false, located
	}
	if market.NamedInText(r.Title + " " + strings.Join(names, " ")) {
		return true, true
	}
	// Remote only by its title, with no location at all ("Remote Sensing
	// Officer"): it may be an on-site role whose location is missing.
	return false, located || remote(r.WorkplaceTypeCode, "", names, true)
}

// remote reports a remote or home-based role: the workplace type or a
// location says so, or, only for a role with no concrete location, its
// title does ("Remote Sensing Officer, Geneva" is on site).
func remote(workplaceTypeCode, title string, locations []string, located bool) bool {
	if strings.EqualFold(workplaceTypeCode, workplaceRemote) ||
		containsAny(strings.ToLower(strings.Join(locations, " ")), remoteTerms) {
		return true
	}
	return !located && containsAny(strings.ToLower(title), remoteTerms)
}

func containsAny(s string, terms []string) bool {
	for _, t := range terms {
		if strings.Contains(s, t) {
			return true
		}
	}
	return false
}
