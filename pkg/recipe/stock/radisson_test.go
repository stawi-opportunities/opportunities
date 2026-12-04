package stock

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Radisson's careers site (radissoncareers.com, 2026-12-04: 1,016 jobs,
// 68 with an African place in the slug) runs on the same vendor as
// Accor's: a vacancies sitemap naming the city and country in each slug,
// and JobPosting JSON-LD on the job page. Only the African slugs are
// read. The page also carries an Organization block with a one-line
// "description" ahead of the JobPosting, so the description is read from
// the page's job-description widget first. The 100-year validThrough is
// not a deadline. The fixture is the real Nairobi page, trimmed of
// scripts and styles.
func TestRadissonRecipeReadsOnlyAfricanSlugs(t *testing.T) {
	var hits []string
	srv := serveSite(t, map[string]string{
		"/job/assistant-human-resource-manager-in-nairobi-kenya-jid-34887": "radisson-detail-ke.html",
		"/job/commis-3-chef-cold-kitchen-in-ajman-uae-jid-31602":           "radisson-detail-ke.html",
	})
	srv.Config.Handler = recordPaths(srv.Config.Handler, &hits)
	require.NoError(t, LoadDir(repoDir))
	got := Get("radisson-careers")
	require.NotNil(t, got, "radisson-careers stock recipe")
	rec := *got
	rec.List.Endpoint = "/sitemap.xml"
	rec.List.Pagination.DelayMs = 0
	e := newTestExecutor(&rec)

	items, _, _, _, done, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, recipe.PageState{})

	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, e.Truncation())
	require.Len(t, items, 1)
	it := items[0]
	assert.Equal(t, "Assistant Human Resource Manager", it.Title)
	assert.Equal(t, "Radisson Hotel Group", it.IssuingEntity)
	assert.Equal(t, "KE", it.AnchorLocation.Country)
	assert.Equal(t, "Nairobi, Kenya", it.LocationText)
	assert.Contains(t, it.Description, "to join our vibrant team", "the job description, not the Organization blurb")
	assert.NotContains(t, it.Description, "<div", "the HTML body is read as text")
	assert.Greater(t, len(it.Description), 1000)
	require.NotNil(t, it.PostedAt)
	assert.Equal(t, "2026-09-26", it.PostedAt.Format("2006-01-02"))
	assert.Nil(t, it.Deadline, "the 2126 validThrough is a placeholder")
	for _, h := range hits {
		assert.NotContains(t, h, "ajman", "the Ajman slug is never fetched")
	}
}
