package stock

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Real job pages of the West and Southern African boards (2026-11-30):
// each recipe reads title, employer, place, country and dates from the
// page's JSON-LD, and a sitemap pass over pages that all read is complete.
func TestAfricanBoardRecipesOnRealPages(t *testing.T) {
	cases := []struct {
		recipe, path, file, country string
		want                        func(t *testing.T, it domain.ExternalOpportunity)
	}{
		{"gozambiajobs", "/jobs/497682837-loan-officer", "gozambiajobs-detail.html", "", func(t *testing.T, it domain.ExternalOpportunity) {
			assert.Equal(t, "Loan Officer", it.Title)
			assert.Equal(t, "Brace Loans Services Limited", it.IssuingEntity)
			assert.Equal(t, "ZM", it.AnchorLocation.Country, "from addressCountry \"Zambia\"")
			assert.Equal(t, "Lusaka", it.LocationText)
		}},
		{"jobwebghana", "/jobs/operations-manager-cagl-group/", "jobwebghana-detail.html", "GH", func(t *testing.T, it domain.ExternalOpportunity) {
			assert.Equal(t, "CAGL Group", it.IssuingEntity)
			assert.Equal(t, "GH", it.AnchorLocation.Country)
			assert.Equal(t, "ACCRA", it.LocationText)
			assert.Equal(t, "2026-12-06", it.Deadline.Format("2006-01-02"))
		}},
		{"jobsearchmalawi", "/job/piping-engineer/", "jobsearchmalawi-detail.html", "MW", func(t *testing.T, it domain.ExternalOpportunity) {
			assert.Equal(t, "Piping Engineer", it.Title)
			assert.Equal(t, "H.E. Jackson Engineering Ltd", it.IssuingEntity)
			assert.Equal(t, "Rumphi", it.LocationText, "the address is a plain string")
			assert.Equal(t, "MW", it.AnchorLocation.Country)
		}},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.recipe, func(t *testing.T) {
			srv := serveSite(t, map[string]string{tc.path: tc.file})
			rec := *Get(tc.recipe)
			rec.List.Endpoint = "/sitemap.xml"
			rec.List.Pagination.DelayMs = 0
			e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
			items, _, _, _, done, err := e.Page(context.Background(),
				domain.Source{BaseURL: srv.URL, Country: tc.country, Kinds: []string{"job"}}, recipe.PageState{})
			require.NoError(t, err)
			assert.True(t, done)
			assert.Empty(t, e.Truncation())
			require.Len(t, items, 1)
			it := items[0]
			assert.Greater(t, len(it.Description), 300)
			require.NotNil(t, it.PostedAt)
			require.NotNil(t, it.Deadline)
			require.NotNil(t, it.AnchorLocation)
			tc.want(t, it)
		})
	}
}
