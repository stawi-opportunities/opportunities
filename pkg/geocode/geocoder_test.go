package geocode

import (
	"strings"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestGeocode_KnownCity(t *testing.T) {
	g := New()
	loc, ok := g.Lookup("Nairobi", "KE")
	if !ok {
		t.Fatal("expected Nairobi/KE to resolve")
	}
	if loc.Lat < -2 || loc.Lat > 0 || loc.Lon < 36 || loc.Lon > 38 {
		t.Errorf("Nairobi coords look wrong: %+v", loc)
	}
}

func TestGeocode_Miss(t *testing.T) {
	g := New()
	if _, ok := g.Lookup("Atlantis", ""); ok {
		t.Fatal("Atlantis should not resolve")
	}
}

func TestGeocode_CaseInsensitive(t *testing.T) {
	g := New()
	if _, ok := g.Lookup("nAirObI", "KE"); !ok {
		t.Fatal("expected case-insensitive match")
	}
}

// TestEnrich_PopulatesCoords confirms that a record carrying a
// recognised city but no coordinates gets Lat/Lon filled in.
func TestEnrich_PopulatesCoords(t *testing.T) {
	g := New()
	opp := &domain.ExternalOpportunity{
		AnchorLocation: &domain.Location{City: "Nairobi", Country: "KE"},
	}
	g.Enrich(opp)
	if !opp.AnchorLocation.HasCoords() {
		t.Fatal("expected coords to be populated")
	}
}

// TestEnrich_RespectsExistingCoords verifies that a caller-supplied
// (Lat, Lon) survives the Enrich pass — extraction wins over the
// gazetteer when both are available.
func TestEnrich_RespectsExistingCoords(t *testing.T) {
	g := New()
	opp := &domain.ExternalOpportunity{
		AnchorLocation: &domain.Location{
			City:    "Nairobi",
			Country: "KE",
			Lat:     -1.0,
			Lon:     36.0,
		},
	}
	g.Enrich(opp)
	if opp.AnchorLocation.Lat != -1.0 || opp.AnchorLocation.Lon != 36.0 {
		t.Errorf("expected existing coords preserved, got %+v", opp.AnchorLocation)
	}
}

// TestEnrich_NilAnchor short-circuits cleanly. A valid record can
// omit AnchorLocation entirely (global opportunity); Enrich must
// not panic.
func TestEnrich_NilAnchor(t *testing.T) {
	g := New()
	opp := &domain.ExternalOpportunity{}
	g.Enrich(opp) // must not panic
}

// TestEnrich_UnknownCity leaves coords zero. The downstream radius
// query will skip this record from "near me" results, which is the
// correct behaviour.
func TestEnrich_UnknownCity(t *testing.T) {
	g := New()
	opp := &domain.ExternalOpportunity{
		AnchorLocation: &domain.Location{City: "Atlantis", Country: "XX"},
	}
	g.Enrich(opp)
	if opp.AnchorLocation.HasCoords() {
		t.Errorf("unknown city should not produce coords, got %+v", opp.AnchorLocation)
	}
}

func TestLookupUnique(t *testing.T) {
	g := New()
	if _, ok := g.LookupUnique("Nairobi"); !ok {
		t.Error("Nairobi is held by one country: want a hit")
	}
	if _, ok := g.LookupUnique("Nowhereville"); ok {
		t.Error("unknown city: want no hit")
	}
	// A name two countries share is not unique, whichever came first.
	g.byCity["springfield"] = domain.Location{City: "Springfield", Country: "US"}
	g.countriesOf["springfield"] = map[string]struct{}{"US": {}, "GB": {}}
	if _, ok := g.LookupUnique("Springfield"); ok {
		t.Error("Springfield is in two countries: want no hit")
	}
}

func TestRegionName(t *testing.T) {
	cases := []struct {
		name, country, city, region, want string
	}{
		{"geonames code of the city", "MW", "Lilongwe", "09", "Central Region"},
		{"iso code of the city", "ZA", "Johannesburg", "GP", "Gauteng"},
		{"numeric code of the city", "NG", "Abuja", "16", "Federal Capital Territory"},
		{"lagos", "NG", "Lagos", "LA", "Lagos"},
		{"kano", "NG", "Kano", "KN", "Kano"},
		{"kampala", "UG", "Kampala", "C", "Central Region"},
		{"doha", "QA", "Doha", "DA", "Doha"},
		{"abu dhabi", "AE", "Abu Dhabi", "AZ", "Abu Dhabi"},
		{"nairobi", "KE", "Nairobi", "30", "Nairobi"},
		{"case-insensitive city and country", "ke", "nairobi", "30", "Nairobi"},
		{"name already stored", "ZA", "Johannesburg", "Gauteng", "Gauteng"},
		{"city-state has no region", "SG", "Singapore", "01", ""},
		{"code shared by the country's cities, city unknown", "ZA", "", "GP", "Gauteng"},
		{"bucket", "MW", "", "southern_africa", ""},
		{"bucket with a city", "NG", "Lagos", "west_africa", ""},
		{"unknown short code", "KE", "Thika", "13", ""},
		{"unknown upper code", "NG", "Jos", "PL", ""},
		{"geonames long code", "GR", "Patras", "ESYE23", ""},
		{"real name kept", "KE", "Thika", "Kiambu", "Kiambu"},
		{"real short name kept", "NG", "", "Ogun State", "Ogun State"},
		{"three-letter state oyo", "NG", "Ibadan", "Oyo", "Oyo"},
		{"three-letter state edo", "NG", "Benin City", "Edo", "Edo"},
		{"three-letter state imo", "NG", "", "Imo", "Imo"},
		{"city-province code alone maps to nothing", "CD", "", "BC", ""},
		{"city-province code of its city", "CD", "Kinshasa", "BC", "Kinshasa"},
		{"blank", "KE", "Nairobi", "  ", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RegionName(c.country, c.city, c.region); got != c.want {
				t.Errorf("RegionName(%q, %q, %q) = %q, want %q", c.country, c.city, c.region, got, c.want)
			}
		})
	}
}

// Every gazetteer row carries an admin-1 name column; a blank one is a
// deliberate city-state (no subdivision worth showing).
func TestGazetteer_EveryRowHasARegionNameColumn(t *testing.T) {
	cityStates := map[string]bool{"Hong Kong|HK": true, "Singapore|SG": true, "Kuwait City|KW": true,
		"Male|MV": true, "Victoria|SC": true, "San Juan|PR": true}
	for i, line := range strings.Split(strings.TrimSpace(citiesTSV), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 7 {
			t.Fatalf("row %d %q: want 7 columns, got %d", i+1, line, len(parts))
		}
		key := parts[0] + "|" + parts[1]
		if strings.TrimSpace(parts[6]) == "" && !cityStates[key] {
			t.Errorf("row %d %s: no region name", i+1, key)
		}
		if cityStates[key] && parts[6] != "" {
			t.Errorf("row %d %s: city-state should have no region name", i+1, key)
		}
	}
}

// Enrich keeps filling the stored region with the gazetteer's code: the
// code can end up in a synthesized location text, which is part of the
// listing's hard key, so it must not change. Display goes through
// RegionName.
func TestEnrich_FillsRegionCode(t *testing.T) {
	opp := &domain.ExternalOpportunity{AnchorLocation: &domain.Location{City: "Lilongwe", Country: "MW"}}
	New().Enrich(opp)
	if opp.AnchorLocation.Region != "09" {
		t.Fatalf("region = %q, want the gazetteer code 09", opp.AnchorLocation.Region)
	}
}
