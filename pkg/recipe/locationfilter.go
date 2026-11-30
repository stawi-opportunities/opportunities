package recipe

import (
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// LocationFilterAfrica keeps listings located in Africa or remote roles
// open to it (ListRule.LocationFilter).
const LocationFilterAfrica = "africa"

// keepForMarket applies the recipe's location filter to a listing built
// from tenant's board ("" outside multi-tenant recipes).
func (r *Recipe) keepForMarket(opp domain.ExternalOpportunity, tenant string) bool {
	if r.List.LocationFilter != LocationFilterAfrica {
		return true
	}
	country := ""
	if opp.AnchorLocation != nil {
		country = opp.AnchorLocation.Country
	}
	// A remote role with no location restriction is open to anyone.
	if opp.Remote && country == "" && strings.TrimSpace(opp.LocationText) == "" {
		return true
	}
	eligible, known := locale.AfricaMatch(opp.LocationText, country)
	if !known && r.keepsUnknown(tenant) {
		return true
	}
	return eligible
}

func (r *Recipe) keepsUnknown(tenant string) bool {
	for _, t := range r.List.LocationKeepUnknown {
		if t == "*" || (tenant != "" && strings.EqualFold(t, tenant)) {
			return true
		}
	}
	return false
}
