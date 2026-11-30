package locale

import (
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/market"
)

// Every country of an African labour-market region is African by the one
// list (market.AfricaCountries), and so is every country of the launch
// market.
func TestAfricanRegionsAgreeWithTheMarket(t *testing.T) {
	for country, region := range regionByCountry {
		if len(region) > 7 && string(region[len(region)-7:]) == "_africa" && !market.IsAfrica(country) {
			t.Errorf("%s (%s) is missing from market.AfricaCountries", country, region)
		}
		if market.IsAfrica(country) && (len(region) <= 7 || string(region[len(region)-7:]) != "_africa") {
			t.Errorf("%s is African but its region is %s", country, region)
		}
	}
	for _, cc := range market.Countries() {
		if !IsAfrican(cc) {
			t.Errorf("launch market country %s is not African", cc)
		}
	}
}
