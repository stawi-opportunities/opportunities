package normalize

import (
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
)

func TestResolveCountry(t *testing.T) {
	cases := []struct {
		name          string
		anchor        *domain.Location
		loc, fallback string
		want          string
	}{
		{"extracted code", &domain.Location{Country: "ug"}, "Nairobi", "KE", "UG"},
		{"extracted name", &domain.Location{Country: "SOUTH AFRICA"}, "Johannesburg", "", "ZA"},
		{"extracted alpha-3", &domain.Location{Country: "NGA"}, "", "KE", "NG"},
		{"source before a city guess", nil, "London", "KE", "KE"},
		{"city guess without source", nil, "London", "", "GB"},
		{"explicit country before source", nil, "London, United Kingdom", "KE", "GB"},
		{"state is no country", nil, "London, ON", "", "CA"},
		{"state before source is a guess", nil, "Paris, TX", "", "US"},
		{"ambiguous state code is nothing", nil, "Cambridge, MA", "", ""},
		{"ambiguous state code, source wins", nil, "Cambridge, MA", "US", "US"},
		{"bare Georgia is nothing", nil, "Georgia", "", ""},
		{"text names country", nil, "Paris, France", "", "FR"},
		{"city guess without source anchor", &domain.Location{City: "Kampala"}, "", "", "UG"},
		{"source before city anchor", &domain.Location{City: "Kampala"}, "", "KE", "KE"},
		{"unrecognised extraction falls through", &domain.Location{Country: "Remote"}, "Berlin", "", "DE"},
		{"source when nothing else", nil, "Remote", "ke", "KE"},
		{"nothing known", nil, "Remote", "", ""},
		{"source garbage", nil, "", "global", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResolveCountry(c.anchor, c.loc, c.fallback); got != c.want {
				t.Errorf("ResolveCountry = %q, want %q", got, c.want)
			}
		})
	}
}

func TestExternalToVariant_CountryIsAlpha2(t *testing.T) {
	ext := domain.ExternalOpportunity{
		ExternalID: "z-1", Title: "Teller", IssuingEntity: "Bank", Description: "A description.",
		ApplyURL: "https://bank.example/jobs/1", LocationText: "Johannesburg",
		AnchorLocation: &domain.Location{Country: "SOUTH AFRICA"},
	}
	v := ExternalToVariant(ext, "src", "", "api", "en", time.Now())
	if v.Country != "ZA" {
		t.Fatalf("country: got %q want ZA", v.Country)
	}
}

// Normalising the country must not change the hard key: a listing with no
// location text has one built from its structured location, and that text
// is part of the key.
func TestExternalToVariant_CountryNormalisationKeepsHardKey(t *testing.T) {
	ext := domain.ExternalOpportunity{
		ExternalID: "z-2", Title: "Teller", IssuingEntity: "Bank", Description: "A description.",
		ApplyURL:       "https://bank.example/jobs/2",
		AnchorLocation: &domain.Location{Country: "South Africa", Region: "Gauteng"},
	}
	v := ExternalToVariant(ext, "src", "", "api", "en", time.Now())
	want := domain.BuildHardKey("Bank", "Teller", "Gauteng, SOUTH AFRICA", "z-2|bank.example/jobs/2")
	if v.HardKey != want {
		t.Fatalf("hard key changed: got %s want %s", v.HardKey, want)
	}
	if v.Country != "ZA" {
		t.Fatalf("country: got %q want ZA", v.Country)
	}
}

func TestNormalizer_CityFromLocationText(t *testing.T) {
	n := New(geocode.New())
	cases := []struct {
		name, loc, srcCountry, wantCity, wantCountry string
	}{
		{"known city, no country", "London", "", "London", "GB"},
		{"known city with country text", "Berlin, Germany", "", "Berlin", "DE"},
		{"source country of another place", "London", "KE", "", "KE"},
		{"ambiguous state code stays blank", "Cambridge, MA", "", "", ""},
		{"city of the source country", "Nairobi", "KE", "Nairobi", "KE"},
		{"unknown city keeps blank", "Igersheim", "", "", ""},
		{"remote keeps blank", "Remote", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ext := domain.ExternalOpportunity{
				ExternalID: "c-1", Title: "Engineer", IssuingEntity: "Acme", Description: "A description.",
				ApplyURL: "https://acme.example/jobs/1", LocationText: c.loc,
			}
			v := n.Normalize(&ext, "src", c.srcCountry, "api", "en", time.Now())
			if v.City != c.wantCity {
				t.Errorf("city = %q, want %q", v.City, c.wantCity)
			}
			if v.Country != c.wantCountry && (c.wantCountry != "" || v.Country != c.srcCountry) {
				t.Errorf("country = %q, want %q", v.Country, c.wantCountry)
			}
		})
	}
}

// Without a region, the location text is built with the region of the
// country as extracted, as before: none for a country name.
func TestExternalToVariant_CountryNameWithoutRegionKeepsHardKey(t *testing.T) {
	ext := domain.ExternalOpportunity{
		ExternalID: "z-3", Title: "Teller", IssuingEntity: "Bank", Description: "A description.",
		ApplyURL:       "https://bank.example/jobs/3",
		AnchorLocation: &domain.Location{Country: "South Africa"},
	}
	v := ExternalToVariant(ext, "src", "", "api", "en", time.Now())
	if want := domain.BuildHardKey("Bank", "Teller", "SOUTH AFRICA", "z-3|bank.example/jobs/3"); v.HardKey != want {
		t.Fatalf("hard key changed: got %s want %s", v.HardKey, want)
	}
	if v.Country != "ZA" || v.Region != "" {
		t.Fatalf("country/region: got %q/%q, want ZA and no bucket region", v.Country, v.Region)
	}
}
