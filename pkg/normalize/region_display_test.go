package normalize

import (
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
)

// A listing's hard key and content hash are built from the location text
// the old ingest synthesized ("southern_africa, MW", "Lilongwe, 09, MW"),
// and must not change, or every such listing forks into a new canonical.
// What is stored for display carries no bucket and no code.
func TestExternalToVariant_RegionDisplayIsCleanIdentityUnchanged(t *testing.T) {
	cases := []struct {
		name         string
		anchor       *domain.Location
		locationText string
		srcCountry   string
		geocode      bool
		identityLoc  string
		wantRegion   string
		wantLocation string
	}{
		{
			name:   "country only: bucket in identity, none on display",
			anchor: &domain.Location{Country: "MW"}, identityLoc: "southern_africa, MW",
			wantRegion: "", wantLocation: "MW",
		},
		{
			name: "source country only", srcCountry: "NG", identityLoc: "west_africa, NG",
			wantRegion: "", wantLocation: "NG",
		},
		{
			name: "gazetteer code of the city", anchor: &domain.Location{City: "Lilongwe", Country: "MW"}, geocode: true,
			identityLoc: "Lilongwe, 09, MW", wantRegion: "Central Region", wantLocation: "Lilongwe, Central Region, MW",
		},
		{
			name: "iso code extracted", anchor: &domain.Location{City: "Johannesburg", Region: "GP", Country: "ZA"},
			identityLoc: "Johannesburg, GP, ZA", wantRegion: "Gauteng", wantLocation: "Johannesburg, Gauteng, ZA",
		},
		{
			name: "unknown code dropped", anchor: &domain.Location{City: "Jos", Region: "PL", Country: "NG"},
			identityLoc: "Jos, PL, NG", wantRegion: "", wantLocation: "Jos, NG",
		},
		{
			name: "region name kept", anchor: &domain.Location{City: "Thika", Region: "Kiambu", Country: "KE"},
			identityLoc: "Thika, Kiambu, KE", wantRegion: "Kiambu", wantLocation: "Thika, Kiambu, KE",
		},
		{
			name: "board's own location text is kept as written", anchor: &domain.Location{Country: "MW"},
			locationText: "Blantyre, Malawi", identityLoc: "Blantyre, Malawi", wantRegion: "", wantLocation: "Blantyre, Malawi",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ext := domain.ExternalOpportunity{
				ExternalID: "x-1", Title: "Security Guard", IssuingEntity: "Acme", Description: "Guard the gate.",
				ApplyURL: "https://acme.example/jobs/1", LocationText: c.locationText, AnchorLocation: c.anchor,
			}
			var v JobVariant
			if c.geocode {
				v = New(geocode.New()).Normalize(&ext, "src", c.srcCountry, "api", "en", time.Now())
			} else {
				v = ExternalToVariant(ext, "src", c.srcCountry, "api", "en", time.Now())
			}
			if want := domain.BuildHardKey("Acme", "Security Guard", c.identityLoc, "x-1|acme.example/jobs/1"); v.HardKey != want {
				t.Errorf("hard key changed: identity location should be %q", c.identityLoc)
			}
			if want := contentHash("x-1", "Security Guard", "Acme", c.identityLoc, "<p>Guard the gate.</p>"); v.ContentHash != want {
				t.Errorf("content hash changed: identity location should be %q", c.identityLoc)
			}
			if v.Region != c.wantRegion {
				t.Errorf("region = %q, want %q", v.Region, c.wantRegion)
			}
			if v.LocationText != c.wantLocation {
				t.Errorf("location text = %q, want %q", v.LocationText, c.wantLocation)
			}
		})
	}
}
