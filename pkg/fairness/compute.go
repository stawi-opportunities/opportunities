package fairness

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// CandidateInput is one seeker profile observation in the report cohort. Key
// is internal to deduplication and is never returned in the report.
type CandidateInput struct {
	Key                string `json:"key"`
	Occupation         string `json:"occupation"`
	GraduationYearBand string `json:"graduation_year_band"`
	SchoolTier         string `json:"school_tier"`
}

// OutcomeInput is one application applied in the report window, attributed to
// its seeker's proxy attributes. Key is internal and never returned.
type OutcomeInput struct {
	CandidateKey       string `json:"candidate_key"`
	Occupation         string `json:"occupation"`
	GraduationYearBand string `json:"graduation_year_band"`
	SchoolTier         string `json:"school_tier"`
	VerifiedInterview  bool   `json:"verified_interview"`
	EmailOnlyInterview bool   `json:"email_only_interview"`
}

// ListingExposureInput is one listing's exposure count inside a comparable
// cell. Key is internal and never returned.
type ListingExposureInput struct {
	Key       string `json:"key"`
	Exposures int    `json:"exposures"`
}

// ExposureCellInput is one comparable-listing cell; Seekers are the distinct
// internal seeker keys exposed in the cell.
type ExposureCellInput struct {
	Occupation string                 `json:"occupation"`
	Seniority  string                 `json:"seniority"`
	Location   string                 `json:"location"`
	Listings   []ListingExposureInput `json:"listings"`
	Seekers    []string               `json:"seekers"`
}

// Dataset is the aggregate input to Compute. Server-side loading converts raw
// rows into this shape without copying names, contact details or documents.
type Dataset struct {
	Candidates           []CandidateInput    `json:"candidates"`
	MatchedCandidateKeys []string            `json:"matched_candidate_keys"`
	Outcomes             []OutcomeInput      `json:"outcomes"`
	ExposureCells        []ExposureCellInput `json:"exposure_cells"`
}

type cellAcc struct {
	seekers       map[string]struct{}
	cohortSeekers int
	matched       int
	applications  int
	applicants    map[string]struct{}
	verified      int
	emailOnly     int
}

func newCellAcc() *cellAcc {
	return &cellAcc{seekers: map[string]struct{}{}, applicants: map[string]struct{}{}}
}

func (a *cellAcc) addCandidate(candidateKey string, matched bool) {
	a.seekers[candidateKey] = struct{}{}
	a.cohortSeekers++
	if matched {
		a.matched++
	}
}

func (a *cellAcc) addOutcome(candidateKey string, verified, emailOnly bool) {
	a.seekers[candidateKey] = struct{}{}
	a.applications++
	a.applicants[candidateKey] = struct{}{}
	if verified {
		a.verified++
	}
	if emailOnly {
		a.emailOnly++
	}
}

func (a *cellAcc) publishable() bool {
	if len(a.seekers) < MinGroupSize || a.cohortSeekers < MinGroupSize {
		return false
	}
	if a.matched != 0 && a.matched < MinGroupSize {
		return false
	}
	if a.applications > 0 {
		if a.applications < MinGroupSize || len(a.applicants) < MinGroupSize {
			return false
		}
		if a.verified != 0 && a.verified < MinGroupSize {
			return false
		}
		if a.emailOnly != 0 && a.emailOnly < MinGroupSize {
			return false
		}
	}
	return true
}

func (a *cellAcc) cell(occupation, group string) GroupCell {
	return GroupCell{
		Occupation: occupation,
		Group:      group,
		Seekers:    len(a.seekers),
		Match: RateValue{
			Numerator:   a.matched,
			Denominator: a.cohortSeekers,
			Rate:        rate4(a.matched, a.cohortSeekers),
		},
		VerifiedInterview: RateValue{
			Numerator:   a.verified,
			Denominator: a.applications,
			Rate:        rate4(a.verified, a.applications),
		},
		EmailOnlyInterview: RateValue{
			Numerator:   a.emailOnly,
			Denominator: a.applications,
			Rate:        rate4(a.emailOnly, a.applications),
		},
	}
}

// Compute builds the aggregate fairness report from a Dataset and options.
// It is pure and deterministic for a given input: the same dataset and options
// produce the same report apart from Options.Now.
func Compute(ds Dataset, opt Options) Report {
	if opt.Until.IsZero() {
		opt.Until = time.Now().UTC()
	}
	if opt.Since.IsZero() {
		opt.Since = opt.Until.Add(-DefaultWindowDays * 24 * time.Hour)
	}
	if opt.Now.IsZero() {
		opt.Now = opt.Until
	}
	if opt.ShortlistFloor <= 0 || opt.ShortlistFloor > 1 {
		opt.ShortlistFloor = DefaultShortlistFloor
	}
	days := int(math.Round(opt.Until.Sub(opt.Since).Hours() / 24))
	if days < 0 {
		days = 0
	}

	matched := map[string]bool{}
	for _, key := range ds.MatchedCandidateKeys {
		matched[key] = true
	}

	gradRaw := map[string]*cellAcc{}
	schoolRaw := map[string]*cellAcc{}
	occRaw := map[string]*cellAcc{}

	get := func(m map[string]*cellAcc, key string) *cellAcc {
		a := m[key]
		if a == nil {
			a = newCellAcc()
			m[key] = a
		}
		return a
	}

	coverageFor := func(attr string, buckets map[string]int, note string) Coverage {
		total := 0
		for _, n := range buckets {
			total += n
			if n < MinGroupSize {
				return Coverage{Attribute: attr, Status: "withheld_small_groups", Note: "All buckets are withheld because at least one bucket, or the total, has fewer than " + fmt.Sprint(MinGroupSize) + " seekers; no bucket counts are published."}
			}
		}
		if total < MinGroupSize {
			return Coverage{Attribute: attr, Status: "withheld_small_groups", Note: "All buckets are withheld because the cohort has fewer than " + fmt.Sprint(MinGroupSize) + " seekers."}
		}
		keys := sortedStringKeys(buckets)
		out := make([]CoverageBucket, 0, len(keys))
		for _, k := range keys {
			out = append(out, CoverageBucket{Value: k, Seekers: buckets[k]})
		}
		return Coverage{Attribute: attr, Status: "reported", Note: note, Buckets: out}
	}

	gradCoverage := map[string]int{}
	schoolCoverage := map[string]int{}
	occCoverage := map[string]int{}

	for _, c := range ds.Candidates {
		key := strings.TrimSpace(c.Key)
		if key == "" {
			continue
		}
		occ := cleanText(c.Occupation, OccupationUnknown)
		band := cleanText(c.GraduationYearBand, GraduationBandUnknown)
		tier := cleanText(c.SchoolTier, SchoolTierUnknown)
		gradCoverage[band]++
		schoolCoverage[tier]++
		occCoverage[occ]++

		get(gradRaw, occ+"|"+band).addCandidate(key, matched[key])
		get(schoolRaw, occ+"|"+tier).addCandidate(key, matched[key])
		get(occRaw, occ).addCandidate(key, matched[key])
	}

	for _, o := range ds.Outcomes {
		key := strings.TrimSpace(o.CandidateKey)
		if key == "" {
			key = "unknown-outcome"
		}
		occ := cleanText(o.Occupation, OccupationUnknown)
		band := cleanText(o.GraduationYearBand, GraduationBandUnknown)
		tier := cleanText(o.SchoolTier, SchoolTierUnknown)
		g := get(gradRaw, occ+"|"+band)
		g.addOutcome(key, o.VerifiedInterview, o.EmailOnlyInterview)
		s := get(schoolRaw, occ+"|"+tier)
		s.addOutcome(key, o.VerifiedInterview, o.EmailOnlyInterview)
		op := get(occRaw, occ)
		op.addOutcome(key, o.VerifiedInterview, o.EmailOnlyInterview)
	}

	// Quarantine an occupation whenever any raw graduation or school-tier cell
	// in it cannot be published. This prevents inferring a withheld cell from
	// any other dimension or the pooled occupation row.
	quarantined := map[string]bool{}
	for k, a := range gradRaw {
		if !a.publishable() {
			quarantined[splitCellKey(k)] = true
		}
	}
	for k, a := range schoolRaw {
		if !a.publishable() {
			quarantined[splitCellKey(k)] = true
		}
	}

	buildProxyDimension := func(dim string, raw map[string]*cellAcc, groupLabel func(string) string) DimensionReport {
		cells := make([]GroupCell, 0)
		suppressed := false
		for k, a := range raw {
			occ, grp := splitCellPair(k)
			if quarantined[occ] || !a.publishable() {
				suppressed = true
				continue
			}
			cells = append(cells, a.cell(occ, groupLabel(grp)))
		}
		sort.Slice(cells, func(i, j int) bool {
			if cells[i].Occupation != cells[j].Occupation {
				return cells[i].Occupation < cells[j].Occupation
			}
			return groupRank(dim, cells[i].Group) < groupRank(dim, cells[j].Group)
		})
		return DimensionReport{Dimension: dim, Suppressed: suppressed, Cells: cells}
	}

	gradDim := buildProxyDimension(DimensionGraduationYearBand, gradRaw, func(s string) string { return s })
	schoolDim := buildProxyDimension(DimensionSchoolTier, schoolRaw, func(s string) string { return s })

	occDim := DimensionReport{Dimension: DimensionOccupation, Cells: []GroupCell{}}
	for occ, a := range occRaw {
		if quarantined[occ] || !a.publishable() {
			occDim.Suppressed = true
			continue
		}
		occDim.Cells = append(occDim.Cells, a.cell(occ, occ))
	}
	sort.Slice(occDim.Cells, func(i, j int) bool { return occDim.Cells[i].Group < occDim.Cells[j].Group })

	dimensions := []DimensionReport{gradDim, schoolDim, occDim}

	gaps := computeGaps(dimensions)
	exposure := computeExposure(ds.ExposureCells)
	mitigations := computeMitigations(gaps, exposure)

	proxyPublished := len(gradDim.Cells) + len(schoolDim.Cells) + len(occDim.Cells)
	hasPeerGap := len(gaps) > 0
	exposurePublished := len(exposure.Cells) > 0
	status := StatusMeasured
	summary := ""
	if proxyPublished == 0 || !hasPeerGap || !exposurePublished {
		status = StatusInsufficientData
		reasons := make([]string, 0, 3)
		if proxyPublished == 0 {
			reasons = append(reasons, "no proxy-group cells meet the k>=5 suppression threshold")
		}
		if !hasPeerGap {
			reasons = append(reasons, "no comparable proxy groups meet the suppression threshold for a gap comparison")
		}
		if !exposurePublished {
			reasons = append(reasons, "no comparable listing exposure cells meet the suppression threshold")
		}
		summary = InsufficientSummaryText + ": " + strings.Join(reasons, "; ") + "."
	} else {
		summary = fmt.Sprintf("Measured aggregate fairness metrics from %d published group cells, %d gap comparisons and %d exposure cells; %d mitigation candidate(s) require human review and none were applied automatically.",
			proxyPublished, len(gaps), exposurePublishedCount(exposure), len(mitigations))
	}

	limitations := []string{
		"School tier is not stored in candidate_profiles or education_history and is never inferred from school names; profiles bucket as unknown, so no school-tier gap is measurable yet.",
		"Graduation year bands use only a four-digit completion year in structured education_history end_date; free-text education and present dates are ignored and missing values stay in the explicit unknown band.",
		"Match rate counts visible match rows at the shortlist floor on live listings and excludes seeker not_for_me votes; listings that expired after the observation window may be absent because liveness is evaluated when the report is generated.",
		"Verified interview headline uses ats_reported or corroborated fused evidence only; email-only evidence is reported separately and candidate_reported evidence is excluded.",
		"Suppression is k>=5 for seekers, applications and positive numerators, with complementary suppression for occupations; absent cells are either empty or unusable under the rule and no totals or suppressed counts are disclosed.",
		"Exposure cells summarise comparable listing shares without listing identities; they do not claim per-seeker impressions.",
		"Reference groups are descriptive comparators (largest publishable group), not causal baselines; mitigation candidates are review flags only and are never applied automatically.",
	}
	if status == StatusInsufficientData {
		limitations = append(limitations, summary)
	}

	methodology := defaultMethodology(opt.ShortlistFloor)
	return Report{
		GeneratedAt: opt.Now.UTC(),
		Status:      status,
		Summary:     summary,
		Methodology: methodology,
		Window: Window{
			Days:  days,
			Since: opt.Since.UTC(),
			Until: opt.Until.UTC(),
		},
		Coverage: []Coverage{
			coverageFor(DimensionGraduationYearBand, gradCoverage, "Derived from structured education_history completion years; unknown is an explicit bucket."),
			schoolCoverageEntry(schoolCoverage),
			coverageFor(DimensionOccupation, occCoverage, "Normalized from stored profile titles; (unknown) is an explicit bucket."),
		},
		Dimensions:  dimensions,
		Gaps:        gaps,
		Exposure:    exposure,
		Mitigations: mitigations,
		Limitations: limitations,
	}
}

func schoolCoverageEntry(buckets map[string]int) Coverage {
	total := 0
	for _, n := range buckets {
		total += n
	}
	note := "No school-tier field exists in stored profiles and no tier is inferred from institution names; every profile is in the unknown bucket (0% tier coverage)."
	if total == 0 || total < MinGroupSize || len(buckets) != 1 || buckets[SchoolTierUnknown] != total {
		return Coverage{Attribute: DimensionSchoolTier, Status: "withheld_small_groups", Note: note + " The cohort is smaller than the k>=5 threshold, so its count is withheld."}
	}
	return Coverage{
		Attribute: DimensionSchoolTier,
		Status:    "unknown_only",
		Note:      note,
		Buckets:   []CoverageBucket{{Value: SchoolTierUnknown, Seekers: total}},
	}
}

func splitCellKey(key string) string {
	occ, _ := splitCellPair(key)
	return occ
}

func splitCellPair(key string) (string, string) {
	i := strings.Index(key, "|")
	if i < 0 {
		return key, ""
	}
	return key[:i], key[i+1:]
}

func groupRank(dim, group string) string {
	if dim != DimensionGraduationYearBand {
		return group
	}
	order := GraduationBandOrder()
	for i, b := range order {
		if b == group {
			return fmt.Sprintf("%02d", i)
		}
	}
	return group
}

func sortedStringKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func computeGaps(dimensions []DimensionReport) []GapFinding {
	gaps := []GapFinding{}
	for _, dim := range dimensions {
		byScope := map[string][]GroupCell{}
		scopes := map[string]bool{}
		for _, cell := range dim.Cells {
			scope := cell.Occupation
			if dim.Dimension == DimensionOccupation {
				scope = ""
			}
			byScope[scope] = append(byScope[scope], cell)
			scopes[scope] = true
		}
		scopeList := sortedStrings(scopes)
		for _, scope := range scopeList {
			cells := append([]GroupCell(nil), byScope[scope]...)
			if len(cells) < 2 {
				continue
			}
			sort.Slice(cells, func(i, j int) bool {
				if cells[i].Seekers != cells[j].Seekers {
					return cells[i].Seekers > cells[j].Seekers
				}
				return cells[i].Group < cells[j].Group
			})
			ref := cells[0]
			for _, cell := range cells[1:] {
				addGap := func(metric string, cellRate, refRate RateValue) {
					if cellRate.Denominator == 0 || refRate.Denominator == 0 {
						return
					}
					cellRaw := float64(cellRate.Numerator) / float64(cellRate.Denominator)
					refRaw := float64(refRate.Numerator) / float64(refRate.Denominator)
					gap := round2((cellRaw - refRaw) * 100)
					occ := cell.Occupation
					if dim.Dimension == DimensionOccupation {
						occ = cell.Group
					}
					gaps = append(gaps, GapFinding{
						Dimension:      dim.Dimension,
						Metric:         metric,
						Occupation:     occ,
						Group:          cell.Group,
						ReferenceGroup: ref.Group,
						CellRate:       cellRate.Rate,
						ReferenceRate:  refRate.Rate,
						GapPP:          gap,
						ExceedsMinimum: math.Abs(gap) > GapThresholdPP,
					})
				}
				addGap(MetricMatchRate, cell.Match, ref.Match)
				addGap(MetricVerifiedInterviewRate, cell.VerifiedInterview, ref.VerifiedInterview)
			}
		}
	}
	sort.Slice(gaps, func(i, j int) bool {
		if gaps[i].Dimension != gaps[j].Dimension {
			return dimensionRank(gaps[i].Dimension) < dimensionRank(gaps[j].Dimension)
		}
		if gaps[i].Occupation != gaps[j].Occupation {
			return gaps[i].Occupation < gaps[j].Occupation
		}
		if gaps[i].Group != gaps[j].Group {
			return groupRank(gaps[i].Dimension, gaps[i].Group) < groupRank(gaps[j].Dimension, gaps[j].Group)
		}
		return metricRank(gaps[i].Metric) < metricRank(gaps[j].Metric)
	})
	return gaps
}

func dimensionRank(d string) int {
	switch d {
	case DimensionGraduationYearBand:
		return 0
	case DimensionSchoolTier:
		return 1
	case DimensionOccupation:
		return 2
	default:
		return 9
	}
}

func metricRank(m string) int {
	switch m {
	case MetricMatchRate:
		return 0
	case MetricVerifiedInterviewRate:
		return 1
	default:
		return 9
	}
}

func computeExposure(cells []ExposureCellInput) ExposureReport {
	out := ExposureReport{
		Definition: "Visible match exposures on live listings in the window grouped by normalized listing occupation, seniority and location (country or remote). No listing identity is published.",
		Cells:      []ExposureCell{},
	}
	for _, in := range cells {
		acc := map[string]int{}
		for _, l := range in.Listings {
			if l.Exposures <= 0 {
				continue
			}
			key := strings.TrimSpace(l.Key)
			if key == "" {
				key = fmt.Sprintf("undisclosed-%d", len(acc))
			}
			acc[key] += l.Exposures
		}
		if len(acc) < 2 {
			out.Suppressed = true
			continue
		}
		total := 0
		for _, n := range acc {
			total += n
		}
		seekers := map[string]struct{}{}
		for _, s := range in.Seekers {
			if strings.TrimSpace(s) != "" {
				seekers[strings.TrimSpace(s)] = struct{}{}
			}
		}
		if total < MinGroupSize || len(seekers) < MinGroupSize {
			out.Suppressed = true
			continue
		}
		maxShare, minShare := 0.0, 1.0
		for _, n := range acc {
			share := float64(n) / float64(total)
			if share > maxShare {
				maxShare = share
			}
			if share < minShare {
				minShare = share
			}
		}
		gap := round2((maxShare - minShare) * 100)
		out.Cells = append(out.Cells, ExposureCell{
			Occupation:       cleanText(in.Occupation, OccupationUnknown),
			Seniority:        cleanText(NormalizeSeniority(in.Seniority), "unknown"),
			Location:         NormalizeLocationCell(in.Location),
			Exposures:        total,
			DistinctSeekers:  len(seekers),
			Listings:         len(acc),
			MaxListingShare:  round4(maxShare),
			MinListingShare:  round4(minShare),
			ExposureGapPP:    gap,
			ExceedsThreshold: gap > GapThresholdPP,
		})
	}
	sort.Slice(out.Cells, func(i, j int) bool {
		a, b := out.Cells[i], out.Cells[j]
		if a.Occupation != b.Occupation {
			return a.Occupation < b.Occupation
		}
		if a.Seniority != b.Seniority {
			return a.Seniority < b.Seniority
		}
		return a.Location < b.Location
	})
	return out
}

func computeMitigations(gaps []GapFinding, exposure ExposureReport) []Mitigation {
	out := []Mitigation{}
	for _, g := range gaps {
		if !g.ExceedsMinimum {
			continue
		}
		var kind, action string
		switch g.Metric {
		case MetricMatchRate:
			kind = "match_rate_gap_review"
			action = fmt.Sprintf("Review matching/ranking features and listing supply for occupation %q and group %q (%s: %.2f pp vs reference %q, threshold %.1f pp). Candidate review only; no ranking, matching or outcome was changed automatically.", g.Occupation, g.Group, g.Metric, g.GapPP, g.ReferenceGroup, GapThresholdPP)
		case MetricVerifiedInterviewRate:
			kind = "verified_interview_gap_review"
			action = fmt.Sprintf("Review application funnel, ATS evidence coverage and interview progression for occupation %q and group %q (%s: %.2f pp vs reference %q, threshold %.1f pp). Candidate review only; no outcome or evidence was changed automatically.", g.Occupation, g.Group, g.Metric, g.GapPP, g.ReferenceGroup, GapThresholdPP)
		default:
			continue
		}
		idParts := []string{kind, g.Dimension}
		if g.Occupation != "" {
			idParts = append(idParts, g.Occupation)
		}
		idParts = append(idParts, g.Group, g.Metric)
		out = append(out, Mitigation{
			ID:                  strings.Join(idParts, "|"),
			Kind:                kind,
			Status:              "candidate_review",
			Metric:              g.Metric,
			Dimension:           g.Dimension,
			Group:               g.Group,
			Occupation:          g.Occupation,
			ReferenceGroup:      g.ReferenceGroup,
			GapPP:               g.GapPP,
			ThresholdPP:         GapThresholdPP,
			Applied:             false,
			RequiresHumanReview: true,
			Action:              action,
		})
	}
	for _, cell := range exposure.Cells {
		if !cell.ExceedsThreshold {
			continue
		}
		kind := "exposure_gap_review"
		idParts := []string{kind, cell.Occupation, cell.Seniority, cell.Location}
		out = append(out, Mitigation{
			ID:                  strings.Join(idParts, "|"),
			Kind:                kind,
			Status:              "candidate_review",
			Metric:              MetricExposureGap,
			Dimension:           "exposure_cell",
			Group:               cell.Location,
			Occupation:          cell.Occupation,
			Seniority:           cell.Seniority,
			Location:            cell.Location,
			GapPP:               cell.ExposureGapPP,
			ThresholdPP:         GapThresholdPP,
			Applied:             false,
			RequiresHumanReview: true,
			Action:              fmt.Sprintf("Review ranking/ordering and freshness across comparable listings in occupation %q, seniority %q, location %q (exposure gap %.2f pp across %d listings, threshold %.1f pp). Candidate review only; no listing exposure was changed automatically.", cell.Occupation, cell.Seniority, cell.Location, cell.ExposureGapPP, cell.Listings, GapThresholdPP),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func exposurePublishedCount(e ExposureReport) int { return len(e.Cells) }

func rate4(n, d int) float64 {
	if d <= 0 {
		return 0
	}
	return round4(float64(n) / float64(d))
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
