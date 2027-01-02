package fairness

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGraduationYearBand_UsesOnlyStructuredCompletionYears(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		history []map[string]any
		want    string
	}{
		{name: "missing", history: nil, want: GraduationBandUnknown},
		{name: "empty rows", history: []map[string]any{{}}, want: GraduationBandUnknown},
		{name: "year string", history: []map[string]any{{"end_date": "2024"}}, want: GraduationBand2020_2024},
		{name: "year-month string", history: []map[string]any{{"end_date": "2018-06"}}, want: GraduationBand2015_2019},
		{name: "present ignored", history: []map[string]any{{"end_date": "present"}}, want: GraduationBandUnknown},
		{name: "start date ignored", history: []map[string]any{{"start_date": "2020"}}, want: GraduationBandUnknown},
		{name: "older band", history: []map[string]any{{"end_date": "2008"}}, want: GraduationBandThrough2009},
		{name: "new band", history: []map[string]any{{"end_date": "2025"}}, want: GraduationBand2025Plus},
		{name: "latest across rows", history: []map[string]any{{"end_date": "2018"}, {"end_date": "2024"}}, want: GraduationBand2020_2024},
		{name: "numeric year", history: []map[string]any{{"end_date": float64(2022)}}, want: GraduationBand2020_2024},
		{name: "out of range ignored", history: []map[string]any{{"end_date": "1800"}}, want: GraduationBandUnknown},
		{name: "free text year ignored", history: []map[string]any{{"notes": "graduated 2024"}}, want: GraduationBandUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, GraduationYearBand(tc.history))
		})
	}
	require.Equal(t, GraduationBand2020_2024, GraduationYearBandJSON(`[{"end_date":"2023"}]`))
	require.Equal(t, GraduationBandUnknown, GraduationYearBandJSON(`not json`))
	require.Equal(t, GraduationBandUnknown, GraduationYearBandJSON(``))
}

func TestSchoolTier_IsExplicitlyUnknown(t *testing.T) {
	t.Parallel()
	require.Equal(t, SchoolTierUnknown, SchoolTier())
}

func TestOccupationFromFields_NormalizesAndFallsBack(t *testing.T) {
	t.Parallel()
	require.Equal(t, "accountant", OccupationFromFields("Senior Accountant", "Bookkeeper", ""))
	require.Equal(t, "bookkeeper", OccupationFromFields("", "Bookkeeper", ""))
	require.Equal(t, "nurse", OccupationFromFields("", "", `["Nurse - ICU","Nurse"]`))
	require.Equal(t, OccupationUnknown, OccupationFromFields("", "", ""))
}

func TestNormalizeExposureKeys(t *testing.T) {
	t.Parallel()
	require.Equal(t, "mid-level", NormalizeSeniority("  Mid-Level "))
	require.Equal(t, "unknown", NormalizeSeniority(""))
	require.Equal(t, "remote", NormalizeLocation("KE", true))
	require.Equal(t, "remote", NormalizeLocationCell(" REMOTE "))
	require.Equal(t, "KE", NormalizeLocation(" ke ", false))
	require.Equal(t, "unknown", NormalizeLocation("", false))
}

func TestWindowFor_BoundsDays(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	since, until := WindowFor(0, now)
	require.Equal(t, now, until)
	require.Equal(t, now.Add(-DefaultWindowDays*24*time.Hour), since)
	since, until = WindowFor(999, now)
	require.Equal(t, now, until)
	require.Equal(t, now.Add(-MaximumWindowDays*24*time.Hour), since)
}
