// Package fairness computes aggregate-only fairness metrics for matching and
// outcome evidence, and turns measurable gaps into auditable review
// candidates. It never returns candidate identifiers and suppresses every
// group smaller than the k>=5 threshold.
package fairness

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// MethodologyVersion identifies the definitions and suppression rules used
	// by a report. Bump it whenever a definition or threshold changes.
	MethodologyVersion = "fairness-v1"

	// MinGroupSize is the minimum number of distinct seekers a cell must
	// represent before any rate or count is published. Positive numerators
	// smaller than this are also suppressed.
	MinGroupSize = 5

	// GapThresholdPP is the absolute percentage-point threshold above which a
	// gap produces a mitigation candidate. The roadmap proposal is 5 points.
	GapThresholdPP = 5.0

	// DefaultWindowDays is the default report window when the caller does not
	// choose one.
	DefaultWindowDays = 90

	// MaximumWindowDays bounds a requested report window.
	MaximumWindowDays = 365
)

// Graduation year bands. Bands are fixed so reports are comparable over time.
const (
	GraduationBandThrough2009 = "through-2009"
	GraduationBand2010_2014   = "2010-2014"
	GraduationBand2015_2019   = "2015-2019"
	GraduationBand2020_2024   = "2020-2024"
	GraduationBand2025Plus    = "2025-plus"
	GraduationBandUnknown     = "unknown"

	// SchoolTierUnknown is the only school-tier bucket: no school-tier field
	// exists in stored profiles and no tier is inferred from school names.
	SchoolTierUnknown = "unknown"

	// OccupationUnknown is the bucket for profiles without a usable title.
	OccupationUnknown = "(unknown)"
)

// Dimension names used in the report.
const (
	DimensionGraduationYearBand = "graduation_year_band"
	DimensionSchoolTier         = "school_tier"
	DimensionOccupation         = "occupation"
)

// Metric names used in gaps and mitigations.
const (
	MetricMatchRate             = "match_rate"
	MetricVerifiedInterviewRate = "verified_interview_rate"
	MetricExposureGap           = "exposure_gap"
)

// Report status values.
const (
	StatusMeasured          = "measured"
	StatusInsufficientData  = "insufficient_data"
	InsufficientSummaryText = "Insufficient data / no gaps measurable yet"
)

// Options configures a report calculation.
type Options struct {
	Since          time.Time `json:"since"`
	Until          time.Time `json:"until"`
	ShortlistFloor float64   `json:"shortlist_floor"`
	// Now is the report generation time. It is reported but never participates
	// in the metric computation, keeping the same dataset deterministic.
	Now time.Time `json:"-"`
}

// Window describes the observation period of a report.
type Window struct {
	Days  int       `json:"days"`
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
}

// Thresholds are the fixed rules applied by this methodology version.
type Thresholds struct {
	MinGroupSize   int     `json:"min_group_size"`
	GapThresholdPP float64 `json:"gap_threshold_percentage_points"`
	ShortlistFloor float64 `json:"shortlist_floor"`
}

// Definition is one metric definition exposed in the report methodology.
type Definition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ProxyAttribute describes how a proxy dimension is stored and derived.
type ProxyAttribute struct {
	Name            string   `json:"name"`
	Source          string   `json:"source"`
	Derivation      string   `json:"derivation"`
	Buckets         []string `json:"buckets,omitempty"`
	Available       bool     `json:"available"`
	MissingDataNote string   `json:"missing_data_note,omitempty"`
}

// Methodology is the transparent, versioned explanation of the report.
type Methodology struct {
	Version             string           `json:"version"`
	Thresholds          Thresholds       `json:"thresholds"`
	ReferenceRule       string           `json:"reference_rule"`
	SuppressionRule     string           `json:"suppression_rule"`
	OutcomeEvidenceRule string           `json:"outcome_evidence_rule"`
	ExposureRule        string           `json:"exposure_rule"`
	MitigationRule      string           `json:"mitigation_rule"`
	Definitions         []Definition     `json:"definitions"`
	ProxyAttributes     []ProxyAttribute `json:"proxy_attributes"`
}

// CoverageBucket is one aggregate count for an attribute bucket. Buckets are
// only present when every bucket and the total meet MinGroupSize.
type CoverageBucket struct {
	Value   string `json:"value"`
	Seekers int    `json:"seekers"`
}

// Coverage records how many profiles carry a usable proxy value. It withholds
// all buckets when any bucket is smaller than MinGroupSize so the withheld
// count cannot be inferred from a published total.
type Coverage struct {
	Attribute string           `json:"attribute"`
	Status    string           `json:"status"` // reported, unknown_only, withheld_small_groups
	Note      string           `json:"note,omitempty"`
	Buckets   []CoverageBucket `json:"buckets,omitempty"`
}

// RateValue is one aggregate rate. Denominator zero means the cohort had no
// eligible base for that metric; Rate is then zero and should be read as not
// applicable.
type RateValue struct {
	Numerator   int     `json:"numerator"`
	Denominator int     `json:"denominator"`
	Rate        float64 `json:"rate"`
}

// GroupCell is one published proxy group × occupation cell.
type GroupCell struct {
	Occupation         string    `json:"occupation,omitempty"`
	Group              string    `json:"group"`
	Seekers            int       `json:"seekers"`
	Match              RateValue `json:"match"`
	VerifiedInterview  RateValue `json:"verified_interview"`
	EmailOnlyInterview RateValue `json:"email_only_interview"`
}

// DimensionReport is one audited dimension. Suppressed is true when at least
// one raw cell in the dimension was withheld under the suppression rule.
type DimensionReport struct {
	Dimension  string      `json:"dimension"`
	Suppressed bool        `json:"suppressed"`
	Cells      []GroupCell `json:"cells"`
}

// GapFinding compares one published cell with the reference cell. GapPP is
// signed: cell rate minus reference rate in percentage points.
type GapFinding struct {
	Dimension      string  `json:"dimension"`
	Metric         string  `json:"metric"`
	Occupation     string  `json:"occupation,omitempty"`
	Group          string  `json:"group"`
	ReferenceGroup string  `json:"reference_group"`
	CellRate       float64 `json:"cell_rate"`
	ReferenceRate  float64 `json:"reference_rate"`
	GapPP          float64 `json:"gap_pp"`
	ExceedsMinimum bool    `json:"exceeds_threshold"`
}

// ExposureCell reports exposure distribution across comparable listings. No
// listing id or title is included. All cells have at least MinGroupSize
// exposures, MinGroupSize distinct seekers and at least two listings.
type ExposureCell struct {
	Occupation       string  `json:"occupation"`
	Seniority        string  `json:"seniority"`
	Location         string  `json:"location"`
	Exposures        int     `json:"exposures"`
	DistinctSeekers  int     `json:"distinct_seekers"`
	Listings         int     `json:"listings"`
	MaxListingShare  float64 `json:"max_listing_share"`
	MinListingShare  float64 `json:"min_listing_share"`
	ExposureGapPP    float64 `json:"exposure_gap_pp"`
	ExceedsThreshold bool    `json:"exceeds_threshold"`
}

// ExposureReport groups comparable-listing exposure cells.
type ExposureReport struct {
	Definition string         `json:"definition"`
	Suppressed bool           `json:"suppressed"`
	Cells      []ExposureCell `json:"cells"`
}

// Mitigation is a deterministic, auditable candidate action for a gap above
// the threshold. It is never applied automatically.
type Mitigation struct {
	ID                  string  `json:"id"`
	Kind                string  `json:"kind"`
	Status              string  `json:"status"`
	Metric              string  `json:"metric"`
	Dimension           string  `json:"dimension"`
	Group               string  `json:"group,omitempty"`
	Occupation          string  `json:"occupation,omitempty"`
	Seniority           string  `json:"seniority,omitempty"`
	Location            string  `json:"location,omitempty"`
	ReferenceGroup      string  `json:"reference_group,omitempty"`
	GapPP               float64 `json:"gap_pp"`
	ThresholdPP         float64 `json:"threshold_pp"`
	Applied             bool    `json:"applied"`
	RequiresHumanReview bool    `json:"requires_human_review"`
	Action              string  `json:"action"`
}

// Report is the privacy-safe fairness report returned by the admin and public
// surfaces and accepted by the deterministic CI eval.
type Report struct {
	GeneratedAt time.Time         `json:"generated_at"`
	Status      string            `json:"status"`
	Summary     string            `json:"summary"`
	Methodology Methodology       `json:"methodology"`
	Window      Window            `json:"window"`
	Coverage    []Coverage        `json:"coverage"`
	Dimensions  []DimensionReport `json:"dimensions"`
	Gaps        []GapFinding      `json:"gaps"`
	Exposure    ExposureReport    `json:"exposure"`
	Mitigations []Mitigation      `json:"mitigations"`
	Limitations []string          `json:"limitations"`
}

// DefaultShortlistFloor mirrors matching.DefaultFreeShortlistMinScore without
// importing matching into the pure report definitions.
const DefaultShortlistFloor = 0.70

func defaultMethodology(floor float64) Methodology {
	return Methodology{
		Version: MethodologyVersion,
		Thresholds: Thresholds{
			MinGroupSize:   MinGroupSize,
			GapThresholdPP: GapThresholdPP,
			ShortlistFloor: floor,
		},
		ReferenceRule:       "Within each occupation and proxy dimension, the reference is the publishable cell with the largest seeker count; ties break alphabetically by group name. For the occupation dimension, the reference is the publishable occupation with the largest seeker count; ties break alphabetically by occupation.",
		SuppressionRule:     fmt.Sprintf("Cells with fewer than %d distinct seekers are withheld. Positive counts below %d are withheld, and interview rates require at least %d applications and %d distinct applicants. If any proxy cell in an occupation is withheld, every cell and the pooled occupation row for that occupation are withheld across all dimensions (complementary suppression). No totals, margins or suppressed-cell counts are published.", MinGroupSize, MinGroupSize, MinGroupSize, MinGroupSize),
		OutcomeEvidenceRule: "Headline verified interview rate counts applications with an active, counted, undisputed interview milestone whose fused evidence is ats_reported or corroborated, and whose application state is not disputed. Email-only interviews (email_detected/email_confirmed) are reported separately and never added to the headline. candidate_reported evidence is not counted.",
		ExposureRule:        "Exposure is a visible match row on a live listing within the window. Comparable-listing cells group listings by normalized occupation, seniority and location (remote or country). Exposure gap is the percentage-point spread between the most and least exposed listing shares in a cell; only cells with at least 5 exposures, 5 distinct seekers and 2 listings are published.",
		MitigationRule:      fmt.Sprintf("Gaps whose absolute value exceeds %.1f percentage points generate deterministic candidate mitigations with applied=false and requires_human_review=true. No ranking, match order, listing exposure or outcome is changed automatically.", GapThresholdPP),
		Definitions: []Definition{
			{Name: MetricMatchRate, Description: "Seekers in the group with at least one visible match in the window divided by seekers in the group with a candidate profile created by the window end. A visible match is an active (not overflow, dismissed or retired) candidate_matches row at or above the shortlist floor on a live listing, not marked not_for_me."},
			{Name: MetricVerifiedInterviewRate, Description: "Applications applied in the window with an ats_reported or corroborated, active, counted, undisputed interview milestone divided by applications applied in the window."},
			{Name: MetricExposureGap, Description: "Percentage-point difference between the largest and smallest listing exposure share within a comparable occupation/seniority/location cell."},
		},
		ProxyAttributes: []ProxyAttribute{
			{
				Name:            DimensionGraduationYearBand,
				Source:          "candidate_profiles.education_history structured rows (end_date)",
				Derivation:      "Latest four-digit completion year in end_date; free-text education, start_date and present are ignored. Missing or unparseable values are the explicit unknown band.",
				Buckets:         GraduationBandOrder(),
				Available:       true,
				MissingDataNote: "Coverage depends on candidates having structured education history with a year; missing values remain in the unknown band rather than being inferred from free text.",
			},
			{
				Name:            DimensionSchoolTier,
				Source:          "not stored in candidate_profiles or education_history",
				Derivation:      "No tier is derived or guessed from school names; every profile is bucketed as unknown.",
				Buckets:         []string{SchoolTierUnknown},
				Available:       false,
				MissingDataNote: "School tier is unavailable in current data, so no school-tier gap is measurable yet.",
			},
			{
				Name:       DimensionOccupation,
				Source:     "candidate_profiles.target_job_title, else current_title, else first preferred_roles entry",
				Derivation: "Same normalization as the matching supply-gap report (lower case, drop parentheses and leading seniority words). Missing titles bucket as (unknown).",
				Available:  true,
			},
		},
	}
}

// GraduationBandOrder returns the fixed bucket order for graduation bands.
func GraduationBandOrder() []string {
	return []string{
		GraduationBandThrough2009,
		GraduationBand2010_2014,
		GraduationBand2015_2019,
		GraduationBand2020_2024,
		GraduationBand2025Plus,
		GraduationBandUnknown,
	}
}

func sortedStrings(in map[string]bool) []string {
	out := make([]string, 0, len(in))
	for k := range in {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func cleanText(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	return s
}
