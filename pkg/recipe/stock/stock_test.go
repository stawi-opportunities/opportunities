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
		// The newest pages of a board's own listing (an archive of 26k
		// expired posts behind them), and Jobweb's homepage (its
		// Crawl-delay of 60s rules out walking its sitemap).
		"corporatestaffing-co-ke": "https://www.corporatestaffing.co.ke",
		"jobwebkenya":             "https://jobwebkenya.com",
		// The newest 100 posts of a WordPress board with a 120s
		// Crawl-delay: one request a pass.
		"opportunitiesforyoungkenyans": "https://opportunitiesforyoungkenyans.co.ke",
		// Its informal-heavy categories, read the same way.
		"corporatestaffing-co-ke-category": "https://www.corporatestaffing.co.ke/category/driver-jobs-in-kenya/",
		// Uganda PSC's advert list: its populated layout has never been
		// seen (the list was empty when added), so a pass never vouches
		// for the whole board.
		"psc-uganda": "https://vacancies.psc.go.ug",
		// Kenya PSC's advert table: one page with no per-advert page, so
		// an empty table between rounds (or a changed layout) must take
		// nothing down.
		"psc-kenya": "https://psckjobs.go.ke",
		// Sources batch 5: Mabumbe's newest 1,000 posts of some 9,500
		// (max_pages), and KEMRI's one unpaginated vacancy table, which
		// empties between recruitment rounds.
		"mabumbe-jobs":       "https://jobs.mabumbe.com",
		"kemri-erecruitment": "https://erecruitment.kemri.go.ke:7070",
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

// A real Himalayas page (2026-11-30, excerpts trimmed): Himalayas was
// crawled before the Africa filter, so every listing is kept (Africa first,
// not only), and locationRestrictions, a list of countries, reads as one
// "; "-joined location.
func TestHimalayasKeepsEveryListingOnARealPage(t *testing.T) {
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
	require.Len(t, kept, 20, "the listings restricted to countries outside Africa are kept too")
	arab := "Algeria; Bahrain; Comoros; Djibouti; Egypt; Iraq; Jordan; Kuwait; Lebanon; Libya; Mauritania; Morocco; Oman; Qatar; Saudi Arabia; Somalia; Sudan; Syrian Arab Republic; Tunisia; United Arab Emirates; Yemen"
	require.Contains(t, kept, "Kenya")
	require.Contains(t, kept, arab)
}

// Africa first, not only: a location filter must not drop the listings of a
// board crawled before the filter existed (they are live and would stop
// being sighted). RemoteOK, Jobicy and Himalayas carry no filter; the
// Greenhouse tenants crawled before it (jumia, moniepoint, branch) skip
// it, while the tenants added for Africa stay filtered.
func TestStockRecipesKeepListingsOfBoardsCrawledBeforeTheAfricaFilter(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	for _, name := range []string{"remoteok", "jobicy", "himalayas", "arbeitnow"} {
		rec := Get(name)
		require.NotNil(t, rec, name)
		require.Emptyf(t, rec.List.LocationFilter, "%s: list.location_filter", name)
	}
	gh := Get("greenhouse-africa")
	require.NotNil(t, gh)
	require.Equal(t, recipe.LocationFilterAfrica, gh.List.LocationFilter)
	for _, tenant := range []string{"jumia", "moniepoint", "branch"} {
		require.Containsf(t, gh.List.LocationFilterSkip, tenant, "greenhouse tenant %s was crawled before the filter", tenant)
	}
	for _, tenant := range gh.List.LocationFilterSkip {
		require.Containsf(t, gh.List.Tenants, tenant, "skipped tenant %s is not crawled", tenant)
	}
	for _, tenant := range []string{"givedirectly", "acumen", "alxafrica", "flyzipline", "ozow", "luno"} {
		require.NotContainsf(t, gh.List.LocationFilterSkip, tenant, "tenant %s was added for Africa and stays filtered", tenant)
	}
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
