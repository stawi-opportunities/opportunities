package recipe

import (
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// LocationFilterAfrica keeps listings located in Africa or remote roles
// open to it (ListRule.LocationFilter).
const LocationFilterAfrica = "africa"

// keepForMarket applies the recipe's location filter to a built listing.
func (r *Recipe) keepForMarket(opp domain.ExternalOpportunity) bool {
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
	return locale.AfricaEligible(opp.LocationText, country)
}
