package seeds

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/oracleorc"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
)

// The health sector seeds (owner's request of 2026-12-04 for doctors,
// nurses and health workers worldwide, Africa first): each names its
// employer, says whether it is crawled (a source whose terms are still
// being decided is paused), keeps the 12h floor, names a stock recipe that
// exists when it needs one, and an Oracle career site outside the launch
// market is crawled worldwide, else the market filter would keep nothing.
func TestHealthSectorSeeds(t *testing.T) {
	require.NoError(t, stock.LoadDir(repoRecipesDir))
	raw, err := os.ReadFile(filepath.Join(repoSeedsDir, "sectors", "health.json"))
	require.NoError(t, err)
	var entries []SeedEntry
	require.NoError(t, json.Unmarshal(raw, &entries))
	require.NotEmpty(t, entries)

	for _, e := range entries {
		t.Run(e.BaseURL, func(t *testing.T) {
			require.NotEmpty(t, e.Name)
			require.Contains(t, []string{"active", "paused"}, e.Status, "explicit status")
			require.GreaterOrEqual(t, e.CrawlIntervalSec, 12*3600)
			require.Equal(t, []string{"job"}, e.Kinds)
			switch e.SourceType {
			case domain.SourceGenericHTML, domain.SourceSitemap:
				require.NotEmpty(t, e.Recipe)
				require.NotNil(t, stock.Get(e.Recipe), e.Recipe)
			case domain.SourceOracleORC:
				b, err := oracleorc.ParseBoard(e.BaseURL)
				require.NoError(t, err)
				if e.Region == "mena" {
					require.True(t, b.Worldwide(), "a Gulf career site must be on the worldwide list")
				}
			}
		})
	}
}
