package seeds

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
)

// Batch 6 (East Africa supply): the Work network's Uganda, Tanzania and
// Rwanda indexes and the official Government of Uganda HCM job portal are
// active, non-informal job sources with the country and stock recipe each
// claims. None is a board from the formerly excluded policy file.
func TestBatch6EastAfricaSupplySeeds(t *testing.T) {
	require.NoError(t, stock.LoadDir(repoRecipesDir))
	want := map[string]struct {
		recipe, country string
	}{
		"https://work.co.ug":             {"work-ug", "UG"},
		"https://work.tz":                {"work-tz", "TZ"},
		"https://workrwanda.net":         {"work-rw", "RW"},
		"https://hr.hcm.go.ug/JobPortal": {"uganda-hcm", "UG"},
	}
	seen := map[string]bool{}
	for _, s := range loadRepoSeeds(t) {
		if !strings.HasSuffix(s.file, "ea-boards-batch6.json") {
			continue
		}
		exp, ok := want[s.BaseURL]
		require.Truef(t, ok, "unexpected seed %s", s.BaseURL)
		seen[s.BaseURL] = true
		require.Equal(t, "active", s.Status, s.BaseURL)
		require.Equal(t, exp.recipe, s.Recipe, s.BaseURL)
		require.Equal(t, exp.country, s.Country, s.BaseURL)
		require.Equal(t, []string{"job"}, s.Kinds, s.BaseURL)
		require.NotEmpty(t, s.Name, s.BaseURL)
		require.Equal(t, "east_africa", s.Region, s.BaseURL)
		require.Falsef(t, s.Informal, "%s: an employer/public job index is not informal", s.BaseURL)
		require.Falsef(t, formerlyExcluded(s.BaseURL), "%s: a formerly excluded board must not be seeded active", s.BaseURL)
		require.NotNilf(t, stock.Get(exp.recipe), "%s: stock recipe %q", s.BaseURL, exp.recipe)
	}
	require.Len(t, seen, len(want))
}
