package stock

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// runPages drives an executor from the first page until it reports done.
func runPages(t *testing.T, e *recipe.Executor, src domain.Source) []domain.ExternalOpportunity {
	t.Helper()
	var all []domain.ExternalOpportunity
	st := recipe.PageState{}
	for range 100 {
		items, _, _, next, done, err := e.Page(context.Background(), src, st)
		require.NoError(t, err)
		all = append(all, items...)
		if done {
			return all
		}
		st = next
	}
	t.Fatal("the crawl never ended")
	return nil
}

func newTestExecutor(rec *recipe.Recipe) *recipe.Executor {
	return recipe.NewExecutor(rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
}

// Tanzania's public service recruitment portal (Ajira, PSRS) reads its
// vacancies from a public GraphQL API: the portal's own vacancies page
// posts getVacancies to /candidates/graphql unauthenticated. The recipe asks
// the same query for the duties and qualifications too (what the portal's
// advert page shows), so one request reads the board. The fixture is the
// real response of 2026-12-02: 9 adverts, one closed two days earlier.
// getVacancies is every advert the portal holds open (and recently
// closed), so a pass is complete; a closed advert is not a listing.
func TestAjiraRecipeReadsTheWholeBoardByGraphQL(t *testing.T) {
	fixture, err := os.ReadFile("testdata/ajira-getvacancies.json")
	require.NoError(t, err)

	cases := []struct {
		name      string
		response  string
		status    int
		wantItems int
		wantTrunc string
		wantErr   bool
	}{
		{name: "the real board: open adverts, complete", response: string(fixture), status: 200, wantItems: 8},
		{name: "no adverts: an empty pass, nothing observed", response: `{"data":{"getVacancies":[]}}`, status: 200},
		{
			name:      "errors beside partial data: truncated, never reconciled",
			response:  `{"errors":[{"message":"timeout"}],"data":{"getVacancies":[]}}`,
			status:    200,
			wantTrunc: recipe.TruncatedResponseErrors,
		},
		{name: "errors and no data: a failure", response: `{"errors":[{"message":"boom"}],"data":null}`, status: 200, wantErr: true},
		{name: "server error: a failure", response: `oops`, status: 502, wantErr: true},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotQuery map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/candidates/graphql" || r.Method != http.MethodPost {
					http.NotFound(w, r)
					return
				}
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				body, _ := io.ReadAll(r.Body)
				assert.NoError(t, json.Unmarshal(body, &gotQuery))
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.response))
			}))
			defer srv.Close()

			rec := *Get("ajira-tz")
			rec.List.Pagination.DelayMs = 0
			e := newTestExecutor(&rec)
			items, _, _, _, done, err := e.Page(context.Background(),
				domain.Source{BaseURL: srv.URL, Country: "TZ", Kinds: []string{"job"}}, recipe.PageState{})
			assert.True(t, done)
			assert.Equal(t, "GetVacancies", gotQuery["operationName"])
			assert.Contains(t, gotQuery["query"], "dutiesResponsibilities")
			assert.NotContains(t, gotQuery["query"], "mutation")
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantTrunc, e.Truncation())
			require.Len(t, items, tc.wantItems)
			ids := map[string]bool{}
			for _, it := range items {
				assert.Equal(t, "TZ", it.AnchorLocation.Country)
				assert.True(t, strings.HasPrefix(it.ApplyURL, srv.URL+"/view-advert/"), it.ApplyURL)
				assert.Equal(t, it.ApplyURL, it.ExternalID)
				assert.False(t, ids[it.ExternalID], "one listing per advert")
				ids[it.ExternalID] = true
				assert.NotEmpty(t, it.IssuingEntity)
				assert.Greater(t, len(it.Description), 200, it.Title)
				require.NotNil(t, it.Deadline, it.Title)
				require.NotNil(t, it.PostedAt, it.Title)
				assert.NotEqual(t, srv.URL+"/view-advert/14556", it.ApplyURL, "the closed advert is not listed")
			}
		})
	}
}

// One advert of the real response, field by field.
func TestAjiraRecipeFields(t *testing.T) {
	fixture, err := os.ReadFile("testdata/ajira-getvacancies.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fixture)
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("ajira-tz")
	rec.List.Pagination.DelayMs = 0
	items := runPages(t, newTestExecutor(&rec), domain.Source{BaseURL: srv.URL, Country: "TZ", Kinds: []string{"job"}})

	var siha *domain.ExternalOpportunity
	for i := range items {
		if items[i].ApplyURL == srv.URL+"/view-advert/14564" {
			siha = &items[i]
		}
	}
	require.NotNil(t, siha)
	assert.Equal(t, "MWANDISHI MWENDESHA OFISI DARAJA LA II (OFFICE MANAGEMENT SECRETARY GRADE II)", siha.Title)
	assert.Equal(t, "Halmashauri ya Wilaya ya Siha", siha.IssuingEntity)
	assert.Equal(t, "2026-11-27", siha.PostedAt.Format(time.DateOnly))
	assert.Equal(t, "2026-12-10", siha.Deadline.Format(time.DateOnly))
	assert.Equal(t, "4", siha.Attributes["vacancies"])
	assert.Equal(t, "TGS C", siha.Attributes["salary_scale"])
	assert.Contains(t, siha.Description, "<strong>Qualifications</strong>", "duties, then the qualifications")
}

// Kenya's National Employment Authority portal (NEAIMS) lists the jobs
// licensed agencies and employers post (827 on 2026-12-02: most of them
// for Kenyans in the Gulf, house helps, drivers, guards, cleaners and
// trades) through a public API its own jobs page posts to, 0-based pages
// in the JSON body. The fixtures are the real first page (50 jobs), the
// real last page (27) and the real page past the end. The portal's own
// test postings are not listings. Paging ends on an empty page, so a pass
// is never vouched for as the whole board.
func TestNEAIMSRecipePagesThePublicJobsAPI(t *testing.T) {
	pages := map[int][]byte{}
	for i, f := range []string{"neaims-jobs-page0.json", "neaims-jobs-page16.json", "neaims-jobs-page17.json"} {
		b, err := os.ReadFile("testdata/" + f)
		require.NoError(t, err)
		pages[i] = b
	}
	var asked []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/jobs/public/list" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var q struct{ Page, Size int }
		body, _ := io.ReadAll(r.Body)
		if !assert.NoError(t, json.Unmarshal(body, &q)) {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		assert.Equal(t, 50, q.Size)
		asked = append(asked, q.Page)
		_, _ = w.Write(pages[q.Page])
	}))
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := *Get("neaims-ke")
	require.True(t, strings.HasPrefix(rec.List.Endpoint, "https://api.neaims.go.ke/"))
	rec.List.Endpoint = srv.URL + "/api/v1/jobs/public/list"
	rec.List.Pagination.DelayMs = 0
	e := newTestExecutor(&rec)
	items := runPages(t, e, domain.Source{BaseURL: "https://neaims.go.ke", Country: "KE", Kinds: []string{"job"}})

	assert.Equal(t, []int{0, 1, 2}, asked, "0-based pages until an empty one")
	assert.Equal(t, recipe.TruncatedAmbiguousEnd, e.Truncation())
	require.Len(t, items, 50+27-2, "the two test postings on the first page are left out")

	byRef := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		assert.NotContains(t, strings.ToLower(it.IssuingEntity), "test")
		assert.True(t, strings.HasPrefix(it.ApplyURL, "https://neaims.go.ke/home/job-info?jobId="), it.ApplyURL)
		assert.NotEmpty(t, it.Description, it.Title)
		require.NotNil(t, it.Deadline, it.Title)
		require.NotNil(t, it.AnchorLocation, it.Title)
		byRef[it.Attributes["reference"].(string)] = it
	}

	upholsterer := byRef["JOB/2026/11/6742"]
	assert.Equal(t, "Upholsterer", upholsterer.Title)
	assert.Equal(t, "VANGA INDUSTRY (K) CO. LIMITED", upholsterer.IssuingEntity)
	assert.Equal(t, "KE", upholsterer.AnchorLocation.Country)
	assert.Equal(t, "Machakos, Kenya", upholsterer.LocationText)
	assert.Equal(t, "2027-01-04", upholsterer.Deadline.Format(time.DateOnly))
	assert.Equal(t, []string{"Factory Worker"}, upholsterer.Categories)
	assert.Equal(t, "Contract", upholsterer.Attributes["employment_type"])
	assert.Contains(t, upholsterer.Description, "upholstery")

	guard := byRef["JOB/2026/12/6750"]
	assert.Equal(t, "SECURITY GUARD", guard.Title)
	assert.Equal(t, "QA", guard.AnchorLocation.Country, "a job abroad is located where the work is")
	assert.Equal(t, "Doha, Qatar", guard.LocationText)
}

// Kenya's Public Service Commission (PSCIMS) lists its open adverts as one
// table with no page per advert (an advert's details open by an ASP.NET
// postback, which the crawler does not send). It had no adverts on
// 2026-12-02 (the real empty page); the populated case is the real list of
// 2025-12-20 from the Internet Archive (52 adverts, 32 of them for serving
// officers only, which a seeker outside the service cannot apply for, so
// they are left out). Each row is a listing.
// The list is a window feed: an empty list, between recruitment rounds,
// takes nothing down.
func TestPSCKenyaRecipeReadsTheAdvertTable(t *testing.T) {
	empty, err := os.ReadFile("testdata/psc-ke-active-adverts-empty.html")
	require.NoError(t, err)
	populated, err := os.ReadFile("testdata/psc-ke-active-adverts-20251220.html")
	require.NoError(t, err)
	require.Contains(t, string(empty), "Sorry there are no job vacancies at the moment")

	cases := []struct {
		name      string
		page      []byte
		wantItems int
	}{
		{"no adverts: nothing listed, nothing taken down", empty, 0},
		{"the archived list: the 20 open adverts", populated, 20},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/ActiveJobsAdverts.aspx" {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write(tc.page)
			}))
			defer srv.Close()
			rec := *Get("psc-kenya")
			rec.List.Pagination.DelayMs = 0
			e := newTestExecutor(&rec)
			items := runPages(t, e, domain.Source{BaseURL: srv.URL, Country: "KE", Kinds: []string{"job"}})
			assert.Equal(t, recipe.TruncatedFeedWindow, e.Truncation(), "never a complete pass")
			require.Len(t, items, tc.wantItems)
			ids := map[string]bool{}
			for _, it := range items {
				assert.Equal(t, "KE", it.AnchorLocation.Country)
				assert.Equal(t, "Open", it.Attributes["advert_category"])
				assert.False(t, ids[it.ExternalID], "one listing per advert: %s", it.ExternalID)
				ids[it.ExternalID] = true
				assert.NotEmpty(t, it.IssuingEntity)
				require.NotNil(t, it.Deadline, it.Title)
				assert.NotContains(t, it.Title, "[")
			}
		})
	}
}

// One open advert of the archived list, field by field.
func TestPSCKenyaRecipeFields(t *testing.T) {
	populated, err := os.ReadFile("testdata/psc-ke-active-adverts-20251220.html")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(populated)
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("psc-kenya")
	rec.List.Pagination.DelayMs = 0
	items := runPages(t, newTestExecutor(&rec), domain.Source{BaseURL: srv.URL, Country: "KE", Kinds: []string{"job"}})

	var driver *domain.ExternalOpportunity
	for i := range items {
		if items[i].Attributes["advert_number"] == "202/2025" {
			driver = &items[i]
		}
	}
	require.NotNil(t, driver)
	assert.Equal(t, "Driver", driver.Title)
	assert.Equal(t, "Public Service Commission", driver.IssuingEntity)
	assert.Equal(t, srv.URL+"/ActiveJobsAdverts.aspx#advert-202/2025", driver.ApplyURL)
	assert.Equal(t, driver.ApplyURL, driver.ExternalID)
	assert.Equal(t, srv.URL+"/ActiveJobsAdverts.aspx", driver.SourceURL)
	assert.Equal(t, "Public Service Commission of Kenya vacancy: Driver[2]; PSC12; Public Service Commission; Open", driver.Description)
	assert.Equal(t, "2025-12-16", driver.PostedAt.Format(time.DateOnly))
	assert.Equal(t, "2026-01-09", driver.Deadline.Format(time.DateOnly))
	assert.Equal(t, "PSC12", driver.Attributes["salary_scale"])
	assert.Equal(t, "3", driver.Attributes["vacancies"])
}
