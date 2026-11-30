package stock

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

const repoDir = "../../../definitions/stock-recipes"

// Every bundled recipe loads and validates, so the crawler starts.
func TestRepoStockRecipesLoad(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	for _, name := range []string{
		"myjobmag-co-ke-sitemap", "myjobmag-com-sitemap", "myjobmag-co-za-sitemap",
		"reliefweb-api-jobs", "greenhouse-africa",
	} {
		require.NotNilf(t, Get(name), "stock recipe %q", name)
	}
}

// A recipe with an absolute list endpoint is installed on any source of
// that host that has no recipe yet (LookupByBaseURL). Two such recipes on
// one host would make the choice depend on directory order.
func TestRepoStockRecipesHostsAreUnique(t *testing.T) {
	entries, err := os.ReadDir(repoDir)
	require.NoError(t, err)
	owner := map[string]string{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, e.Name())) //nolint:gosec // repo fixture
		require.NoError(t, err)
		var rec recipe.Recipe
		require.NoError(t, json.Unmarshal(raw, &rec), e.Name())
		host := strings.TrimPrefix(hostOf(rec.List.Endpoint), "www.")
		if host == "" {
			continue
		}
		if prev, ok := owner[host]; ok {
			t.Fatalf("host %s is claimed by both %s and %s", host, prev, e.Name())
		}
		owner[host] = e.Name()
	}
}

// The sitemap recipes read the job sitemap and pace their host.
func TestSitemapRecipesArePaced(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	for _, name := range []string{"myjobmag-co-ke-sitemap", "myjobmag-com-sitemap", "myjobmag-co-za-sitemap"} {
		rec := Get(name)
		require.NotNil(t, rec)
		require.Equal(t, "sitemap", rec.List.Mode, name)
		require.Equal(t, "/job/", rec.List.LinkPattern, name)
		require.Positive(t, rec.List.Pagination.MaxPages, "%s: an uncapped sitemap pass re-reads expired listings", name)
		require.GreaterOrEqual(t, rec.List.Pagination.DelayMs, 1000, name)
	}
}

// ReliefWeb's API only answers an approved appname; the owner requested
// "stawicv".
func TestReliefWebUsesTheRequestedAppname(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	rec := Get("reliefweb-api-jobs")
	require.NotNil(t, rec)
	require.Equal(t, "stawicv", rec.List.Params["appname"])
}
