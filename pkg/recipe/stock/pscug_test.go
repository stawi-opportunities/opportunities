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

// Uganda's Public Service Commission e-recruitment site. Its live advert
// list was empty on 2026-11-30 ("No Adverts at the Moment..", the real page)
// and no archived copy of a populated list exists, so the populated case
// puts links to adverts into that real page; the advert page is a real
// one (Advert/Details/6199, archived 2026-04-19). The list is read as a
// window: a pass never takes listings down, so an empty list (between
// recruitment rounds, or a page that changed) expires nothing; adverts
// leave by MaxAge.
func TestPSCUgandaRecipe(t *testing.T) {
	empty, err := os.ReadFile("testdata/psc-ug-adverts-empty.html")
	require.NoError(t, err)
	detail, err := os.ReadFile("testdata/psc-ug-detail-6199.html")
	require.NoError(t, err)
	populated := strings.Replace(string(empty), "<label>No Adverts at the Moment..</label>",
		`<table><tr><td><a href="/Advert/Details/6199">SENIOR RESEARCH OFFICER</a></td></tr>`+
			`<tr><td><a href="/Advert/Details/6200">PERSONAL SECRETARY</a></td></tr></table>`, 1)
	require.NotEqual(t, string(empty), populated)

	cases := []struct {
		name       string
		list       string
		goneDetail bool
		wantItems  int
		wantTrunc  string
	}{
		{"empty list: nothing listed, nothing taken down", string(empty), false, 0, recipe.TruncatedFeedWindow},
		{"populated list", populated, false, 2, recipe.TruncatedFeedWindow},
		{"an advert page that fails", populated, true, 1, recipe.TruncatedFeedWindow},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/Advert/Adverts":
					_, _ = w.Write([]byte(tc.list))
				case r.URL.Path == "/Advert/Details/6200" && tc.goneDetail:
					http.Error(w, "gone", http.StatusInternalServerError)
				case strings.HasPrefix(r.URL.Path, "/Advert/Details/"):
					_, _ = w.Write(detail)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			rec := *Get("psc-uganda")
			rec.List.Pagination.DelayMs = 0
			e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
			items, _, _, _, done, err := e.Page(context.Background(),
				domain.Source{BaseURL: srv.URL, Country: "UG", Kinds: []string{"job"}}, recipe.PageState{})
			require.NoError(t, err)
			assert.True(t, done)
			assert.Equal(t, tc.wantTrunc, e.Truncation(), "never a complete pass")
			assert.True(t, rec.WindowFeed(srv.URL))
			require.Len(t, items, tc.wantItems)
			for _, it := range items {
				assert.Equal(t, "SENIOR RESEARCH OFFICER", it.Title)
				assert.Equal(t, "Ministry of Agriculture, Animal & Fisheries", it.IssuingEntity)
				assert.Equal(t, "UG", it.AnchorLocation.Country)
				assert.Contains(t, it.Description, "Trypanosomiasis")
				assert.Equal(t, "U3", it.Attributes["salary_scale"])
			}
		})
	}
}
