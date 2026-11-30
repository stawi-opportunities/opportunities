package stock

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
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

// Which stock recipes read a window of the newest postings rather than the
// whole board (checked 2026-11-30): RemoteOK's API answers its latest 100,
// Jobicy at most 50, the ReliefWeb recipe the latest 500 per country. Their
// passes are never complete, so they are never reconciled. The others list
// the whole board (Greenhouse boards, the MyJobMag job sitemaps, paginated
// APIs and listings), and whether a pass of theirs is complete is decided
// by its pagination.
func TestStockRecipesWindowFeeds(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	window := map[string]string{ // recipe -> a seeded base URL
		"remoteok":           "https://remoteok.com",
		"jobicy":             "https://jobicy.com",
		"reliefweb-api-jobs": "https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=KEN",
		"himalayas":          "https://himalayas.app",
	}
	for _, name := range Names() {
		rec := Get(name)
		require.NotNil(t, rec, name)
		base, isWindow := window[name]
		if !isWindow {
			base = "https://board.example.org"
		}
		require.Equal(t, isWindow, rec.List.Window, "%s: list.window", name)
		require.Equal(t, isWindow, rec.WindowFeed(base), "%s: WindowFeed", name)
	}
}

// The reviewer's case, on a real Himalayas page (2026-11-30, excerpts
// trimmed): locationRestrictions is a list of countries. A listing
// restricted to countries outside Africa (US, Brazil, Netherlands, Latin
// America) is dropped; one open to an African country (alone or in a
// list) or unrestricted (worldwide) is kept.
func TestHimalayasAfricaFilterOnARealPage(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	page, err := os.ReadFile("testdata/himalayas-page.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(page) }))
	defer srv.Close()
	rec := *Get("himalayas")
	rec.List.Endpoint = srv.URL + "/jobs/api"
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, _, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	var kept []string
	for _, it := range items {
		kept = append(kept, it.LocationText)
	}
	arab := "Algeria; Bahrain; Comoros; Djibouti; Egypt; Iraq; Jordan; Kuwait; Lebanon; Libya; Mauritania; Morocco; Oman; Qatar; Saudi Arabia; Somalia; Sudan; Syrian Arab Republic; Tunisia; United Arab Emirates; Yemen"
	require.ElementsMatch(t, []string{"Kenya", arab, "", "", "", ""}, kept,
		"Kenya, an Arab-world list naming African countries and the four worldwide roles; 14 restricted elsewhere are dropped")
}

// No bundled recipe lists a board whose terms forbid collection (One Acre
// Fund's Greenhouse boards were dropped for that), so a seed never installs
// one again. The crawler would refuse the fetch anyway; this keeps the list
// honest.
func TestRepoStockRecipesListNoTermsForbiddenBoard(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	for _, name := range Names() {
		rec := Get(name)
		require.Falsef(t, crawlpolicy.TermsForbidden(rec.List.Endpoint), "%s: endpoint %s", name, rec.List.Endpoint)
		for _, tenant := range rec.List.Tenants {
			u := strings.ReplaceAll(rec.List.Endpoint, "{tenant}", tenant)
			require.Falsef(t, crawlpolicy.TermsForbidden(u), "%s: tenant %q (%s): its terms forbid collection", name, tenant, u)
		}
	}
}
