package domain

import (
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
