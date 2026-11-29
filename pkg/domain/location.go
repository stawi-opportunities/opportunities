package domain

import (
	"net/url"
	"slices"
	"strings"
)

// Location is the universal geographic block carried on every Opportunity.
// Each field is optional; a fully-zero Location is valid and means
// "no anchor — opportunity is global / location-irrelevant".
type Location struct {
	Country string  `json:"country,omitempty"` // ISO 3166-1 alpha-2
	Region  string  `json:"region,omitempty"`  // ISO 3166-2 or free-form
	City    string  `json:"city,omitempty"`
	Lat     float64 `json:"lat,omitempty"` // 0 = unset
	Lon     float64 `json:"lon,omitempty"` // 0 = unset
}

// IsZero reports whether every field is empty.
func (l Location) IsZero() bool {
	return l.Country == "" && l.Region == "" && l.City == "" && l.Lat == 0 && l.Lon == 0
}

// HasCoords reports whether Lat/Lon are populated. (0,0) is treated as
// unset — there is no real-world opportunity at the equator/prime
// meridian intersection in our domain.
func (l Location) HasCoords() bool { return l.Lat != 0 && l.Lon != 0 }

// placeholderCountries are country codes boards emit when a listing has no
// location: the first entry of an alphabetical country list. BrighterMonday's
// JSON-LD says addressCountry "AD", addressRegion "Andorra" for every
// listing whose location is "Unspecified". No source covers Andorra, so the
// code is never a real anchor.
var placeholderCountries = map[string]string{"AD": "Andorra"}

// IsPlaceholderCountry reports whether an ISO code is a board's "no
// location" placeholder rather than a real country.
func IsPlaceholderCountry(code string) bool {
	_, ok := placeholderCountries[strings.ToUpper(strings.TrimSpace(code))]
	return ok
}

// PlaceholderCountryName is the country name a board pairs with a
// placeholder code (it shows up as the region or location text), or "".
func PlaceholderCountryName(code string) string {
	return placeholderCountries[strings.ToUpper(strings.TrimSpace(code))]
}

// PlaceholderCountryCodes lists the placeholder codes, sorted.
func PlaceholderCountryCodes() []string {
	out := make([]string, 0, len(placeholderCountries))
	for c := range placeholderCountries {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// boardDefaultDeadlineHosts are boards whose JSON-LD stamps validThrough as
// the day of the request plus 30 days on every listing that states no
// closing date (seen on the live catalog: nearly every BrighterMonday and
// Jobberman listing "closes" 30 days after the crawl). Their dates are only
// trusted when they differ from that default.
var boardDefaultDeadlineHosts = []string{
	"brightermonday.co.ke", "brightermonday.co.ug", "brightermonday.co.tz",
	"jobberman.com", "jobberman.com.gh",
}

// StampsBoardDefaultDeadline reports whether a source (by its base or
// apply URL) is a board that stamps a crawl-day + 30 deadline.
func StampsBoardDefaultDeadline(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	return slices.Contains(boardDefaultDeadlineHosts, host)
}

// BoardDefaultDeadlineHosts lists those boards' hosts (without "www.").
func BoardDefaultDeadlineHosts() []string {
	return slices.Clone(boardDefaultDeadlineHosts)
}
