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
		assert.Equal(t, want, r.keepForMarket(domain.ExternalOpportunity{LocationText: loc}), loc)
	}
	// An anchor country decides when present.
	assert.True(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: "HQ", AnchorLocation: &domain.Location{Country: "GH"}}))
	assert.False(t, r.keepForMarket(domain.ExternalOpportunity{LocationText: "Remote", AnchorLocation: &domain.Location{Country: "US"}}))
	// No filter keeps everything.
	assert.True(t, (&Recipe{}).keepForMarket(domain.ExternalOpportunity{LocationText: "Remote, US"}))
}
