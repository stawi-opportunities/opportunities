package jobqueue

import (
	"strings"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// The upsert's placeholder-region clause spells the domain's placeholder
// names; keep them in step.
func TestStaleRegionSQLCoversEveryPlaceholder(t *testing.T) {
	for _, code := range domain.PlaceholderCountryCodes() {
		name := strings.ToLower(domain.PlaceholderCountryName(code))
		if !strings.Contains(staleRegionSQL, "'"+name+"'") {
			t.Errorf("staleRegionSQL misses placeholder %s (%s)", code, name)
		}
	}
}
