package seeds

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
)

// Government and security sector seeds (owner request, 2026-12-04): every
// entry states its status. The USAJOBS seeds read the Search API with the
// usajobs-search recipe, which names the owner's key by reference; they
// stay paused until the owner registers the key and resumes them. Their
// semicolon-delimited codes are written %3B: Go drops a query pair that
// holds a bare semicolon, so a raw one would silently widen the search.
func TestGovernmentSecuritySeeds(t *testing.T) {
	require.NoError(t, stock.LoadDir(repoRecipesDir))
	usajobs := 0
	for _, s := range loadRepoSeeds(t) {
		if !strings.HasSuffix(s.file, "sectors/government-security.json") {
			continue
		}
		require.NotEmptyf(t, s.Status, "%s: no status", s.BaseURL)
		require.Falsef(t, s.Informal, "%s: informal", s.BaseURL)
		u, err := url.Parse(s.BaseURL)
		require.NoError(t, err)
		if u.Host == "jobs.au.int" {
			require.Equal(t, "african-union-careers", s.Recipe)
			continue
		}
		require.Equalf(t, "data.usajobs.gov", u.Host, "unexpected source %s", s.BaseURL)
		usajobs++
		require.Equal(t, "usajobs-search", s.Recipe)
		require.Equal(t, "paused", s.Status, "USAJOBS waits for the owner's key")
		require.NotContains(t, u.RawQuery, ";")
		codes := u.Query().Get("JobCategoryCode")
		require.NotEmptyf(t, codes, "%s: scoped by job series", s.BaseURL)
		for _, c := range strings.Split(codes, ";") {
			require.Regexp(t, `^\d{4}$`, c)
		}
	}
	require.Equal(t, 3, usajobs)
}
