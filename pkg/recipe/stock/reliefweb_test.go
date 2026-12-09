package stock

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// ReliefWeb's jobs API (api.reliefweb.int/v2/jobs, read 2026-12-09 with the
// approved appname): the newest published postings of humanitarian and
// development organisations worldwide, 50 a page (larger pages of full
// records were cut short by the server), offset-paged. The fixture is a real
// page trimmed to 14 records (bodies cut to 1,500 characters): three
// tenders or calls for proposals, which are procurement notices rather than
// jobs and are left out, and eleven jobs and consultancies in Kenya, Egypt,
// the DR Congo, Iraq and Timor-Leste. A pass is a window of the newest
// postings, never reconciled; postings leave by their closing date.
func TestReliefWebWorldwideRecipeOnTheRealAPI(t *testing.T) {
	body, err := os.ReadFile("testdata/reliefweb-jobs-worldwide.json")
	require.NoError(t, err)
	var (
		mu      sync.Mutex
		queries []url.Values
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/jobs" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		queries = append(queries, r.URL.Query())
		mu.Unlock()
		if r.URL.Query().Get("offset") == "0" {
			_, _ = w.Write(body)
			return
		}
		_, _ = w.Write([]byte(`{"totalCount":14,"count":0,"data":[]}`))
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := Get("reliefweb-api-jobs-worldwide")
	require.NotNil(t, rec)

	items, truncation := runPass(t, *rec, domain.Source{BaseURL: srv.URL + "/v2/jobs", Kinds: []string{"job"}})

	assert.Equal(t, recipe.TruncatedFeedWindow, truncation, "a window of the newest postings: never a complete pass")
	require.True(t, rec.WindowFeed(srv.URL+"/v2/jobs"))
	require.Len(t, queries, 2)
	assert.Equal(t, []string{"0"}, queries[0]["offset"])
	assert.Equal(t, []string{"50"}, queries[1]["offset"])
	for _, q := range queries {
		assert.Equal(t, "latest", q.Get("preset"), "published postings, newest first")
		assert.Equal(t, "full", q.Get("profile"))
		assert.Equal(t, "50", q.Get("limit"))
		assert.Empty(t, q["appname"], "the appname is configuration, set by the HTTP client")
	}

	require.Len(t, items, 11, "tenders and calls for proposals are left out")
	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.Attributes["external_id"].(string)] = it
		assert.Truef(t, strings.HasPrefix(it.ApplyURL, "https://reliefweb.int/job/"), "%s: the ReliefWeb page, the link back its terms expect", it.ApplyURL)
		assert.NotEmpty(t, it.IssuingEntity, "the organisation that posted it")
		assert.NotContains(t, it.Description, "<p>", "the HTML body is text")
		assert.Greater(t, len(it.Description), 200, it.Title)
		require.NotNil(t, it.AnchorLocation, it.Title)
		assert.Len(t, it.AnchorLocation.Country, 2, it.Title)
		require.NotNil(t, it.Deadline, it.Title)
		assert.NotContains(t, strings.ToLower(it.Title), "call for expression")
	}

	kenya := by["4241796"]
	assert.Equal(t, "Client Relations Officer", kenya.Title)
	assert.Equal(t, "Mission for Essential Drugs and Supplies", kenya.IssuingEntity)
	assert.Equal(t, "KE", kenya.AnchorLocation.Country)
	assert.Equal(t, "Kenya", kenya.LocationText)
	assert.Equal(t, "Job", kenya.Attributes["employment_type"])

	imc := by["4241985"]
	assert.Equal(t, "CD", imc.AnchorLocation.Country, "Democratic Republic of the Congo")
	assert.Equal(t, "International Medical Corps", imc.IssuingEntity)
	assert.Equal(t, "Program/Project Management", imc.Attributes["career_categories"])
	assert.Equal(t, "Program/Project Management", imc.Attributes["industry"], "the job's field, which categorises it when its title names no role")
	assert.Equal(t, time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), imc.Deadline.UTC())
	assert.Equal(t, "https://reliefweb.int/job/4241985/director-technical-guard", imc.ApplyURL)

	assert.Equal(t, "EG", by["4241956"].AnchorLocation.Country)
	assert.Equal(t, "TL", by["4241939"].AnchorLocation.Country)
	assert.Equal(t, "IQ", by["4241945"].AnchorLocation.Country)
	assert.Equal(t, "Consultancy", by["4241909"].Attributes["employment_type"])
}

// The per-country recipe leaves tenders out too, and neither recipe holds
// the appname: ReliefWeb's API answers only an approved appname, which the
// crawler holds in RELIEFWEB_APPNAME and its HTTP client sets on every
// request to the jobs API.
func TestReliefWebRecipesHoldNoAppname(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	for _, name := range []string{"reliefweb-api-jobs", "reliefweb-api-jobs-worldwide"} {
		rec := Get(name)
		require.NotNilf(t, rec, name)
		assert.NotContainsf(t, rec.List.Params, "appname", name)
		assert.Equalf(t, "(?i)^tender", rec.List.ExcludeRecords["$.fields.type[0].name"], name)
		assert.Truef(t, rec.List.Window, "%s: a window of the newest postings", name)
	}
}
