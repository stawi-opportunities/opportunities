package stock

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// The Government of Uganda HCM job portal (hr.hcm.go.ug/JobPortal) lists
// open vacancies by POSTing {"jobTypes":[],"entity":null} to its public
// search endpoint, as its own page does. Its ASP.NET dates are milliseconds
// with a display offset; the fixture is two real vacancies (one nursing).
func TestUgandaHCMRecipeOnTheRealAPI(t *testing.T) {
	body, err := os.ReadFile("testdata/hcm-uganda-vacancies.json")
	require.NoError(t, err)
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/JobPortal/Home/GetVacanciesToApplyWithSearch" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		assert.Contains(t, r.Header.Get("Content-Type"), "application/json")
		raw, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(raw, &gotBody))
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := *Get("uganda-hcm")
	require.Equal(t, "https://hr.hcm.go.ug/JobPortal/Home/GetVacanciesToApplyWithSearch", rec.List.Endpoint)
	rec.List.Endpoint = srv.URL + "/JobPortal/Home/GetVacanciesToApplyWithSearch"
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(),
		domain.Source{BaseURL: srv.URL, Country: "UG", Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, recipe.TruncatedUnpaginated, e.Truncation(), "never vouched for as the whole board")
	assert.Equal(t, map[string]any{"jobTypes": []any{}, "entity": nil}, gotBody)
	require.Len(t, items, 2)

	byTitle := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		byTitle[it.Title] = it
		assert.Equal(t, "RWAMPARA DISTRICT SERVICE COMMISSION", it.IssuingEntity)
		assert.Equal(t, "RWAMPARA DISTRICT LOCAL GOVERNMENT", it.LocationText)
		require.NotNil(t, it.AnchorLocation)
		assert.Equal(t, "UG", it.AnchorLocation.Country)
		assert.NotEmpty(t, it.Description)
		assert.True(t, len(it.Description) > 500, it.Title)
	}
	nurse, ok := byTitle["ENROLLED NURSE-PR2845"]
	require.True(t, ok)
	assert.Contains(t, nurse.Description, "quality nursing services")
	assert.Equal(t, srv.URL+"/JobPortal/Advertisements/ViewAdvertisementDetails/300", nurse.ApplyURL)
	assert.Equal(t, "Probation", nurse.Attributes["employment_type"])
	assert.Equal(t, "RQ2923", nurse.Attributes["reference"])
	require.NotNil(t, nurse.PostedAt)
	assert.Equal(t, time.Date(2026, 12, 7, 21, 0, 0, 0, time.UTC), nurse.PostedAt.UTC())
	require.NotNil(t, nurse.Deadline)
	assert.Equal(t, time.Date(2027, 1, 8, 20, 59, 59, 0, time.UTC), nurse.Deadline.UTC())

	typist, ok := byTitle["OFFICE TYPIST - PR2895"]
	require.True(t, ok)
	assert.Equal(t, srv.URL+"/JobPortal/Advertisements/ViewAdvertisementDetails/284", typist.ApplyURL)
	assert.Equal(t, "RQ2896", typist.Attributes["reference"])
}
