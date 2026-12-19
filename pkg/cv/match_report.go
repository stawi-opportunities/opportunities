package cv

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// MatchedJob is a compact job card used when scoring a CV against
// preference-matched opportunities.
type MatchedJob struct {
	OpportunityID string
	Title         string
	Company       string
	Score         float64 // match engine score 0–1
	ApplyURL      string
	// Snippet is title + description excerpt used for keyword/role-fit.
	Snippet string
}

// MatchAwareReport is the comprehensive paid ATS report: overall CV
// strength plus fit vs each matched preference job.
type MatchAwareReport struct {
	Overall       *CVStrengthReport `json:"overall"`
	MatchedJobs   []JobFitLine      `json:"matched_jobs"`
	AvgMatchFit   int               `json:"avg_match_fit"`
	JobsScored    int               `json:"jobs_scored"`
	GeneratedAt   time.Time         `json:"generated_at"`
	CandidateHint string            `json:"candidate_hint,omitempty"`
	// Limited marks a free-tier report: the shortlist only, without match
	// score, CV fit or apply link; LockedCount more matches are locked.
	Limited     bool `json:"limited,omitempty"`
	LockedCount int  `json:"locked_count,omitempty"`
}

// LimitToFreeTier strips every per-job score and apply link and records how
// many further matches are locked.
func (r *MatchAwareReport) LimitToFreeTier(locked int) {
	r.Limited, r.LockedCount, r.AvgMatchFit = true, locked, 0
	for i := range r.MatchedJobs {
		r.MatchedJobs[i].MatchScore, r.MatchedJobs[i].FitScore = 0, 0
		r.MatchedJobs[i].Signals, r.MatchedJobs[i].ApplyURL = nil, ""
	}
}

// noMatchedJobs replaces the job list when there is nothing to compare with.
const noMatchedJobs = "No matched jobs yet, so this report scores your CV on its own. Add the work you want and where under your preferences, and we keep checking new jobs for you."

// nothingToChange replaces the advice when there is none.
const nothingToChange = "We checked your CV and found nothing you need to change."

// JobFitLine is one row in the match-aware report.
type JobFitLine struct {
	Title      string   `json:"title"`
	Company    string   `json:"company"`
	MatchScore float64  `json:"match_score"` // engine score
	FitScore   int      `json:"fit_score"`   // 0–100 CV vs job text
	Signals    []string `json:"signals,omitempty"`
	ApplyURL   string   `json:"apply_url,omitempty"`
}

// BuildMatchAwareReport combines a CVStrengthReport with per-job keyword
// fitness against the candidate's delivered matches.
func BuildMatchAwareReport(
	overall *CVStrengthReport,
	cvText string,
	jobs []MatchedJob,
) *MatchAwareReport {
	out := &MatchAwareReport{
		Overall:     overall,
		GeneratedAt: time.Now().UTC(),
		MatchedJobs: make([]JobFitLine, 0, len(jobs)),
	}
	if overall == nil {
		overall = &CVStrengthReport{}
		out.Overall = overall
	}

	sumFit := 0
	for _, j := range jobs {
		snippet := strings.TrimSpace(j.Snippet)
		if snippet == "" {
			snippet = strings.TrimSpace(j.Title + " " + j.Company)
		}
		fit, signals := keywordJobFit(cvText, snippet, j.Title)
		out.MatchedJobs = append(out.MatchedJobs, JobFitLine{
			Title:      j.Title,
			Company:    j.Company,
			MatchScore: j.Score,
			FitScore:   fit,
			Signals:    signals,
			ApplyURL:   j.ApplyURL,
		})
		sumFit += fit
		out.JobsScored++
	}
	if out.JobsScored > 0 {
		out.AvgMatchFit = sumFit / out.JobsScored
	}
	return out
}

// partLabels name the components in plain words.
var partLabels = map[string]string{
	partATS:      "Layout",
	partKeywords: "Skills for the job",
	partImpact:   "Results",
	partRoleFit:  "Fit for the job",
	partClarity:  "Clear writing",
}

type partRow struct{ label, score string }

// partRows are the component scores as the report shows them, a dash for
// the ones left out.
func partRows(r *CVStrengthReport) []partRow {
	c := r.Components
	var out []partRow
	for _, p := range []struct {
		name  string
		score int
	}{
		{partATS, c.ATS}, {partKeywords, c.Keywords}, {partImpact, c.Impact}, {partRoleFit, c.RoleFit}, {partClarity, c.Clarity},
	} {
		row := partRow{label: partLabels[p.name], score: strconv.Itoa(p.score)}
		if isLeftOut(r.NotScored, p.name) {
			row.score = "–"
		}
		out = append(out, row)
	}
	return out
}

// impactLabel says how much a change matters, in the words the site uses
// (CVFixesPanel.tsx).
func impactLabel(impact string) string {
	switch impactRank(impact) {
	case 0:
		return "Do this first"
	case 1:
		return "Worth doing"
	default:
		return "Small touch"
	}
}

// advertFiller are words every advert has: sharing them says nothing about
// the job.
var advertFiller = wordSet("able about above across also been being both could does each from have having here into just like " +
	"make many more most must need needs only other others over same should some such than that their them then there these they " +
	"this those through under very want well were what when where which while will with within without would your " +
	"apply applicant applicants application candidate candidates company experience including join looking opportunity " +
	"position preferred required requirements responsibilities role salary skills team work working year years")

func wordSet(list string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(list) {
		out[w] = true
	}
	return out
}

func keywordJobFit(cvText, jobText, title string) (int, []string) {
	cv := strings.ToLower(cvText)
	job := strings.ToLower(jobText)
	if len(cv) < 20 || len(job) < 10 {
		return 0, nil
	}
	// The share of the advert's own words that the CV has too, each once.
	words := normaliseWords(cv)
	seen := map[string]bool{}
	hits, total := 0, 0
	var signals []string
	for _, t := range tokenizeWords(job) {
		if len([]rune(t)) < 4 || advertFiller[t] || seen[t] {
			continue
		}
		seen[t] = true
		total++
		if strings.Contains(words, " "+t) {
			hits++
			if len(signals) < 8 {
				signals = append(signals, t)
			}
		}
	}
	if total == 0 {
		return 0, nil
	}
	score := hits * 100 / total
	// Slight boost when title words appear in CV.
	for _, tw := range tokenizeWords(strings.ToLower(title)) {
		if len(tw) >= 4 && strings.Contains(cv, tw) {
			score += 5
			break
		}
	}
	if score > 100 {
		score = 100
	}
	return score, signals
}

func tokenizeWords(s string) []string { return strings.Fields(normaliseWords(s)) }

// RenderMatchAwareHTML builds a standalone HTML document suitable for
// email body and as a downloadable attachment.
func RenderMatchAwareHTML(r *MatchAwareReport) string {
	if r == nil {
		return "<html><body><p>No report.</p></body></html>"
	}
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"/>
<title>Stawi CV ATS Report</title>
<style>
body{font-family:system-ui,sans-serif;max-width:720px;margin:0 auto;padding:1.5rem;color:#0f172a;line-height:1.45}
h1{font-size:1.5rem;margin:0 0 .25rem}
h2{font-size:1.1rem;margin:1.5rem 0 .5rem;border-bottom:1px solid #e2e8f0;padding-bottom:.25rem}
.meta{color:#64748b;font-size:.85rem;margin-bottom:1rem}
.score{font-size:2.5rem;font-weight:700}
.grid{display:grid;grid-template-columns:repeat(5,1fr);gap:.5rem;margin:1rem 0}
.card{border:1px solid #e2e8f0;border-radius:8px;padding:.75rem;text-align:center}
.card span{display:block;font-size:.7rem;text-transform:uppercase;color:#64748b}
.job{border:1px solid #e2e8f0;border-radius:8px;padding:.75rem;margin:.5rem 0}
.job h3{margin:0 0 .25rem;font-size:1rem}
.fix{margin:.5rem 0;padding:.75rem;background:#f8fafc;border-radius:8px}
</style></head><body>`)
	b.WriteString("<h1>CV ATS Report</h1>")
	fmt.Fprintf(&b, `<p class="meta">Generated %s · %s</p>`,
		html.EscapeString(r.GeneratedAt.Format(time.RFC1123)), html.EscapeString(brand.Name))

	if r.Overall != nil {
		fmt.Fprintf(&b, `<p class="score">%d<span style="font-size:1rem;font-weight:500"> / 100 overall</span></p>`, r.Overall.OverallScore)
		if r.Overall.TargetRole != "" {
			fmt.Fprintf(&b, `<p class="meta">Target role: %s</p>`, html.EscapeString(r.Overall.TargetRole))
		}
		b.WriteString(`<div class="grid">`)
		for _, row := range partRows(r.Overall) {
			fmt.Fprintf(&b, `<div class="card"><span>%s</span><strong>%s</strong></div>`, html.EscapeString(row.label), html.EscapeString(row.score))
		}
		b.WriteString(`</div>`)
		for _, n := range r.Overall.NotScored {
			fmt.Fprintf(&b, `<p class="meta"><strong>%s: not scored.</strong> %s</p>`, html.EscapeString(partLabels[n.Component]), html.EscapeString(n.Why))
		}

		b.WriteString("<h2>What to change</h2>")
		if len(r.Overall.PriorityFixes) == 0 {
			b.WriteString(`<p>` + nothingToChange + `</p>`)
		} else {
			for _, f := range r.Overall.PriorityFixes {
				b.WriteString(`<div class="fix">`)
				fmt.Fprintf(&b, `<strong>%s</strong> <span class="meta">(%s)</span>`,
					html.EscapeString(f.Title), html.EscapeString(impactLabel(f.Impact)))
				fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(f.Why))
				b.WriteString(`</div>`)
			}
		}
		if len(r.Overall.Rewrites) > 0 {
			b.WriteString("<h2>Suggested rewrites</h2>")
			for _, rw := range r.Overall.Rewrites {
				b.WriteString(`<div class="fix">`)
				fmt.Fprintf(&b, `<p><strong>Before:</strong> %s</p>`, html.EscapeString(rw.Before))
				fmt.Fprintf(&b, `<p><strong>After:</strong> %s</p>`, html.EscapeString(rw.After))
				if rw.Reason != "" {
					fmt.Fprintf(&b, `<p class="meta">%s</p>`, html.EscapeString(rw.Reason))
				}
				b.WriteString(`</div>`)
			}
		}
	}

	b.WriteString("<h2>How your CV suits the jobs we matched to you</h2>")
	if len(r.MatchedJobs) == 0 && r.LockedCount == 0 {
		b.WriteString(`<p class="meta">` + noMatchedJobs + `</p>`)
	} else if r.Limited {
		for _, j := range r.MatchedJobs {
			title := j.Title
			if title == "" {
				title = "Matched opportunity"
			}
			fmt.Fprintf(&b, `<div class="job"><h3>%s</h3>`, html.EscapeString(title))
			if j.Company != "" {
				fmt.Fprintf(&b, `<p class="meta">%s</p>`, html.EscapeString(j.Company))
			}
			b.WriteString(`</div>`)
		}
		if r.LockedCount > 0 {
			fmt.Fprintf(&b, `<p><strong>%d more matches are locked on the free plan.</strong> Upgrade to see them and how well each suits your CV.</p>`, r.LockedCount)
		}
	} else {
		fmt.Fprintf(&b, `<p class="meta">On average, your CV comes <strong>%d</strong>/100 close to these %d job adverts.</p>`, r.AvgMatchFit, r.JobsScored)
		for _, j := range r.MatchedJobs {
			b.WriteString(`<div class="job">`)
			title := j.Title
			if title == "" {
				title = "Matched opportunity"
			}
			fmt.Fprintf(&b, `<h3>%s</h3>`, html.EscapeString(title))
			if j.Company != "" {
				fmt.Fprintf(&b, `<p class="meta">%s</p>`, html.EscapeString(j.Company))
			}
			fmt.Fprintf(&b, `<p>Match for you: %.0f%% · How close your CV is to the advert: <strong>%d</strong>/100</p>`, j.MatchScore*100, j.FitScore)
			if len(j.Signals) > 0 {
				fmt.Fprintf(&b, `<p class="meta">In both: %s</p>`, html.EscapeString(strings.Join(j.Signals, ", ")))
			}
			b.WriteString(`</div>`)
		}
	}

	b.WriteString(`<p class="meta" style="margin-top:2rem">This report was generated after your CV ATS report purchase. Re-run anytime after updating your CV or preferences.</p>`)
	b.WriteString(`</body></html>`)
	return b.String()
}
