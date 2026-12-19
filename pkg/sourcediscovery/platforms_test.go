package sourcediscovery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func platform(t *testing.T, name string) Platform {
	t.Helper()
	p, ok := PlatformByName(name)
	require.True(t, ok, name)
	return p
}

func TestPlatformTenantFromIndexURLs(t *testing.T) {
	cases := []struct {
		platform, url, want string
	}{
		{"greenhouse", "https://boards.greenhouse.io/acme/jobs/123", "acme"},
		{"greenhouse", "https://job-boards.greenhouse.io/Acme?gh_src=x", "acme"},
		{"greenhouse", "https://boards.greenhouse.io/embed/job_board?for=acme", ""},
		{"lever", "https://jobs.lever.co/acme-co/0b1c", "acme-co"},
		{"ashby", "https://jobs.ashbyhq.com/acme/abc", "acme"},
		{"workable", "https://apply.workable.com/acme/j/84A0BD3697/", "acme"},
		{"workable", "https://apply.workable.com/j/84A0BD3697", ""},
		{"workable", "https://apply.workable.com/", ""},
		{"recruitee", "https://acme.recruitee.com/o/driver", "acme"},
		{"recruitee", "https://recruitee.com/blog", ""},
		{"recruitee", "https://www.recruitee.com/", ""},
		{"recruitee", "https://a.b.recruitee.com/", ""},
		{"manatal", "https://www.careers-page.com/acme-ltd/job/H1", "acme-ltd"},
		{"manatal", "https://www.careers-page.com/api/v1.0/c/acme/jobs/", ""},
		{"breezy", "https://acme.breezy.hr/p/1-electrician", "acme"},
		{"breezy", "https://app.breezy.hr/signin", ""},
		{"teamtailor", "https://acme.teamtailor.com/jobs", "acme"},
		{"teamtailor", "https://www.teamtailor.com/en", ""},
		{"bamboohr", "https://acme.bamboohr.com/careers/12", "acme"},
		{"bamboohr", "https://www.bamboohr.com/careers/list", ""},
		{"zoho_recruit", "https://acme.zohorecruit.com/jobs/Careers", "acme"},
		{"workday", "https://absa.wd3.myworkdayjobs.com/en-US/ABSAcareersite/job/Nairobi/X_R1", "https://absa.wd3.myworkdayjobs.com/ABSAcareersite"},
		{"workday", "https://absa.wd3.myworkdayjobs.com/ABSAcareersite", "https://absa.wd3.myworkdayjobs.com/ABSAcareersite"},
		{"workday", "https://absa.wd3.myworkdayjobs.com/wday/cxs/absa/x/jobs", ""},
		{"workday", "https://myworkdayjobs.com/", ""},
	}
	for _, tc := range cases {
		t.Run(tc.platform+" "+tc.url, func(t *testing.T) {
			require.Equal(t, tc.want, platform(t, tc.platform).Tenant(mustURL(t, tc.url)))
		})
	}
}

// fixtureServer serves testdata files at the path of each platform's
// sample URL, so Sample is exercised through a real robots-respecting
// httpx client.
func fixtureServer(t *testing.T, robots string, files map[string]string) (*httptest.Server, func(string) string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte(robots))
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/")
		file, ok := files[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	// https://host/path?q → {srv}/host/path?q
	rewrite := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return raw
		}
		out := srv.URL + "/" + u.Host + u.Path
		if u.RawQuery != "" {
			out += "?" + u.RawQuery
		}
		return out
	}
	return srv, rewrite
}

func testFetcher() *httpx.Client {
	return httpx.NewClient(5*time.Second, "opportunities-bot/2.0").HonourCrawlDelay()
}

func TestPlatformSamplesReadTheBoardFeed(t *testing.T) {
	files := map[string]string{
		"boards-api.greenhouse.io/v1/boards/acme/jobs":                 "greenhouse.json",
		"api.lever.co/v0/postings/acme":                                "lever.json",
		"api.ashbyhq.com/posting-api/job-board/acme":                   "ashby.json",
		"apply.workable.com/api/v1/widget/accounts/acme":               "workable.json",
		"acme.recruitee.com/api/offers/":                               "recruitee.json",
		"www.careers-page.com/api/v1.0/c/acme/jobs/":                   "manatal.json",
		"acme.breezy.hr/json":                                          "breezy.json",
		"acme.teamtailor.com/jobs.rss":                                 "teamtailor.rss",
		"acme.bamboohr.com/careers/list":                               "bamboohr.json",
		"acme.zohorecruit.com/jobs/Careers":                            "zoho.html",
		"absa.wd3.myworkdayjobs.com/wday/cxs/absa/ABSAcareersite/jobs": "workday.json",
	}
	_, rewrite := fixtureServer(t, "User-agent: *\nDisallow:\n", files)

	cases := []struct {
		platform  string
		tenant    string
		jobs      int
		located   int
		countries map[string]int
	}{
		{"greenhouse", "acme", 3, 3, map[string]int{"DE": 1, "KE": 1, "UG": 1}},
		{"lever", "acme", 2, 2, map[string]int{"KE": 1, "US": 1}},
		{"ashby", "acme", 2, 2, map[string]int{"GB": 1, "RW": 1}},
		{"workable", "acme", 3, 3, map[string]int{"TZ": 1, "KE": 1, "US": 1}},
		{"recruitee", "acme", 2, 2, map[string]int{"KE": 1, "NL": 1}},
		{"manatal", "acme", 2, 1, map[string]int{"UG": 1}},
		{"breezy", "acme", 3, 3, map[string]int{"ET": 2, "IN": 1}},
		{"teamtailor", "acme", 3, 2, map[string]int{"TZ": 2}},
		{"bamboohr", "acme", 2, 2, map[string]int{"NG": 2}},
		{"zoho_recruit", "acme", 2, 2, map[string]int{"IN": 1, "KE": 1}},
		{"workday", "https://absa.wd3.myworkdayjobs.com/ABSAcareersite", 3, 2, map[string]int{"KE": 2}},
	}
	for _, tc := range cases {
		t.Run(tc.platform, func(t *testing.T) {
			jobs, err := platform(t, tc.platform).Sample(context.Background(), testFetcher(), rewrite, tc.tenant)
			require.NoError(t, err)
			s := Summarize(jobs)
			require.Equal(t, tc.jobs, s.Jobs)
			require.Equal(t, tc.located, s.Located)
			require.Equal(t, tc.countries, s.Countries)
			for _, j := range jobs {
				require.NotEmpty(t, j.Title)
			}
		})
	}
}

func TestPlatformSampleMissingBoardIsNoBoard(t *testing.T) {
	_, rewrite := fixtureServer(t, "User-agent: *\nDisallow:\n", map[string]string{
		"apply.workable.com/api/v1/widget/accounts/notjson": "zoho.html",
	})
	for _, tc := range []struct{ platform, tenant string }{
		{"workable", "gone"},    // 404
		{"workable", "notjson"}, // HTML where JSON was expected
		{"breezy", "gone"},
		{"zoho_recruit", "gone"},
		{"teamtailor", "gone"},
	} {
		t.Run(tc.platform+"/"+tc.tenant, func(t *testing.T) {
			_, err := platform(t, tc.platform).Sample(context.Background(), testFetcher(), rewrite, tc.tenant)
			require.ErrorIs(t, err, ErrNoBoard)
		})
	}
}

func TestZohoJobsSkipUnpublished(t *testing.T) {
	b, err := os.ReadFile("testdata/zoho.html")
	require.NoError(t, err)
	jobs, err := parseZohoJobs(b, "https://acme.zohorecruit.com")
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	require.Equal(t, "https://acme.zohorecruit.com/jobs/Careers/101", jobs[0].URL)
}

func TestPlatformProposals(t *testing.T) {
	cases := []struct {
		platform, tenant string
		typ              domain.SourceType
		base, listing    string
		recipe           bool
	}{
		{"greenhouse", "acme", domain.SourceAPI, "https://boards-api.greenhouse.io/v1/boards/acme", "", true},
		{"lever", "acme", domain.SourceAPI, "https://api.lever.co/v0/postings/acme", "", true},
		{"ashby", "acme", domain.SourceAPI, "https://api.ashbyhq.com/posting-api/job-board/acme", "", true},
		{"workable", "acme", domain.SourceAPI, "https://apply.workable.com/acme", "", true},
		{"recruitee", "acme", domain.SourceAPI, "https://acme.recruitee.com", "", true},
		{"manatal", "acme", domain.SourceAPI, "https://www.careers-page.com/acme", "", true},
		{"breezy", "acme", domain.SourceSitemap, "https://acme.breezy.hr", "", false},
		{"teamtailor", "acme", domain.SourceSitemap, "https://acme.teamtailor.com", "", false},
		{"bamboohr", "acme", domain.SourceGenericHTML, "https://acme.bamboohr.com", "/careers", false},
		{"zoho_recruit", "acme", domain.SourceGenericHTML, "https://acme.zohorecruit.com", "/jobs/Careers", false},
		{"workday", "https://absa.wd3.myworkdayjobs.com/ABSAcareersite", domain.SourceWorkday, "https://absa.wd3.myworkdayjobs.com/ABSAcareersite", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.platform, func(t *testing.T) {
			p := platform(t, tc.platform)
			prop, err := p.Propose(tc.tenant)
			require.NoError(t, err)
			require.Equal(t, tc.typ, prop.Type)
			require.Equal(t, tc.base, prop.BaseURL)
			require.Equal(t, tc.listing, prop.ListingPath)
			require.Equal(t, tc.recipe, prop.Recipe != nil)
			require.Equal(t, tc.recipe, p.Filtered, "a board recipe filters to Africa; other engines do not")
			require.True(t, domain.IsKnownSourceType(prop.Type))
		})
	}
}

// fixtureGetter serves one recipe endpoint from a testdata file.
type fixtureGetter struct {
	t     *testing.T
	file  string
	asked []string
}

func (f *fixtureGetter) Get(_ context.Context, u string) ([]byte, int, error) {
	f.asked = append(f.asked, u)
	b, err := os.ReadFile(filepath.Join("testdata", f.file))
	require.NoError(f.t, err)
	return b, http.StatusOK, nil
}

// Each board recipe extracts the fixture's listings and keeps only the
// African ones (location_filter: africa).
func TestBoardRecipesExtractAfricanListings(t *testing.T) {
	cases := []struct {
		platform, file, endpoint string
		titles                   []string
		applyPrefix              string
	}{
		{"greenhouse", "greenhouse.json", "https://boards-api.greenhouse.io/v1/boards/acme/jobs?content=true",
			[]string{"Field Sales Agent", "Warehouse Supervisor"}, "https://job-boards.greenhouse.io/acme/jobs/"},
		{"lever", "lever.json", "https://api.lever.co/v0/postings/acme?mode=json", []string{"Driver"}, "https://jobs.lever.co/acme/"},
		{"ashby", "ashby.json", "https://api.ashbyhq.com/posting-api/job-board/acme?includeCompensation=true", []string{"Nurse"}, "https://jobs.ashbyhq.com/acme/"},
		{"workable", "workable.json", "https://apply.workable.com/api/v1/widget/accounts/acme?details=true", []string{"Cook", "Watchman"}, "https://apply.workable.com/j/"},
		{"recruitee", "recruitee.json", "https://acme.recruitee.com/api/offers/", []string{"Farm Supervisor"}, "https://acme.recruitee.com/o/"},
		{"manatal", "manatal.json", "https://www.careers-page.com/api/v1.0/c/acme/jobs/", []string{"House Help"}, "https://www.careers-page.com/acme/job/H"},
	}
	for _, tc := range cases {
		t.Run(tc.platform, func(t *testing.T) {
			prop, err := platform(t, tc.platform).Propose("acme")
			require.NoError(t, err)
			require.Empty(t, prop.Recipe.List.Tenants, "a board recipe names one board")
			f := &fixtureGetter{t: t, file: tc.file}
			ex := recipe.NewExecutor(prop.Recipe, f)
			src := domain.Source{BaseURL: prop.BaseURL, Kinds: []string{"job"}}
			items, _, _, _, _, err := ex.Page(context.Background(), src, recipe.PageState{})
			require.NoError(t, err)
			require.NotEmpty(t, f.asked)
			require.True(t, strings.HasPrefix(f.asked[0], tc.endpoint), "asked %s", f.asked[0])
			var titles []string
			for _, it := range items {
				titles = append(titles, it.Title)
				require.True(t, strings.HasPrefix(it.ApplyURL, tc.applyPrefix), it.ApplyURL)
				require.NotEmpty(t, it.IssuingEntity)
				require.NotEmpty(t, it.Description)
			}
			require.ElementsMatch(t, tc.titles, titles)
		})
	}
}

func TestBoardRecipeEscapesTheTenant(t *testing.T) {
	rec, err := boardRecipe("workable", `ac"me`, `Ac"me`)
	require.NoError(t, err)
	require.Contains(t, rec.List.Endpoint, `ac"me`)
	require.Equal(t, `Ac"me`, rec.Detail.IssuingEntity.Const)
}
