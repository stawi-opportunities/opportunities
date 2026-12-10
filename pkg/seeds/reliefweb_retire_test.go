package seeds

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
)

const reliefWebWorldwide = "https://api.reliefweb.int/v2/jobs"

// reliefWebPerCountry returns the per-country ReliefWeb sources listed by
// retirement id.
func reliefWebPerCountry(t *testing.T, id string) []SeedKey {
	t.Helper()
	list, err := Retirements()
	require.NoError(t, err)
	for _, r := range list {
		if r.ID != id {
			continue
		}
		require.True(t, r.Dropped, "%s gives the per-country boards up", id)
		var out []SeedKey
		for _, s := range r.Sources {
			out = append(out, SeedKey{Type: s.SourceType, BaseURL: s.BaseURL})
		}
		return out
	}
	t.Fatalf("retirement %s not found", id)
	return nil
}

// The 26 per-country ReliefWeb sources are given up because the seeded
// worldwide source reads the same API (the same endpoint, the approved
// appname) with no country filter, so it covers every posting they read.
// The second retirement lists exactly the sources of the first.
func TestReliefWebPerCountrySourcesAreCoveredByTheWorldwideSource(t *testing.T) {
	first := reliefWebPerCountry(t, "reliefweb-per-country-2026-12")
	second := reliefWebPerCountry(t, "reliefweb-per-country-2026-12-b")
	require.Len(t, first, 26)
	require.ElementsMatch(t, first, second)

	var worldwide *SeedEntry
	for _, s := range loadRepoSeeds(t) {
		if s.SourceType == domain.SourceAPI && s.BaseURL == reliefWebWorldwide {
			worldwide = &s.SeedEntry
		}
		if u, err := url.Parse(s.BaseURL); err == nil && u.Host == "api.reliefweb.int" {
			require.Equal(t, reliefWebWorldwide, s.BaseURL, "the worldwide source is the only ReliefWeb seed")
		}
	}
	require.NotNil(t, worldwide, "the worldwide ReliefWeb source is seeded")
	require.NotEqual(t, string(domain.SourcePaused), worldwide.Status)

	countries := map[string]bool{}
	for _, k := range first {
		require.Equal(t, domain.SourceAPI, k.Type)
		u, err := url.Parse(k.BaseURL)
		require.NoError(t, err)
		require.Equal(t, reliefWebWorldwide, u.Scheme+"://"+u.Host+u.Path, "%s: the same API as the worldwide source", k.BaseURL)
		q := u.Query()
		require.Equal(t, "country.iso3", q.Get("filter[field]"), "%s: only a country filter", k.BaseURL)
		require.Len(t, q, 2, "%s: only a country filter", k.BaseURL)
		countries[q.Get("filter[value]")] = true
	}
	require.Len(t, countries, 26, "26 distinct countries")

	require.NoError(t, stock.LoadDir(repoRecipesDir))
	rec := stock.Get(worldwide.Recipe)
	require.NotNil(t, rec, "the worldwide stock recipe %s", worldwide.Recipe)
	for k := range rec.List.Params {
		require.NotContains(t, k, "filter", "the worldwide recipe filters nothing out by country")
	}
	require.Equal(t, "page_param", rec.List.Pagination.Mode, "the worldwide recipe pages through every posting")
}

// A dropped retirement gives a board up for good: its sources (and every
// source of a dropped engine type) are matched, a replaced or taken-back
// board is not.
func TestDroppedBoards(t *testing.T) {
	d, err := DroppedBoards()
	require.NoError(t, err)
	cases := []struct {
		name   string
		typ    domain.SourceType
		base   string
		wantID string
	}{
		{"per-country ReliefWeb", domain.SourceAPI, "https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=KEN", "reliefweb-per-country-2026-12"},
		{"dropped engine type", domain.SourceSmartRecruitersAPI, "https://api.smartrecruiters.com/v1/companies/Yassir", "smartrecruiters-robots-2026-11"},
		{"worldwide ReliefWeb", domain.SourceAPI, reliefWebWorldwide, ""},
		{"replaced, not dropped", domain.SourceGenericHTML, "https://www.myjobmag.co.ke", ""},
		{"taken back", domain.SourceAPI, "https://remoteok.com", ""},
		{"same URL, other type", domain.SourceGenericHTML, "https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=KEN", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := d.Match(tc.typ, tc.base)
			require.Equal(t, tc.wantID != "", ok)
			require.Equal(t, tc.wantID, id)
		})
	}
}
