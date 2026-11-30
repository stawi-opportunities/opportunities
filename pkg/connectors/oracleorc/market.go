package oracleorc

import (
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// marketCountries are the countries the engine keeps requisitions for
// (ISO 3166-1 alpha-2, as ORC reports them).
var marketCountries = map[string]bool{
	"KE": true, "NG": true, "GH": true, "UG": true,
	"TZ": true, "RW": true, "ET": true, "ZA": true,
}

// africaTerms name the market in free text: a remote role is kept only when
// its title or locations say it is open to Africa or one of the countries.
var africaTerms = []string{
	"africa", "kenya", "nigeria", "ghana", "uganda", "tanzania", "rwanda", "ethiopia",
}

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

// inMarket reports whether a requisition belongs to the market.
func inMarket(r summary) bool {
	in, _ := marketStatus(r)
	return in
}

// marketStatus reports whether a requisition is located in a market
// country, or is remote and open to Africa. known is false when the row
// gives no country for any location and is not remote: whether it belongs
// to the market cannot be told, so a pass that drops it is not a full view.
func marketStatus(r summary) (in, known bool) {
	located := false
	if cc := countryOf(r.PrimaryLocationCountry, r.PrimaryLocation); cc != "" {
		located = true
		if marketCountries[cc] {
			return true, true
		}
	}
	for _, l := range r.SecondaryLocations {
		if cc := countryOf(l.CountryCode, l.Name); cc != "" {
			located = true
			if marketCountries[cc] {
				return true, true
			}
		}
	}
	// A remote location (or workplace type) counts wherever; "remote" in a
	// title counts only for a row located nowhere ("Remote Sensing Officer,
	// Geneva" is on site).
	names := r.locationNames()
	if isRemote(r.WorkplaceTypeCode, "", names) || (!located && isRemote("", r.Title, nil)) {
		text := strings.ToLower(r.Title + " " + strings.Join(r.locationNames(), " "))
		return containsAny(text, africaTerms), true
	}
	return false, located
}

func isRemote(workplaceTypeCode, title string, locations []string) bool {
	if strings.EqualFold(workplaceTypeCode, workplaceRemote) {
		return true
	}
	return containsAny(strings.ToLower(title+" "+strings.Join(locations, " ")), remoteTerms)
}

func containsAny(s string, terms []string) bool {
	for _, t := range terms {
		if strings.Contains(s, t) {
			return true
		}
	}
	return false
}
