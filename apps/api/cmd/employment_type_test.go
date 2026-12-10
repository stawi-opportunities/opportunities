package main

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

func TestCanonicalEmploymentType(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"Full-Time", "full_time", true},
		{"full time", "full_time", true},
		{"FULL_TIME", "full_time", true},
		{"permanent", "full_time", true},
		{"fulltime_permanent", "full_time", true},
		{"contractor", "contract", true},
		{"Under Contract", "contract", true},
		{"consultancy", "contract", true},
		{"intern", "internship", true},
		{"internship", "internship", true},
		{"part-time", "part_time", true},
		{"volunteer opportunity", "volunteer", true},
		{"reguilar", "reguilar", true},
		{"job", "", false},
		{"  ", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := canonicalEmploymentType(tc.in)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestEmploymentTypeStoredForms_CoverEverySpellingOfTheKey(t *testing.T) {
	forms := employmentTypeStoredForms("Contract")
	for _, want := range []string{"contract", "contractor", "under contract", "under-contract", "under_contract", "consultancy"} {
		require.Contains(t, forms, want)
	}
	require.NotContains(t, forms, "full time")
	require.Nil(t, employmentTypeStoredForms("job"))
	require.Equal(t, []string{"odd type", "odd-type", "odd_type"}, employmentTypeStoredForms("odd type"))
}

func TestFoldEmploymentTypeBuckets(t *testing.T) {
	got := foldEmploymentTypeBuckets(map[string]int{
		"full time": 10, "full_time": 2, "permanent": 1, "contractor": 4, "contract": 1, "job": 7, "intern": 3, "internship": 1,
	})
	require.Equal(t, map[string]int{"full_time": 13, "contract": 5, "internship": 4}, got)
}

func TestWithoutFacetFilter_DropsOnlyTheFamilysOwnClauses(t *testing.T) {
	filter := []map[string]any{
		{"equals": map[string]any{"country": "KE"}},
		{"equals": map[string]any{"categories": "healthcare"}},
		{"range": map[string]any{"amount_min": map[string]any{"gte": 100}}},
		{"since": "alltime"},
	}
	got := withoutFacetFilter(filter, "country")
	require.Len(t, got, 3)
	require.NotContains(t, got, map[string]any{"equals": map[string]any{"country": "KE"}})
	require.Len(t, withoutFacetFilter(filter, "categories"), 3)
	require.Len(t, withoutFacetFilter(filter, "seniority"), 4)
	require.Len(t, filter, 4, "the input is not modified")
}

func TestNeedsMatchFacets(t *testing.T) {
	kind := map[string]any{"equals": map[string]any{"kind": "job"}}
	require.False(t, needsMatchFacets(searchRequest{}))
	require.False(t, needsMatchFacets(searchRequest{Filter: []map[string]any{kind, {"since": "alltime"}}}))
	require.True(t, needsMatchFacets(searchRequest{Q: "nurse"}))
	require.True(t, needsMatchFacets(searchRequest{Filter: []map[string]any{kind, {"equals": map[string]any{"country": "KE"}}}}))
	require.True(t, needsMatchFacets(searchRequest{Filter: []map[string]any{{"range": map[string]any{"amount_min": map[string]any{"gte": 1}}}}}))
}

func TestCategoryLabels_ReadAsWords(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	reg, err := opportunity.LoadFromDir(filepath.Join(filepath.Dir(file), "..", "..", "..", "definitions", "opportunity-kinds"))
	require.NoError(t, err)
	labels := categoryLabels(reg)
	require.Equal(t, "Domestic Work", labels["domestic-work"])
	require.Equal(t, "Customer Support", labels["customer-support"])
	require.Equal(t, "HR", labels["hr"])
	require.Equal(t, "Security", labels["security"])
}
