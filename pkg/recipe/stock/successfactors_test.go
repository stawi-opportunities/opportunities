package stock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Real SuccessFactors pages (2026-11-30): microdata only, no JSON-LD. The
// recipe reads title, description, employer, country (the street
// address's trailing code or a known town; never addressCountry, which
// some tenants fill with a truncated name or a wrong code) and Java-style
// dates; a pass over a sitemap whose every page reads is complete.
func TestSuccessFactorsRecipeOnRealPages(t *testing.T) {
	srv := serveSite(t, map[string]string{
		"/job/Ibese-Plant-Deputy-General-Manager/1332256157/": "sf-dangote-detail.html",
		"/job/Product-Design-Lead/2/":                         "sf-nedbank-detail.html",
	})
	items, trunc := runSitemapRecipe(t, "successfactors-sitemap", srv)
	assert.Empty(t, trunc, "every page read: a complete pass")
	require.Len(t, items, 2)
	byTitle := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		byTitle[it.Title] = it
		assert.Greater(t, len(it.Description), 200, it.Title)
		require.NotNil(t, it.PostedAt, it.Title)
	}
	// Dangote's addressCountry is unreliable (Lagos jobs say MA, NZ or
	// YE), so it is never read: "Ibese Plant" names no country and the
	// listing takes the source's (NG on the seed; none here).
	d := byTitle["Deputy General Manager, Mechanical"]
	assert.Equal(t, "Dangote Industries Limited", d.IssuingEntity)
	assert.Equal(t, "Ibese Plant", d.LocationText)
	assert.Nil(t, d.AnchorLocation)
	assert.Equal(t, "2026-11-04", d.PostedAt.Format("2006-01-02"))
	n := byTitle["Product Design Lead"]
	assert.Equal(t, "Nedbank", n.IssuingEntity)
	assert.Equal(t, "ZA", n.AnchorLocation.Country)
}

// The Africa variant keeps a global employer's African posting (Sasol,
// Secunda) and drops the same posting placed in Germany; both are read,
// so the pass is complete.
func TestSuccessFactorsAfricaVariantFilters(t *testing.T) {
	raw, err := os.ReadFile("testdata/sf-sasol-detail.html")
	require.NoError(t, err)
	marl := filepath.Join(t.TempDir(), "marl.html")
	require.NoError(t, os.WriteFile(marl, []byte(strings.ReplaceAll(string(raw), "Secunda, South Africa", "Marl, Germany")), 0o600))
	srv := serveSite(t, map[string]string{
		"/job/Secunda-Tools-Modelling-Specialist/1/": "sf-sasol-detail.html",
		"/job/Marl-Tools-Modelling-Specialist/2/":    marl,
	})
	items, trunc := runSitemapRecipe(t, "successfactors-sitemap-africa", srv)
	assert.Empty(t, trunc, "a posting filtered out is still read: the pass is complete")
	require.Len(t, items, 1)
	assert.Equal(t, "ZA", items[0].AnchorLocation.Country)
	assert.Equal(t, "Secunda, South Africa", items[0].LocationText)
	assert.Equal(t, "Sasol", items[0].IssuingEntity)
	require.NotNil(t, items[0].Deadline)
}

// ILO's SuccessFactors pages carry no location microdata and their titles
// rarely name the country ("National Project Coordinator - NOA"); the
// duty station leads the URL slug, so the country comes from the page URL
// and the Africa filter keeps only those. A Nairobi posting whose title
// names no place is tagged KE; a Geneva one is read and dropped.
func TestSuccessFactorsSlugVariantOnILO(t *testing.T) {
	raw, err := os.ReadFile("testdata/sf-ilo-detail.html")
	require.NoError(t, err)
	plain := filepath.Join(t.TempDir(), "nairobi.html")
	require.NoError(t, os.WriteFile(plain, []byte(strings.ReplaceAll(string(raw), "ProAgro Youth -  NOA Zambia (DC)", "- NOA")), 0o600))
	srv := serveSite(t, map[string]string{
		"/job/Nairobi-National-Project-Coordinator-NOA/1460424333/":           plain,
		"/job/Geneva-Director-Social-Security-Development-Branch/1452386133/": plain,
		"/job/Yaound%C3%A9-Coordinateur-national-de-projet-NOA/1460425633/":   plain,
	})
	items, trunc := runSitemapRecipe(t, "successfactors-sitemap-slug-africa", srv)
	assert.Empty(t, trunc)
	got := map[string]string{}
	for _, it := range items {
		require.NotNil(t, it.AnchorLocation, it.SourceURL)
		got[it.SourceURL[len(srv.URL):]] = it.AnchorLocation.Country
		assert.Contains(t, it.Title, "National Project Coordinator")
	}
	assert.Equal(t, map[string]string{
		"/job/Nairobi-National-Project-Coordinator-NOA/1460424333/":         "KE",
		"/job/Yaound%C3%A9-Coordinateur-national-de-projet-NOA/1460425633/": "CM",
	}, got)
}
