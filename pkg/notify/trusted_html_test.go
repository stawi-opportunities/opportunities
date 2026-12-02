package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/cv"
)

// Safe inline styles survive the sanitiser; anything else is dropped.
func TestSanitizeHTML_Styles(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`<p style="color:#0f172a;font-size:13px;margin:0 0 12px 0">a</p>`, `<p style="color: #0f172a; font-size: 13px; margin: 0 0 12px 0">a</p>`},
		{`<td style="border:1px solid #e2e8f0;padding:10px;text-align:center;width:20%">a</td>`, `border: 1px solid #e2e8f0; padding: 10px; text-align: center; width: 20%`},
		{`<div style="background-color:rgb(248,250,252);font-weight:700;line-height:1.45">a</div>`, `background-color: rgb(248,250,252); font-weight: 700; line-height: 1.45`},
	} {
		require.Contains(t, SanitizeHTML(tc.in), tc.want, tc.in)
	}
	for _, bad := range []string{
		`<p style="background-color:url(https://evil.example/x.png)">a</p>`,
		`<p style="width:expression(alert(1))">a</p>`,
		`<p style="position:fixed;top:0">a</p>`,
		`<p style="color:red">a</p>`,
		`<p style="border:1px dashed #000">a</p>`,
		`<p style="background-image:url(x)">a</p>`,
		`<p style="font-size:9999px">a</p>`,
	} {
		require.NotContains(t, SanitizeHTML(bad), "style=", bad)
	}
}

// The real paid ATS report, through the email sanitiser: its look (inline
// styles in tables) survives; anything a CV or the AI could inject that is
// not on the allowlist does not.
func TestSanitizeHTML_ATSReportKeepsItsStyles(t *testing.T) {
	overall := &cv.CVStrengthReport{
		OverallScore: 72,
		Components:   cv.ScoreComponents{ATS: 70, Keywords: 65, Impact: 80, RoleFit: 75, Clarity: 70},
		TargetRole:   `Backend <script>alert(1)</script> Engineer`,
		PriorityFixes: []cv.PriorityFix{{Title: "Quantify impact", Impact: "high", Category: "impact",
			Why: `Numbers help <img src=x onerror=alert(1)>`}},
		Rewrites:    []cv.BulletRewrite{{Before: "Did stuff", After: "Cut latency 40%", Reason: "Specific"}},
		GeneratedAt: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC),
	}
	report := cv.BuildMatchAwareReport(overall, "Go PostgreSQL Kubernetes", []cv.MatchedJob{
		{Title: "Go Backend Engineer", Company: "Acme", Score: 0.82, Snippet: "Go PostgreSQL Kubernetes"},
	})
	// Plus markup that only a broken renderer or injected HTML would carry.
	raw := cv.RenderMatchAwareEmailHTML(report) +
		`<p style="background-image:url(https://evil.example/t.png);position:fixed">x</p>` +
		`<div class="hero" style="width:expression(alert(1))">y</div><script>alert(2)</script><style>p{color:red}</style>`
	out := SanitizeHTML(raw)

	for _, keep := range []string{
		"CV ATS Report", "Go Backend Engineer", "Quantify impact", "Cut latency 40%",
		"font-size: 36px", "font-weight: 700", // the score
		"border: 1px solid #e2e8f0", "width: 20%", "text-align: center", // the score grid
		"background-color: #f8fafc", "padding: 12px", // the fixes
		"color: #64748b", "margin: 0 0 12px 0", // meta lines
		"<table", "<td",
	} {
		require.Contains(t, out, keep)
	}
	for _, drop := range []string{"<script", "url(", "expression", "position", "class=", "<style", "<img", "color: red"} {
		require.NotContains(t, out, drop)
	}
	require.Contains(t, out, "Backend &lt;script&gt;alert(1)&lt;/script&gt; Engineer", "CV text stays text")
}

// Links and dropped content match service-notification's policy.
func TestSanitizeHTML_LinksAndDroppedContent(t *testing.T) {
	out := SanitizeHTML(`<head><title>Secret title</title></head><p><a href="https://stawicv.com/x">ok</a> <a href="/rel">rel</a></p><noscript>ns</noscript><svg><text>s</text></svg>`)
	require.Contains(t, out, `href="https://stawicv.com/x"`)
	require.Contains(t, out, "noreferrer")
	require.Contains(t, out, "noopener")
	require.NotContains(t, out, "nofollow")
	require.NotContains(t, out, `href="/rel"`, "relative links are dropped")
	for _, gone := range []string{"Secret title", ">ns<", ">s<"} {
		require.NotContains(t, out, gone)
	}
}
