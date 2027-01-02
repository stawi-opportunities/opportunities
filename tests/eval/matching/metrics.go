//go:build eval

package matchingeval

import (
	"fmt"
	"sort"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// Shown is one listing the candidate sees, in rank order.
type Shown struct {
	Rank  int
	Job   Job
	Score float64
	Fit   map[string]any
}

// Graded is a shown listing with every check applied.
type Graded struct {
	Shown
	Verdict      Verdict
	Loc          string // rule: ok | incompatible | unknown
	SeniorityGap int    // rule: bands from the nearest acceptable band
	LanguageOK   bool
	WrongRole    string
	Relevant     bool // judge relevant and no hard-rule failure
	Glaring      bool
	Why          []string
}

// Grade applies the hard rules and the judge's verdict.
func Grade(c Case, s Shown, v Verdict) Graded {
	g := Graded{Shown: s, Verdict: v,
		Loc: LocationCompat(c, s.Job), SeniorityGap: SeniorityGap(c, s.Job),
		LanguageOK: LanguageOK(c, s.Job), WrongRole: WrongRoleHit(c, s.Job)}
	if g.Loc == LocIncompatible {
		g.Why = append(g.Why, "location")
	}
	if abs(g.SeniorityGap) >= 2 {
		g.Why = append(g.Why, fmt.Sprintf("seniority%+d", g.SeniorityGap))
	}
	if !g.LanguageOK {
		g.Why = append(g.Why, "language:"+s.Job.Attr("language"))
	}
	if g.WrongRole != "" {
		g.Why = append(g.Why, "wrong-role:"+g.WrongRole)
	}
	if v.Field == "wrong" {
		g.Why = append(g.Why, "judge-field-wrong")
	}
	g.Glaring = len(g.Why) > 0
	g.Relevant = v.Relevant && !g.Glaring && g.SeniorityGap == 0
	return g
}

// CaseResult is the graded list one CV produced.
type CaseResult struct {
	Case   Case
	Graded []Graded
	// Note describes how the system read the CV (for the review).
	Note string
	// Widened are the widenings coverage recovery applied to the empty or
	// thin shortlist before writing matches.
	Widened []matching.Widening
	// WidenedMatches is how many additional matches the widenings added.
	WidenedMatches int
}

// Metrics are the eval's headline numbers. Precision is over what is shown
// (an honest empty list is not a wrong match); coverage says how often there
// is anything to show.
type Metrics struct {
	Cases            int     `json:"cases"`
	PrecisionAt3     float64 `json:"precision_at_3"`
	PrecisionAt10    float64 `json:"precision_at_10"`
	StrictAt3        float64 `json:"strict_precision_at_3"` // relevant in top 3 / (3 × cases)
	GlaringAt10      float64 `json:"glaring_at_10"`
	GlaringAt3       float64 `json:"glaring_at_3"`
	LocationOKAt10   float64 `json:"location_ok_at_10"`
	SeniorityFitAt10 float64 `json:"seniority_fit_at_10"`
	CoverageAt3      float64 `json:"coverage_at_3"` // mean min(shown,3)/3
	EmptyCases       int     `json:"empty_cases"`
	EmptyRate        float64 `json:"empty_rate"`         // EmptyCases / Cases
	CasesPerfectAt3  int     `json:"cases_perfect_at_3"` // ≥1 shown and every shown top-3 relevant
	// WidenCases are cases where automatic coverage recovery applied at
	// least one widening; WidenMatches is the additional matches it added.
	WidenCases   int `json:"widen_cases"`
	WidenMatches int `json:"widen_matches"`
}

// Compute aggregates per-case results.
func Compute(results []CaseResult) Metrics {
	var m Metrics
	var rel3, n3, rel10, n10, gl10, gl3, loc10, sen10 float64
	var cov float64
	for _, r := range results {
		m.Cases++
		if len(r.Graded) == 0 {
			m.EmptyCases++
		}
		if len(r.Widened) > 0 {
			m.WidenCases++
		}
		m.WidenMatches += r.WidenedMatches
		perfect := len(r.Graded) > 0
		for i, g := range r.Graded {
			if i >= 10 {
				break
			}
			n10++
			if g.Relevant {
				rel10++
			}
			if g.Glaring {
				gl10++
			}
			if g.Loc != LocIncompatible && g.Verdict.Location != "incompatible" {
				loc10++
			}
			if g.SeniorityGap == 0 && g.Verdict.Seniority != "too_junior" && g.Verdict.Seniority != "too_senior" {
				sen10++
			}
			if i < 3 {
				n3++
				if g.Relevant {
					rel3++
				} else {
					perfect = false
				}
				if g.Glaring {
					gl3++
				}
			}
		}
		if perfect {
			m.CasesPerfectAt3++
		}
		cov += float64(min(len(r.Graded), 3)) / 3
	}
	div := func(a, b float64) float64 {
		if b == 0 {
			return 0
		}
		return round3(a / b)
	}
	m.PrecisionAt3 = div(rel3, n3)
	m.PrecisionAt10 = div(rel10, n10)
	m.StrictAt3 = div(rel3, 3*float64(m.Cases))
	m.GlaringAt10 = div(gl10, n10)
	m.GlaringAt3 = div(gl3, n3)
	m.LocationOKAt10 = div(loc10, n10)
	m.SeniorityFitAt10 = div(sen10, n10)
	m.CoverageAt3 = div(cov, float64(m.Cases))
	m.EmptyRate = div(float64(m.EmptyCases), float64(m.Cases))
	return m
}

// Thresholds fail the eval on regression.
type Thresholds struct {
	MinPrecisionAt3  float64 `json:"min_precision_at_3"`
	MinPrecisionAt10 float64 `json:"min_precision_at_10"`
	MaxGlaringAt10   float64 `json:"max_glaring_at_10"`
	MaxGlaringAt3    float64 `json:"max_glaring_at_3"`
	MinCoverageAt3   float64 `json:"min_coverage_at_3"`
	// MaxEmptyRate gates the empty-shortlist target; 0 leaves it unset for
	// older threshold files.
	MaxEmptyRate float64 `json:"max_empty_rate,omitempty"`
}

// Check lists every threshold the metrics break.
func (t Thresholds) Check(m Metrics) []string {
	var out []string
	if m.PrecisionAt3 < t.MinPrecisionAt3 {
		out = append(out, fmt.Sprintf("precision@3 %.3f < %.3f", m.PrecisionAt3, t.MinPrecisionAt3))
	}
	if m.PrecisionAt10 < t.MinPrecisionAt10 {
		out = append(out, fmt.Sprintf("precision@10 %.3f < %.3f", m.PrecisionAt10, t.MinPrecisionAt10))
	}
	if m.GlaringAt10 > t.MaxGlaringAt10 {
		out = append(out, fmt.Sprintf("glaring@10 %.3f > %.3f", m.GlaringAt10, t.MaxGlaringAt10))
	}
	if m.GlaringAt3 > t.MaxGlaringAt3 {
		out = append(out, fmt.Sprintf("glaring@3 %.3f > %.3f", m.GlaringAt3, t.MaxGlaringAt3))
	}
	if m.CoverageAt3 < t.MinCoverageAt3 {
		out = append(out, fmt.Sprintf("coverage@3 %.3f < %.3f", m.CoverageAt3, t.MinCoverageAt3))
	}
	if t.MaxEmptyRate > 0 && m.EmptyRate > t.MaxEmptyRate {
		out = append(out, fmt.Sprintf("empty rate %.3f > %.3f", m.EmptyRate, t.MaxEmptyRate))
	}
	return out
}

// Report renders a human-readable review of every case's top 10.
func Report(m Metrics, results []CaseResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Matching eval\n\n")
	fmt.Fprintf(&b, "| metric | value |\n|---|---|\n")
	for _, kv := range [][2]string{
		{"cases", fmt.Sprint(m.Cases)}, {"precision@3 (shown)", fmt.Sprint(m.PrecisionAt3)},
		{"precision@10 (shown)", fmt.Sprint(m.PrecisionAt10)}, {"strict precision@3", fmt.Sprint(m.StrictAt3)},
		{"glaring@3", fmt.Sprint(m.GlaringAt3)}, {"glaring@10", fmt.Sprint(m.GlaringAt10)},
		{"location ok@10", fmt.Sprint(m.LocationOKAt10)}, {"seniority fit@10", fmt.Sprint(m.SeniorityFitAt10)},
		{"coverage@3", fmt.Sprint(m.CoverageAt3)}, {"empty cases", fmt.Sprint(m.EmptyCases)},
		{"empty rate", fmt.Sprint(m.EmptyRate)}, {"widen cases", fmt.Sprint(m.WidenCases)},
		{"widen matches", fmt.Sprint(m.WidenMatches)},
		{"cases perfect@3", fmt.Sprint(m.CasesPerfectAt3)},
	} {
		fmt.Fprintf(&b, "| %s | %s |\n", kv[0], kv[1])
	}
	sorted := append([]CaseResult(nil), results...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Case.ID < sorted[j].Case.ID })
	for _, r := range sorted {
		fmt.Fprintf(&b, "\n## %s\n%s\n\n", r.Case.ID, r.Case.Summary)
		if r.Note != "" {
			fmt.Fprintf(&b, "system read: %s\n\n", r.Note)
		}
		if len(r.Graded) == 0 {
			b.WriteString("(no matches shown)\n")
		}
		for _, g := range r.Graded {
			mark := "OK "
			if !g.Relevant {
				mark = "-- "
			}
			if g.Glaring {
				mark = "XX "
			}
			remote := ""
			if jobIsRemote(g.Job) {
				remote = " (remote)"
			}
			fmt.Fprintf(&b, "%d. %s%.2f **%s** — %s — %s%s [%s] judge=%s/%s/%s %s %s\n", g.Rank, mark, g.Score,
				g.Job.Title, g.Job.IssuingEntity, firstNonEmpty(g.Job.Attr("location_text"), g.Job.Country, "?"), remote,
				g.Job.Attr("language"), g.Verdict.Field, g.Verdict.Seniority, g.Verdict.Location,
				strings.Join(g.Why, ","), g.Verdict.Reason)
		}
	}
	return b.String()
}
