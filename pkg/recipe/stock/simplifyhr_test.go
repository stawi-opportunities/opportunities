package stock

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Simplify HR career sites ({company}.simplify.hr) load their vacancy
// list from /vacancy/vacancies (the fragment the site's own page reads)
// and print JobPosting JSON-LD on each /Vacancy/{id} page. The fixtures
// are Wilderness's (safari camps, 2026-12-04): its list of four vacancies
// and their pages, trimmed of scripts and styles. One unpaginated list is
// never vouched for as the whole board; vacancies leave by their closing
// date (validThrough), which one of them does not print.
func TestSimplifyHRRecipeOnWilderness(t *testing.T) {
	pages := map[string]string{
		"/vacancy/vacancies": "simplify-wilderness-vacancies.html",
		"/Vacancy/213601":    "simplify-wilderness-213601.html",
		"/Vacancy/213112":    "simplify-wilderness-213112.html",
		"/Vacancy/212944":    "simplify-wilderness-212944.html",
		"/Vacancy/212534":    "simplify-wilderness-212534.html",
	}
	var listQuery string
	mux := http.NewServeMux()
	for p, file := range pages {
		body, err := os.ReadFile(filepath.Join("testdata", file))
		require.NoError(t, err)
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			if p == "/vacancy/vacancies" {
				listQuery = r.URL.RawQuery
			}
			_, _ = w.Write(body)
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	got := Get("simplify-hr")
	require.NotNil(t, got, "simplify-hr stock recipe")
	rec := *got
	rec.List.Pagination.DelayMs = 0
	e := newTestExecutor(&rec)

	items := runPages(t, e, domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}})

	assert.Equal(t, "query=&displayOrder=4", listQuery)
	assert.Equal(t, recipe.TruncatedUnpaginated, e.Truncation(), "never a complete pass")
	require.Len(t, items, 4)
	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.ApplyURL] = it
		assert.Equal(t, "Wilderness", it.IssuingEntity)
		assert.NotContains(t, it.Description, "<p>", "the HTML body is read as text")
		assert.Greater(t, len(it.Description), 300)
	}
	cases := []struct {
		id, title, country, location, posted, deadline string
	}{
		{"213601", "Sommelier", "BW", "Botswana", "2026-11-25", "2026-12-11"},
		{"213112", "Regional Human Resources Manager", "BW", "Botswana", "2026-11-23", "2026-12-11"},
		{"212534", "Maintenance Supervisor", "NA", "Namibia", "2026-11-18", ""},
	}
	for _, tc := range cases {
		t.Run(tc.title, func(t *testing.T) {
			it, ok := by[srv.URL+"/Vacancy/"+tc.id]
			require.True(t, ok, "listed under its vacancy page")
			assert.Equal(t, tc.title, it.Title)
			assert.Equal(t, tc.country, it.AnchorLocation.Country)
			assert.Equal(t, tc.location, it.LocationText)
			require.NotNil(t, it.PostedAt)
			assert.Equal(t, tc.posted, it.PostedAt.Format("2006-01-02"))
			if tc.deadline == "" {
				assert.Nil(t, it.Deadline, "no validThrough printed")
				return
			}
			require.NotNil(t, it.Deadline)
			assert.Equal(t, tc.deadline, it.Deadline.Format("2006-01-02"))
		})
	}
}
