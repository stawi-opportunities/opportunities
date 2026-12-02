package crawlaccept_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
	"github.com/stawi-opportunities/opportunities/pkg/normalize"
)

const countryTestDesc = "This is a long enough description for the verify gate to accept the job posting fully."

func acceptCountry(t *testing.T, src *domain.Source, opp domain.ExternalOpportunity) crawlaccept.Result {
	t.Helper()
	opp.Kind, opp.Title, opp.IssuingEntity, opp.Description = "job", "Backend Engineer", "Acme", countryTestDesc
	opp.ApplyURL, opp.ExternalID = "https://jobs.example.com/postings/1", "1"
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: opp, Source: src, Kinds: jobRegistry(t), Normalizer: normalize.New(geocode.New()),
		Now: func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) },
	})
	require.Nil(t, res.Rejected)
	require.NotNil(t, res.Accepted)
	return res
}

// Most of the catalogue had no country: boards without a country of their
// own send only a location text, which ingest never read.
func TestAccept_CountryFromLocationText(t *testing.T) {
	t.Parallel()
	global := testSource()
	global.Country = ""
	cases := []struct {
		name, loc, wantCountry, wantCity string
		src                              *domain.Source
	}{
		{"city only", "Berlin", "DE", "Berlin", global},
		{"city and country", "London, England, United Kingdom", "GB", "London", global},
		{"country only", "UK Only", "GB", "", global},
		{"text beats the source's country", "Paris, France", "FR", "Paris", testSource()},
		{"source's country when the text names none", "Remote", "KE", "", testSource()},
		{"nothing known", "Remote job", "", "", global},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := acceptCountry(t, c.src, domain.ExternalOpportunity{LocationText: c.loc})
			require.Equal(t, c.wantCountry, res.Accepted.AnchorCountry)
			require.Equal(t, c.wantCity, res.Accepted.AnchorCity)
		})
	}
}

func TestAccept_CountryNameBecomesAlpha2(t *testing.T) {
	t.Parallel()
	res := acceptCountry(t, testSource(), domain.ExternalOpportunity{
		LocationText: "Johannesburg", AnchorLocation: &domain.Location{Country: "SOUTH AFRICA"},
	})
	require.Equal(t, "ZA", res.Accepted.AnchorCountry)
}

// The hard key of a listing with no location text is built from the
// structured location as extracted; normalising the country must not move
// it, or every such listing would fork into a new canonical.
func TestAccept_CountryNormalisationKeepsHardKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		anchor  *domain.Location
		srcCtry string
		legacy  string
	}{
		{"source fill", nil, "KE", "KE"},
		{"extracted name", &domain.Location{Country: "South Africa"}, "KE", "South Africa"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := testSource()
			src.Country = c.srcCtry
			res := acceptCountry(t, src, domain.ExternalOpportunity{AnchorLocation: c.anchor})
			want := domain.BuildHardKey("Acme", "Backend Engineer", c.legacy, "1|jobs.example.com/postings/1")
			require.Equal(t, want, res.Accepted.HardKey)
		})
	}
}
