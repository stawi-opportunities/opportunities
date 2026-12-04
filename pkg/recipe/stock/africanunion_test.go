package stock

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The African Union's careers site (jobs.au.int, SAP SuccessFactors,
// 2026-12-04): the job page is real (scripts and styles removed). Its
// microdata has title and description but no employer or location, so
// the employer is the AU and the duty station comes from the
// "Location:" line of the description, else the URL slug
// ("/job/Addis-Ababa-…"). The sitemap lists every posting: a pass that
// reads them all is complete.
func TestAfricanUnionRecipeOnARealPage(t *testing.T) {
	srv := serveSite(t, map[string]string{
		"/job/Addis-Ababa-Director-Information-and-Communication/1377817357/": "au-director-information-communication.html",
		"/job/Cairo-Egypt-Director-General-AFSA/1375918657/":                  "au-director-information-communication.html",
	})
	items, trunc := runSitemapRecipe(t, "african-union-careers", srv)
	assert.Empty(t, trunc)
	require.Len(t, items, 2)
	for _, it := range items {
		assert.Equal(t, "Director, Information and Communication", it.Title)
		assert.Equal(t, "African Union", it.IssuingEntity)
		assert.Contains(t, it.Description, "Information and Communication Directorate")
		require.NotNil(t, it.AnchorLocation)
		assert.Equal(t, "ET", it.AnchorLocation.Country, "the page's Location line wins over the slug")
		assert.Equal(t, "D1", it.Attributes["job_grade"])
		assert.Equal(t, "Regular", it.Attributes["employment_type"])
	}
}
