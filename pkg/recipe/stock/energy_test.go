package stock

import (
	"context"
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

// Saipem's job board (jobs.saipem.com, 2026-12-04) is a static page that
// reads /positions_saipem.json: every open position, grouped by the hiring
// company. The fixture is the real response trimmed to four positions
// (Angola, Mozambique, Italy and an offshore role). The one response is the
// whole board, so a pass is complete; each position's employer is its
// company, its country the record's ISO code ("OF" for offshore is none),
// and its dates carry a colon-less offset ("+0000").
func TestSaipemRecipeOnTheRealFeed(t *testing.T) {
	body, err := os.ReadFile("testdata/saipem-positions.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/positions_saipem.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("saipem-jobs")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(),
		domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, e.Truncation(), "the feed lists the whole board: a complete pass")
	require.Len(t, items, 4)

	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.Title] = it
		assert.Equal(t, "Global Projects Services AG", it.IssuingEntity, it.Title)
		assert.Contains(t, it.ApplyURL, "https://app.ncoreplat.com/jobposition/", it.Title)
		assert.Greater(t, len(it.Description), 200, it.Title)
		require.NotNil(t, it.PostedAt, it.Title)
		require.NotNil(t, it.Deadline, it.Title)
	}
	welder, ok := by["Welder"]
	require.True(t, ok, "trade roles are listed too")
	require.NotNil(t, welder.AnchorLocation)
	assert.Equal(t, "AO", welder.AnchorLocation.Country)
	assert.Equal(t, "Angola", welder.LocationText)
	assert.Equal(t, "2027-01-31", welder.Deadline.Format("2006-01-02"))
	assert.Equal(t, "2026-11-26", welder.PostedAt.Format("2006-01-02"))
	assert.Equal(t, "MZ", by["HSE Training Coordinator"].AnchorLocation.Country)
	offshore := by["Vessel Equipment Engineer"]
	assert.Equal(t, "Offshore", offshore.LocationText)
	assert.Nil(t, offshore.AnchorLocation, "offshore names no country")
}

// AngloGold Ashanti's SuccessFactors site (2026-12-04) names a mine town
// no country rule knows ("Geita", region "Geit") and prints the country
// only as addressCountry ("TZ"). The worldwide variant falls back to it
// when the locality names no country; the base recipe, used where tenants
// fill addressCountry wrongly (Dangote), still does not read it.
func TestSuccessFactorsWorldwideFallsBackToAddressCountry(t *testing.T) {
	srv := serveSite(t, map[string]string{"/job/Geita-Operator-3-Excavator-Geit/1460160833/": "sf-anglogold-geita.html"})
	items, trunc := runSitemapRecipe(t, "successfactors-sitemap-worldwide", srv)
	assert.Empty(t, trunc)
	require.Len(t, items, 1)
	require.NotNil(t, items[0].AnchorLocation)
	assert.Equal(t, "TZ", items[0].AnchorLocation.Country)
	assert.Equal(t, "Geita", items[0].LocationText)
	assert.Greater(t, len(items[0].Description), 200)

	assert.Equal(t, "anglogold", items[0].IssuingEntity, "the tenant's own hiringOrganization")

	// AngloGold's seed uses the same recipe with the employer's display
	// name: the pages print the tenant id ("anglogold").
	named, trunc := runSitemapRecipe(t, "anglogold-ashanti-careers", srv)
	assert.Empty(t, trunc)
	require.Len(t, named, 1)
	assert.Equal(t, "AngloGold Ashanti", named[0].IssuingEntity)
	require.NotNil(t, named[0].AnchorLocation)
	assert.Equal(t, "TZ", named[0].AnchorLocation.Country)

	base, _ := runSitemapRecipe(t, "successfactors-sitemap", srv)
	require.Len(t, base, 1)
	assert.Nil(t, base[0].AnchorLocation, "the base recipe never reads addressCountry")
}
