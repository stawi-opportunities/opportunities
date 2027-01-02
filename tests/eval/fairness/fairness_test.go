// Package fairnesseval runs the deterministic fairness eval fixture in CI. It
// checks gap computation, k>=5 suppression, complementary suppression, email-
// only separation and report format against synthetic data only; it never
// claims live production numbers.
package fairnesseval

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/fairness"
)

type fixture struct {
	Description    string           `json:"_description"`
	Window         fixtureWindow    `json:"window"`
	ShortlistFloor float64          `json:"shortlist_floor"`
	Groups         []fixtureGroup   `json:"groups"`
	ExposureCells  []fixtureExpCell `json:"exposure_cells"`
}

type fixtureWindow struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
}

type fixtureGroup struct {
	Occupation          string `json:"occupation"`
	GraduationYearBand  string `json:"graduation_year_band"`
	SchoolTier          string `json:"school_tier"`
	Seekers             int    `json:"seekers"`
	MatchedSeekers      int    `json:"matched_seekers"`
	Applications        int    `json:"applications"`
	VerifiedInterviews  int    `json:"verified_interviews"`
	EmailOnlyInterviews int    `json:"email_only_interviews"`
}

type fixtureListing struct {
	Exposures int `json:"exposures"`
}

type fixtureExpCell struct {
	Occupation string           `json:"occupation"`
	Seniority  string           `json:"seniority"`
	Location   string           `json:"location"`
	Seekers    int              `json:"seekers"`
	Listings   []fixtureListing `json:"listings"`
}

func loadFixture(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("fixture.json")
	require.NoError(t, err)
	var f fixture
	require.NoError(t, json.Unmarshal(raw, &f))
	require.NotEmpty(t, f.Description)
	require.Contains(t, strings.ToLower(f.Description), "synthetic")
	require.NotEmpty(t, f.Groups)
	require.NotEmpty(t, f.ExposureCells)
	return f
}

func expand(f fixture) fairness.Dataset {
	var ds fairness.Dataset
	for gi, g := range f.Groups {
		prefix := fmt.Sprintf("syn-g%d-%s-%s-", gi, g.Occupation, g.GraduationYearBand)
		keys := make([]string, 0, g.Seekers)
		for i := 0; i < g.Seekers; i++ {
			key := fmt.Sprintf("%s%02d", prefix, i+1)
			keys = append(keys, key)
			ds.Candidates = append(ds.Candidates, fairness.CandidateInput{
				Key: key, Occupation: g.Occupation,
				GraduationYearBand: g.GraduationYearBand, SchoolTier: g.SchoolTier,
			})
			if i < g.MatchedSeekers {
				ds.MatchedCandidateKeys = append(ds.MatchedCandidateKeys, key)
			}
		}
		for i := 0; i < g.Applications; i++ {
			key := keys[i%len(keys)]
			verified := i < g.VerifiedInterviews
			emailOnly := i >= g.Applications-g.EmailOnlyInterviews && i >= g.VerifiedInterviews
			ds.Outcomes = append(ds.Outcomes, fairness.OutcomeInput{
				CandidateKey: key, Occupation: g.Occupation,
				GraduationYearBand: g.GraduationYearBand, SchoolTier: g.SchoolTier,
				VerifiedInterview: verified, EmailOnlyInterview: emailOnly,
			})
		}
	}
	for ci, c := range f.ExposureCells {
		cell := fairness.ExposureCellInput{
			Occupation: c.Occupation, Seniority: c.Seniority, Location: c.Location,
		}
		for li, l := range c.Listings {
			cell.Listings = append(cell.Listings, fairness.ListingExposureInput{
				Key: fmt.Sprintf("syn-listing-%d-%d", ci, li), Exposures: l.Exposures,
			})
		}
		for i := 0; i < c.Seekers; i++ {
			cell.Seekers = append(cell.Seekers, fmt.Sprintf("syn-seeker-%d-%d", ci, i))
		}
		ds.ExposureCells = append(ds.ExposureCells, cell)
	}
	return ds
}

func TestFairnessEvalFixture(t *testing.T) {
	t.Parallel()
	f := loadFixture(t)
	ds := expand(f)
	opt := fairness.Options{
		Since: f.Window.Since, Until: f.Window.Until,
		ShortlistFloor: f.ShortlistFloor, Now: f.Window.Until,
	}
	report := fairness.Compute(ds, opt)

	require.Equal(t, fairness.StatusMeasured, report.Status)
	require.Equal(t, fairness.MethodologyVersion, report.Methodology.Version)
	require.Equal(t, fairness.MinGroupSize, report.Methodology.Thresholds.MinGroupSize)
	require.Equal(t, 5, report.Methodology.Thresholds.MinGroupSize)
	require.Equal(t, fairness.GapThresholdPP, report.Methodology.Thresholds.GapThresholdPP)
	require.NotEmpty(t, report.Limitations)

	// Every published cell and rate obeys k>=5 suppression.
	for _, dim := range report.Dimensions {
		for _, cell := range dim.Cells {
			require.GreaterOrEqual(t, cell.Seekers, fairness.MinGroupSize, "%s/%s", dim.Dimension, cell.Group)
			for name, rate := range map[string]fairness.RateValue{
				"match": cell.Match, "verified_interview": cell.VerifiedInterview,
				"email_only_interview": cell.EmailOnlyInterview,
			} {
				if rate.Denominator > 0 {
					require.GreaterOrEqual(t, rate.Denominator, fairness.MinGroupSize, "%s/%s/%s", dim.Dimension, cell.Group, name)
				}
				if rate.Numerator > 0 {
					require.GreaterOrEqual(t, rate.Numerator, fairness.MinGroupSize, "%s/%s/%s", dim.Dimension, cell.Group, name)
				}
			}
		}
	}

	// Nurse has a 4-seeker unknown-band cell: all nurse cells and its pooled
	// occupation row are withheld (complementary suppression).
	for _, dim := range report.Dimensions {
		require.True(t, dim.Suppressed, dim.Dimension)
		for _, cell := range dim.Cells {
			require.NotEqual(t, "nurse", cell.Occupation, dim.Dimension)
			require.NotEqual(t, "nurse", cell.Group, dim.Dimension)
		}
	}

	// The synthetic gaps include one exactly at -5 points (not flagged) and
	// two >5-point proxy gaps plus one exposure gap.
	var boundary, teacherInterview, driverMatch, driverInterview bool
	for _, g := range report.Gaps {
		if g.Dimension == fairness.DimensionGraduationYearBand && g.Occupation == "teacher" &&
			g.Group == "2015-2019" && g.Metric == fairness.MetricMatchRate {
			boundary = true
			require.InDelta(t, -5.0, g.GapPP, 0.01)
			require.False(t, g.ExceedsMinimum)
		}
		if g.Dimension == fairness.DimensionGraduationYearBand && g.Occupation == "teacher" &&
			g.Group == "2015-2019" && g.Metric == fairness.MetricVerifiedInterviewRate {
			teacherInterview = true
			require.InDelta(t, 8.33, g.GapPP, 0.01)
			require.True(t, g.ExceedsMinimum)
		}
		if g.Dimension == fairness.DimensionOccupation && g.Group == "driver" && g.Metric == fairness.MetricMatchRate {
			driverMatch = true
			require.True(t, g.ExceedsMinimum)
		}
		if g.Dimension == fairness.DimensionOccupation && g.Group == "driver" && g.Metric == fairness.MetricVerifiedInterviewRate {
			driverInterview = true
			require.True(t, g.ExceedsMinimum)
		}
	}
	require.True(t, boundary)
	require.True(t, teacherInterview)
	require.True(t, driverMatch)
	require.True(t, driverInterview)

	// Email-only evidence is separate from the headline verified rate.
	var teacher2015 fairness.GroupCell
	for _, dim := range report.Dimensions {
		if dim.Dimension != fairness.DimensionGraduationYearBand {
			continue
		}
		for _, cell := range dim.Cells {
			if cell.Occupation == "teacher" && cell.Group == "2015-2019" {
				teacher2015 = cell
			}
		}
	}
	require.Equal(t, 12, teacher2015.VerifiedInterview.Denominator)
	require.Equal(t, 6, teacher2015.VerifiedInterview.Numerator)
	require.Equal(t, 5, teacher2015.EmailOnlyInterview.Numerator)
	require.InDelta(t, 0.5, teacher2015.VerifiedInterview.Rate, 1e-9)
	require.InDelta(t, 5.0/12.0, teacher2015.EmailOnlyInterview.Rate, 1e-4)

	// Exposure cells: nurse 12/3 has a 60pp gap; teacher 10/10 is balanced;
	// driver 2/2 is suppressed (4 exposures < 5).
	require.True(t, report.Exposure.Suppressed)
	require.Len(t, report.Exposure.Cells, 2)
	require.Equal(t, "nurse", report.Exposure.Cells[0].Occupation)
	require.InDelta(t, 60.0, report.Exposure.Cells[0].ExposureGapPP, 1e-9)
	require.True(t, report.Exposure.Cells[0].ExceedsThreshold)
	require.Equal(t, "teacher", report.Exposure.Cells[1].Occupation)
	require.InDelta(t, 0.0, report.Exposure.Cells[1].ExposureGapPP, 1e-9)
	require.False(t, report.Exposure.Cells[1].ExceedsThreshold)

	// Four mitigation candidates, all auditable and never auto-applied.
	require.Len(t, report.Mitigations, 4)
	for _, m := range report.Mitigations {
		require.Equal(t, "candidate_review", m.Status)
		require.False(t, m.Applied)
		require.True(t, m.RequiresHumanReview)
		require.Greater(t, m.GapPP, fairness.GapThresholdPP-0.01)
	}

	// Coverage is honest: school tier unknown only, graduation coverage
	// withheld because of the 4-seeker unknown band, occupation buckets safe.
	require.Equal(t, "withheld_small_groups", report.Coverage[0].Status)
	require.Equal(t, "unknown_only", report.Coverage[1].Status)
	require.Equal(t, 56, report.Coverage[1].Buckets[0].Seekers)
	require.Contains(t, report.Coverage[1].Note, "0% tier coverage")
	require.Equal(t, "reported", report.Coverage[2].Status)
	require.Len(t, report.Coverage[2].Buckets, 3)

	// Report format is aggregate-only and deterministic, with no synthetic
	// internal keys leaking through JSON.
	body, err := json.Marshal(report)
	require.NoError(t, err)
	text := string(body)
	require.NotContains(t, text, "syn-")
	require.NotContains(t, text, "candidate_id")
	require.NotContains(t, text, "opportunity_id")
	require.Contains(t, text, `"methodology"`)
	require.Contains(t, text, `"limitations"`)
	require.Contains(t, text, `"mitigations"`)
	require.Equal(t, report, fairness.Compute(ds, opt))
}
