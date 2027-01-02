package fairness

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func keys(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return out
}

func candidateSet(occ, band, prefix string, n int, matched int) ([]CandidateInput, []string) {
	ks := keys(prefix, n)
	cands := make([]CandidateInput, 0, n)
	for _, k := range ks {
		cands = append(cands, CandidateInput{
			Key: k, Occupation: occ, GraduationYearBand: band, SchoolTier: SchoolTierUnknown,
		})
	}
	return cands, ks[:min(matched, len(ks))]
}

func outcomeSet(occ, band, prefix string, n, verified, emailOnly int) []OutcomeInput {
	ks := keys(prefix, n)
	out := make([]OutcomeInput, 0, n)
	for i, k := range ks {
		out = append(out, OutcomeInput{
			CandidateKey: k, Occupation: occ, GraduationYearBand: band,
			SchoolTier:         SchoolTierUnknown,
			VerifiedInterview:  i < verified,
			EmailOnlyInterview: i >= n-emailOnly,
		})
	}
	return out
}

func fixtureDataset() Dataset {
	var ds Dataset
	addCand := func(occ, band string, n, matched int) {
		prefix := "cand-" + occ + "-" + band + "-"
		c, m := candidateSet(occ, band, prefix, n, matched)
		ds.Candidates = append(ds.Candidates, c...)
		ds.MatchedCandidateKeys = append(ds.MatchedCandidateKeys, m...)
	}
	addCand("nurse", GraduationBand2020_2024, 10, 9)
	addCand("nurse", GraduationBand2015_2019, 10, 8)
	addCand("nurse", GraduationBandUnknown, 4, 3)
	addCand("teacher", GraduationBand2020_2024, 12, 9)
	addCand("teacher", GraduationBand2015_2019, 10, 7)
	addCand("driver", GraduationBand2020_2024, 10, 9)

	ds.Outcomes = append(ds.Outcomes, outcomeSet("nurse", GraduationBand2020_2024, "cand-nurse-"+GraduationBand2020_2024+"-", 10, 8, 0)...)
	ds.Outcomes = append(ds.Outcomes, outcomeSet("nurse", GraduationBand2015_2019, "cand-nurse-"+GraduationBand2015_2019+"-", 10, 5, 5)...)
	ds.Outcomes = append(ds.Outcomes, outcomeSet("teacher", GraduationBand2020_2024, "cand-teacher-"+GraduationBand2020_2024+"-", 12, 5, 0)...)
	teacher2015 := outcomeSet("teacher", GraduationBand2015_2019, "cand-teacher-"+GraduationBand2015_2019+"-", 12, 6, 5)
	// 12 applications from the 10 candidates in that group.
	for i := 10; i < 12; i++ {
		teacher2015[i].CandidateKey = fmt.Sprintf("cand-teacher-%s-%d", GraduationBand2015_2019, i-9)
	}
	ds.Outcomes = append(ds.Outcomes, teacher2015...)
	ds.Outcomes = append(ds.Outcomes, outcomeSet("driver", GraduationBand2020_2024, "cand-driver-"+GraduationBand2020_2024+"-", 10, 8, 0)...)

	ds.ExposureCells = []ExposureCellInput{
		{
			Occupation: "nurse", Seniority: "mid", Location: "KE",
			Listings: []ListingExposureInput{{Key: "listing-a", Exposures: 12}, {Key: "listing-b", Exposures: 3}},
			Seekers:  keys("seeker-n-", 8),
		},
		{
			Occupation: "teacher", Seniority: "senior", Location: "KE",
			Listings: []ListingExposureInput{{Key: "listing-c", Exposures: 10}, {Key: "listing-d", Exposures: 10}},
			Seekers:  keys("seeker-t-", 10),
		},
		{
			Occupation: "driver", Seniority: "mid", Location: "remote",
			Listings: []ListingExposureInput{{Key: "listing-e", Exposures: 2}, {Key: "listing-f", Exposures: 2}},
			Seekers:  keys("seeker-d-", 6),
		},
	}
	return ds
}

func TestCompute_MeasuredFixtureGapsSuppressionAndMitigations(t *testing.T) {
	t.Parallel()
	until := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	opt := Options{
		Since: until.Add(-90 * 24 * time.Hour), Until: until, ShortlistFloor: 0.7, Now: until,
	}
	report := Compute(fixtureDataset(), opt)
	require.Equal(t, StatusMeasured, report.Status)
	require.Equal(t, MethodologyVersion, report.Methodology.Version)
	require.Equal(t, MinGroupSize, report.Methodology.Thresholds.MinGroupSize)
	require.Equal(t, GapThresholdPP, report.Methodology.Thresholds.GapThresholdPP)
	require.NotEmpty(t, report.Limitations)
	require.Contains(t, report.Summary, "mitigation candidate")
	require.Len(t, report.Coverage, 3)

	// School tier is unavailable and honestly reported as unknown-only.
	schoolCov := report.Coverage[1]
	require.Equal(t, DimensionSchoolTier, schoolCov.Attribute)
	require.Equal(t, "unknown_only", schoolCov.Status)
	require.Contains(t, schoolCov.Note, "0% tier coverage")
	require.Len(t, schoolCov.Buckets, 1)
	require.Equal(t, SchoolTierUnknown, schoolCov.Buckets[0].Value)
	require.Equal(t, 56, schoolCov.Buckets[0].Seekers)

	// Graduation coverage is withheld because the unknown band has 4 seekers.
	require.Equal(t, "withheld_small_groups", report.Coverage[0].Status)
	require.Empty(t, report.Coverage[0].Buckets)

	// Nurse has a 4-seeker unknown-band cell, so complementary suppression
	// removes every nurse cell and the pooled occupation row across dimensions.
	for _, dim := range report.Dimensions {
		require.True(t, dim.Suppressed, dim.Dimension)
		for _, cell := range dim.Cells {
			require.NotEqual(t, "nurse", cell.Occupation, dim.Dimension)
			require.NotEqual(t, "nurse", cell.Group, dim.Dimension)
			require.GreaterOrEqual(t, cell.Seekers, MinGroupSize)
		}
	}

	// Grad cells published for teacher and driver.
	grad := report.Dimensions[0]
	require.Len(t, grad.Cells, 3)
	var teacher2020, teacher2015 GroupCell
	for _, cell := range grad.Cells {
		if cell.Occupation == "teacher" && cell.Group == GraduationBand2020_2024 {
			teacher2020 = cell
		}
		if cell.Occupation == "teacher" && cell.Group == GraduationBand2015_2019 {
			teacher2015 = cell
		}
	}
	require.Equal(t, 12, teacher2020.Match.Denominator)
	require.Equal(t, 9, teacher2020.Match.Numerator)
	require.InDelta(t, 0.75, teacher2020.Match.Rate, 1e-9)
	require.Equal(t, 12, teacher2015.VerifiedInterview.Denominator)
	require.Equal(t, 6, teacher2015.VerifiedInterview.Numerator)
	require.InDelta(t, 0.5, teacher2015.VerifiedInterview.Rate, 1e-9)
	// Email-only evidence is reported separately and never added to headline.
	require.Equal(t, 5, teacher2015.EmailOnlyInterview.Numerator)
	require.InDelta(t, 5.0/12.0, teacher2015.EmailOnlyInterview.Rate, 1e-4)

	// Gap at exactly -5 points is not flagged; +8.33 points is.
	foundBoundary, foundInterview := false, false
	for _, g := range report.Gaps {
		if g.Dimension == DimensionGraduationYearBand && g.Occupation == "teacher" && g.Group == GraduationBand2015_2019 {
			switch g.Metric {
			case MetricMatchRate:
				foundBoundary = true
				require.InDelta(t, -5.0, g.GapPP, 1e-9)
				require.False(t, g.ExceedsMinimum, "exactly 5 points does not exceed the >5 threshold")
			case MetricVerifiedInterviewRate:
				foundInterview = true
				require.InDelta(t, 8.33, g.GapPP, 0.01)
				require.True(t, g.ExceedsMinimum)
			}
		}
	}
	require.True(t, foundBoundary)
	require.True(t, foundInterview)

	// Exposure measurement publishes two comparable cells and suppresses the
	// 4-exposure driver cell.
	require.True(t, report.Exposure.Suppressed)
	require.Len(t, report.Exposure.Cells, 2)
	require.Equal(t, "nurse", report.Exposure.Cells[0].Occupation)
	require.InDelta(t, 60.0, report.Exposure.Cells[0].ExposureGapPP, 1e-9)
	require.True(t, report.Exposure.Cells[0].ExceedsThreshold)
	require.Equal(t, "teacher", report.Exposure.Cells[1].Occupation)
	require.InDelta(t, 0.0, report.Exposure.Cells[1].ExposureGapPP, 1e-9)
	require.False(t, report.Exposure.Cells[1].ExceedsThreshold)

	// Mitigation candidates: one teacher interview gap + two driver
	// occupation gaps + one nurse exposure gap. None is auto-applied.
	require.Len(t, report.Mitigations, 4)
	for _, m := range report.Mitigations {
		require.Equal(t, "candidate_review", m.Status)
		require.False(t, m.Applied)
		require.True(t, m.RequiresHumanReview)
		require.NotEmpty(t, m.ID)
		require.NotEmpty(t, m.Action)
		require.Greater(t, m.GapPP, GapThresholdPP-0.01)
	}

	// Report marshals without any candidate or listing identifiers.
	body, err := json.Marshal(report)
	require.NoError(t, err)
	text := string(body)
	require.NotContains(t, text, "cand-")
	require.NotContains(t, text, "listing-")
	require.NotContains(t, text, "seeker-")
	require.NotContains(t, text, "candidate_id")
	require.NotContains(t, text, "opportunity_id")

	// Deterministic for the same input/options.
	again := Compute(fixtureDataset(), opt)
	require.Equal(t, report, again)
}

func TestCompute_SuppressesSmallPositiveNumerators(t *testing.T) {
	t.Parallel()
	until := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	cands, matched := candidateSet("nurse", GraduationBand2020_2024, "cand-", 10, 3)
	report := Compute(Dataset{
		Candidates: cands, MatchedCandidateKeys: matched,
	}, Options{Until: until, Since: until.Add(-24 * time.Hour), ShortlistFloor: 0.7})
	require.Equal(t, StatusInsufficientData, report.Status)
	require.True(t, strings.HasPrefix(report.Summary, InsufficientSummaryText))
	for _, dim := range report.Dimensions {
		require.Empty(t, dim.Cells)
		require.True(t, dim.Suppressed)
	}
	require.Empty(t, report.Exposure.Cells)
	require.Empty(t, report.Mitigations)
}

func TestCompute_EmptyIsInsufficientNotZeroClaims(t *testing.T) {
	t.Parallel()
	report := Compute(Dataset{}, Options{})
	require.Equal(t, StatusInsufficientData, report.Status)
	require.True(t, strings.HasPrefix(report.Summary, InsufficientSummaryText))
	require.Empty(t, report.Mitigations)
	require.Empty(t, report.Exposure.Cells)
	for _, cov := range report.Coverage {
		require.NotEqual(t, "reported", cov.Status)
	}
}
