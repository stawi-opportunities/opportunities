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

// Capitec and Sappi career sites (SAP SuccessFactors, real job pages of
// 2026-11-30). Capitec is South African (its seed names ZA, which a
// listing falls back to when its address gives no country); Sappi is a
// global employer read through the Africa filter. Each pass that read
// every page is complete.
func TestSuccessFactorsBatch4Employers(t *testing.T) {
	cases := []struct {
		recipe, path, file, seedCountry string
		want                            func(t *testing.T, it domain.ExternalOpportunity)
	}{
		{"successfactors-sitemap", "/job/Sandton-Role/1/", "sf-capitec-detail.html", "ZA", func(t *testing.T, it domain.ExternalOpportunity) {
			assert.Contains(t, it.IssuingEntity, "Capitec")
			assert.Equal(t, "ZA", it.AnchorLocation.Country)
		}},
		{"successfactors-sitemap-africa", "/job/Ngodwana-Role/1/", "sf-sappi-detail.html", "", func(t *testing.T, it domain.ExternalOpportunity) {
			assert.Contains(t, it.IssuingEntity, "Sappi")
			assert.Equal(t, "ZA", it.AnchorLocation.Country)
			assert.Equal(t, "Ngodwana, South Africa", it.LocationText)
		}},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			srv := serveSite(t, map[string]string{tc.path: tc.file})
			rec := *Get(tc.recipe)
			rec.List.Endpoint = "/sitemap.xml"
			rec.List.Pagination.DelayMs = 0
			e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
			items, _, _, _, done, err := e.Page(context.Background(),
				domain.Source{BaseURL: srv.URL, Country: tc.seedCountry, Kinds: []string{"job"}}, recipe.PageState{})
			require.NoError(t, err)
			assert.True(t, done)
			assert.Empty(t, e.Truncation())
			require.Len(t, items, 1)
			it := items[0]
			assert.NotEmpty(t, it.Title)
			assert.Greater(t, len(it.Description), 200)
			require.NotNil(t, it.AnchorLocation)
			tc.want(t, it)
		})
	}
}
