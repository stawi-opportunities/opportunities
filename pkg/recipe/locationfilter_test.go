package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// The "africa" location filter keeps roles located in Africa and remote
// roles open to it; a role tied to another market, or with no usable
// location, is dropped (a US-only Greenhouse tenant does not flood in).
func TestAfricaLocationFilter(t *testing.T) {
	cases := map[string]bool{
		"Nairobi, Kenya":             true,
		"Lagos":                      true,
		"Johannesburg, South Africa": true,
		"Kigali, Rwanda":             true,
		"Remote":                     true,
		"Remote - Worldwide":         true,
		"Anywhere":                   true,
		"Remote (EMEA)":              true,
		"Remote, Africa":             true,
		"Pan-Africa":                 true,
		"Remote, US":                 false,
		"Remote - United States":     false,
		"San Francisco, CA":          false,
		"Remote - Europe":            false,
		"Remote (Americas)":          false,
		"London, United Kingdom":     false,
		"":                           false,
		"Multiple locations":         false,
	}
	r := &Recipe{List: ListRule{LocationFilter: LocationFilterAfrica}}
	for loc, want := range cases {
		assert.Equal(t, want, r.keepForMarket(domain.ExternalOpportunity{LocationText: loc}, ""), loc)
	}
	// An anchor country decides when present.
	assert.True(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: "HQ", AnchorLocation: &domain.Location{Country: "GH"}}, ""))
	assert.False(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: "Remote", AnchorLocation: &domain.Location{Country: "US"}}, ""))
	// No filter keeps everything.
	assert.True(t, (&Recipe{}).keepForMarket(domain.ExternalOpportunity{LocationText: "Remote, US"}, ""))
}

// East African secondary towns and camps, DR Congo spellings, Seychelles
// and remote roles in East Africa Time are recognised as African.
func TestAfricaLocationFilterEastAfricanPlaces(t *testing.T) {
	r := &Recipe{List: ListRule{LocationFilter: LocationFilterAfrica}}
	for _, loc := range []string{
		"Kakamega", "Bungoma", "Busia", "Thika", "Machakos", "Gulu", "Lira", "Mbale", "Masaka",
		"Zanzibar", "Mbeya", "Iringa", "Morogoro", "Huye", "Rubavu", "Musanze", "Gitega", "Ngozi",
		"Bahir Dar", "Mekelle", "Hawassa", "Dire Dawa", "Kakuma", "Dadaab", "Garissa", "Malakal",
		"Wau", "Bor", "Kismayo", "Baidoa", "Garowe", "Bukavu", "Bunia", "Goma",
		"Congo, Democratic Republic of the", "LUKULA AU KONGO CENTRAL", "Victoria, Seychelles",
		"Remote (EAT)", "Remote, UTC+3", "Remote - GMT+3", "Remote (UTC+03:00)", "Africa (UTC+3)",
	} {
		assert.True(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: loc}, ""), loc)
	}
	// UTC+3 is also Moscow, Istanbul and Riyadh: it counts only beside a
	// remote arrangement with nothing else named.
	for _, loc := range []string{
		"Moscow (UTC+3)", "Remote, Eastern Europe (UTC+3)", "Istanbul, UTC+3", "Remote - Saudi Arabia (GMT+3)", "UTC+3",
	} {
		assert.False(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: loc}, ""), loc)
	}
}

// An African employer's listing whose location is not recognised at all (a
// small town, "Countries of Operations") is kept for the tenants (or "*")
// in location_keep_unknown, and dropped for the others; a listing placed
// elsewhere is dropped for every tenant.
func TestAfricaLocationFilterKeepUnknown(t *testing.T) {
	r := &Recipe{List: ListRule{LocationFilter: LocationFilterAfrica, LocationKeepUnknown: []string{"givedirectly"}}}
	for _, loc := range []string{"Rukanga", "Countries of Operations", ""} {
		assert.True(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: loc}, "givedirectly"), loc)
		assert.False(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: loc}, "branch"), loc)
	}
	assert.False(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: "Remote, US"}, "givedirectly"))
	assert.False(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: "London"}, "givedirectly"))
	all := &Recipe{List: ListRule{LocationFilter: LocationFilterAfrica, LocationKeepUnknown: []string{"*"}}}
	assert.True(t, all.keepForMarket(domain.ExternalOpportunity{LocationText: "Ondo State"}, "m-kopa"))
}

// A tenant on location_filter_skip (a board crawled before the filter was
// added) keeps its listings elsewhere; the other tenants are filtered.
func TestAfricaLocationFilterSkipsTenantsCrawledBefore(t *testing.T) {
	r := &Recipe{List: ListRule{
		LocationFilter:     LocationFilterAfrica,
		Tenants:            []string{"branch", "luno"},
		LocationFilterSkip: []string{"Branch"},
	}}
	cases := []struct {
		tenant, loc string
		want        bool
	}{
		{"branch", "San Francisco, CA", true},
		{"branch", "Remote, US", true},
		{"branch", "Nairobi, Kenya", true},
		{"luno", "London, United Kingdom", false},
		{"luno", "Cape Town, South Africa", true},
		{"", "San Francisco, CA", false}, // a single-board recipe has no tenant to skip
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, r.keepForMarket(domain.ExternalOpportunity{LocationText: tc.loc}, tc.tenant), tc.tenant+" "+tc.loc)
	}
}
