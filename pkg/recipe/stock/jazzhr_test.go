package stock

import (
	"context"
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

// A JazzHR board ({tenant}.applytojob.com, 2026-12-04): /apply lists every
// open job, each linking to /apply/{id}/{slug}, whose page carries
// JobPosting JSON-LD. The list and two job pages are Last Mile Health's
// real ones (11 jobs). The JSON-LD gives a town at most, so the country is
// the African country the town or the page title names; the Boston role
// gets none. JazzHR's validThrough is always datePosted + 90 days, a
// placeholder, so no deadline is read.
func TestJazzHRBoardRecipeOnRealPages(t *testing.T) {
	list, err := os.ReadFile("testdata/jazzhr-lastmilehealth-list.html")
	require.NoError(t, err)
	ethiopia, err := os.ReadFile("testdata/jazzhr-lastmilehealth-ethiopia.html")
	require.NoError(t, err)
	boston, err := os.ReadFile("testdata/jazzhr-lastmilehealth-boston.html")
	require.NoError(t, err)

	cases := []struct {
		name      string
		failing   string
		wantItems int
		truncated string
	}{
		// One unpaginated list: a pass is never complete.
		{"every listed job", "", 11, recipe.TruncatedUnpaginated},
		{"a job page that fails is skipped", "/apply/kzSXpDZu4m/Financial-Analyst", 10, recipe.TruncatedDetailFetch},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/apply":
					// The board links its jobs absolutely; point them here.
					_, _ = w.Write([]byte(strings.ReplaceAll(string(list), "https://lastmilehealth.applytojob.com", srv.URL)))
				case r.URL.Path == tc.failing:
					http.Error(w, "boom", http.StatusInternalServerError)
				case r.URL.Path == "/apply/wN5CpHca6J/Manager-Partnerships-Development":
					_, _ = w.Write(boston)
				case strings.HasPrefix(r.URL.Path, "/apply/"):
					_, _ = w.Write(ethiopia)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			rec := *Get("jazzhr-board")
			require.Equal(t, 2000, rec.List.Pagination.DelayMs)
			rec.List.Pagination.DelayMs = 0
			e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))

			items, _, _, _, done, err := e.Page(context.Background(),
				domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, recipe.PageState{})

			require.NoError(t, err)
			require.True(t, done)
			assert.Equal(t, tc.truncated, e.Truncation(), "never a complete pass")
			require.Len(t, items, tc.wantItems)
			for _, it := range items {
				assert.Equal(t, "Last Mile Health", it.IssuingEntity)
				assert.Nil(t, it.Deadline, "validThrough is a placeholder")
				require.NotNil(t, it.PostedAt, it.ApplyURL)
				assert.True(t, strings.HasPrefix(it.ApplyURL, srv.URL+"/apply/"), it.ApplyURL)
				if strings.HasSuffix(it.ApplyURL, "/Manager-Partnerships-Development") {
					assert.Equal(t, "Manager, Partnerships & Development", it.Title)
					assert.Equal(t, "Boston", it.LocationText)
					if it.AnchorLocation != nil {
						assert.Empty(t, it.AnchorLocation.Country, "Boston is not read as an African country")
					}
					continue
				}
				assert.Equal(t, "Clinician Consultant (Ethiopia)", it.Title)
				assert.Equal(t, "Addis Ababa", it.LocationText)
				require.NotNil(t, it.AnchorLocation)
				assert.Equal(t, "ET", it.AnchorLocation.Country)
				assert.Equal(t, "2026-10-20", it.PostedAt.UTC().Format(time.DateOnly))
				assert.NotContains(t, it.Description, "<p")
				assert.Greater(t, len(it.Description), 300)
			}
		})
	}
}
