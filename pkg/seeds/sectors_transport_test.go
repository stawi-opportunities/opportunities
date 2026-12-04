package seeds

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
)

// The aviation, maritime and logistics sector seeds (owner, 2026-12-04):
// every one names its status, crawls jobs, and is not a host whose terms
// forbid crawling (Emirates Group, Qatar Airways, Royal Caribbean, DSV,
// FedEx, All Cruise Jobs, DP World's Oracle pod). Worldwide boards carry
// no market filter; Amazon, a national hourly board of tens of thousands
// of jobs, is read for its African countries only.
func TestTransportSectorSeeds(t *testing.T) {
	require.NoError(t, stock.LoadDir(filepath.Join("..", "..", "definitions", "stock-recipes")))
	files := map[string]bool{"aviation.json": true, "maritime.json": true, "logistics.json": true}
	seen := map[string]bool{}
	for _, s := range loadRepoSeeds(t) {
		if filepath.Base(filepath.Dir(s.file)) != "sectors" || !files[filepath.Base(s.file)] {
			continue
		}
		seen[s.BaseURL] = true
		require.NotEmptyf(t, s.Status, "%s: status", s.BaseURL)
		require.Equalf(t, []string{"job"}, s.Kinds, "%s: kinds", s.BaseURL)
		require.Falsef(t, crawlpolicy.TermsForbidden(s.BaseURL), "%s: terms forbid it", s.BaseURL)
		require.Falsef(t, s.Informal, "%s: an employer or professional board, not informal", s.BaseURL)
		if s.Recipe != "" {
			require.NotNilf(t, stock.Get(s.Recipe), "%s: stock recipe %q", s.BaseURL, s.Recipe)
		}
	}
	for _, base := range []string{
		"https://www.aviationjobsearch.com",
		"https://careers.saudia.com",
		"https://wilhelmsen.wd3.myworkdayjobs.com/Wilhelmsen",
		"https://www.amazon.jobs",
	} {
		require.Truef(t, seen[base], "%s is seeded", base)
	}
	require.Len(t, seen, 4)
	require.Equal(t, "africa", stock.Get("amazon-jobs-africa").List.LocationFilter)
	require.Empty(t, stock.Get("aviationjobsearch").List.LocationFilter)
}
