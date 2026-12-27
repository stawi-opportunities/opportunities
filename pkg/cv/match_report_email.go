package cv

import (
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// Inline styles of the email report: email clients drop <style> blocks
// and classes, so every element carries its own style, from the small set
// the email sanitiser keeps (pkg/notify.SanitizeHTML): hex colours, px
// sizes, margin, padding, simple solid borders, widths, text-align,
// font-weight and line-height. Layout uses tables.
const (
	emStyleWrap  = "width:100%;color:#0f172a;line-height:1.45"
	emStyleH1    = "font-size:22px;margin:0 0 4px 0;color:#0f172a"
	emStyleH2    = "font-size:17px;margin:24px 0 8px 0;color:#0f172a"
	emStyleH3    = "font-size:15px;margin:0 0 4px 0;color:#0f172a"
	emStyleMeta  = "color:#64748b;font-size:13px;margin:0 0 12px 0"
	emStyleScore = "font-size:36px;font-weight:700;margin:8px 0 4px 0;color:#0f172a"
	emStyleOutOf = "font-size:15px;font-weight:500;color:#64748b"
	emStyleGrid  = "width:100%;margin:12px 0 12px 0"
	emStyleCell  = "border:1px solid #e2e8f0;padding:10px;text-align:center;width:20%"
	emStyleLabel = "font-size:11px;color:#64748b"
	emStyleNum   = "font-size:18px;font-weight:700;color:#0f172a"
	emStyleBox   = "border:1px solid #e2e8f0;padding:12px;margin:8px 0 8px 0"
	emStyleFix   = "background-color:#f8fafc;padding:12px;margin:8px 0 8px 0"
	emStyleP     = "margin:4px 0 4px 0"
)

// RenderMatchAwareEmailHTML is the report as an email body fragment: the
// same content as RenderMatchAwareHTML with inline styles and table layout
// instead of a style block and classes, so it keeps its look in email
// clients and through the email sanitiser.
func RenderMatchAwareEmailHTML(r *MatchAwareReport) string {
	if r == nil {
		return `<p style="` + emStyleP + `">No report.</p>`
	}
	var b strings.Builder
	p := func(style, format string, args ...any) {
		fmt.Fprintf(&b, `<p style="%s">`+format+`</p>`, append([]any{style}, args...)...)
	}
	fmt.Fprintf(&b, `<div style="%s">`, emStyleWrap)
	fmt.Fprintf(&b, `<h1 style="%s">CV ATS Report</h1>`, emStyleH1)
	p(emStyleMeta, "Generated %s · %s", html.EscapeString(r.GeneratedAt.Format(time.RFC1123)), html.EscapeString(brand.Name))

	if r.Overall != nil {
		p(emStyleScore, `%d<span style="%s"> / 100 overall</span>`, r.Overall.OverallScore, emStyleOutOf)
		if r.Overall.TargetRole != "" {
			p(emStyleMeta, "Target role: %s", html.EscapeString(r.Overall.TargetRole))
		}
		fmt.Fprintf(&b, `<table style="%s"><tr>`, emStyleGrid)
		for _, row := range partRows(r.Overall) {
			fmt.Fprintf(&b, `<td style="%s"><div style="%s">%s</div><div style="%s">%s</div></td>`,
				emStyleCell, emStyleLabel, html.EscapeString(row.label), emStyleNum, html.EscapeString(row.score))
		}
		b.WriteString(`</tr></table>`)
		for _, n := range r.Overall.NotScored {
			p(emStyleMeta, "<strong>%s: not scored.</strong> %s", html.EscapeString(partLabels[n.Component]), html.EscapeString(n.Why))
		}

		fmt.Fprintf(&b, `<h2 style="%s">What to change</h2>`, emStyleH2)
		if len(r.Overall.PriorityFixes) == 0 {
			p(emStyleP, "%s", nothingToChange)
		} else {
			for _, f := range r.Overall.PriorityFixes {
				fmt.Fprintf(&b, `<div style="%s">`, emStyleFix)
				fmt.Fprintf(&b, `<strong>%s</strong> <span style="%s">(%s)</span>`,
					html.EscapeString(f.Title), emStyleLabel, html.EscapeString(impactLabel(f.Impact)))
				p(emStyleP, "%s", html.EscapeString(f.Why))
				b.WriteString(`</div>`)
			}
		}
		if len(r.Overall.Rewrites) > 0 {
			fmt.Fprintf(&b, `<h2 style="%s">Suggested rewrites</h2>`, emStyleH2)
			for _, rw := range r.Overall.Rewrites {
				fmt.Fprintf(&b, `<div style="%s">`, emStyleFix)
				p(emStyleP, "<strong>Before:</strong> %s", html.EscapeString(rw.Before))
				p(emStyleP, "<strong>After:</strong> %s", html.EscapeString(rw.After))
				if rw.Reason != "" {
					p(emStyleMeta, "%s", html.EscapeString(rw.Reason))
				}
				b.WriteString(`</div>`)
			}
		}
	}

	fmt.Fprintf(&b, `<h2 style="%s">How your CV suits the jobs we matched to you</h2>`, emStyleH2)
	job := func(title, company string, extra func()) {
		if title == "" {
			title = "Matched opportunity"
		}
		fmt.Fprintf(&b, `<div style="%s"><h3 style="%s">%s</h3>`, emStyleBox, emStyleH3, html.EscapeString(title))
		if company != "" {
			p(emStyleMeta, "%s", html.EscapeString(company))
		}
		if extra != nil {
			extra()
		}
		b.WriteString(`</div>`)
	}
	switch {
	case len(r.MatchedJobs) == 0 && r.LockedCount == 0:
		p(emStyleMeta, "%s", noMatchedJobs)
	case r.Limited:
		for _, j := range r.MatchedJobs {
			job(j.Title, j.Company, nil)
		}
		if r.LockedCount > 0 {
			p(emStyleP, "<strong>%d more matches are locked on the free plan.</strong> Upgrade to see them and how well each suits your CV.", r.LockedCount)
		}
	default:
		p(emStyleMeta, "On average, your CV comes <strong>%d</strong>/100 close to these %d job adverts.", r.AvgMatchFit, r.JobsScored)
		for _, j := range r.MatchedJobs {
			job(j.Title, j.Company, func() {
				p(emStyleP, "Match for you: %.0f%% · How close your CV is to the advert: <strong>%d</strong>/100", j.MatchScore*100, j.FitScore)
				if len(j.Signals) > 0 {
					p(emStyleMeta, "In both: %s", html.EscapeString(strings.Join(j.Signals, ", ")))
				}
			})
		}
	}
	p(emStyleMeta, "This report was generated after your CV ATS report purchase. Re-run anytime after updating your CV or preferences.")
	b.WriteString(`</div>`)
	return b.String()
}
