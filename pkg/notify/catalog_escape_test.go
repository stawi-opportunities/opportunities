package notify

import (
	htmltemplate "html/template"
	"regexp"
	"strings"
	"testing"
	texttemplate "text/template"

	"github.com/stretchr/testify/require"
)

// Every html body escapes what it outputs: a payload value is text, under
// text/template (what service-notification runs) and html/template alike.
func TestCatalog_HTMLEscapesEveryVariable(t *testing.T) {
	evil := `<a href="https://evil.example">x</a>&"'<script>`
	for _, d := range Catalog(Templates{}) {
		body, ok := d.Data["html"]
		if !ok {
			continue
		}
		vars := map[string]any{}
		for _, m := range htmlVar.FindAllStringSubmatch(body, -1) {
			vars[strings.TrimPrefix(strings.Split(m[1], ".")[1], ".")] = evil
		}
		for _, m := range regexp.MustCompile(`\{\{html \.([A-Za-z0-9_]+)`).FindAllStringSubmatch(body, -1) {
			vars[m[1]] = evil
		}
		// range bodies get one item carrying every field.
		item := map[string]any{}
		for k := range vars {
			item[k] = evil
		}
		for _, k := range []string{"matches", "items", "jobs"} {
			vars[k] = []any{item}
		}
		// A trusted (_html) variable carries sanitised markup, as its sender
		// must send it (SanitizeHTML).
		for k := range vars {
			if strings.HasSuffix(k, TrustedHTMLSuffix) {
				vars[k] = SanitizeHTML(`<script>alert(1)</script><b onclick="x()">ok</b>`)
			}
		}
		var out strings.Builder
		require.NoError(t, texttemplate.Must(texttemplate.New(d.Name).Parse(body)).Execute(&out, vars), d.Name)
		require.NotContains(t, out.String(), "<script>", d.Name)
		require.NotContains(t, out.String(), `href="https://evil`, d.Name)

		ht, err := htmltemplate.New(d.Name).Parse(body)
		require.NoError(t, err, d.Name)
		var hout strings.Builder
		require.NoError(t, ht.Execute(&hout, vars), d.Name)
		require.NotContains(t, hout.String(), "<script>", d.Name)
		require.NotContains(t, hout.String(), "&amp;amp;", d.Name+": escaped twice")
	}
}

func TestEscapeHTMLVars(t *testing.T) {
	require.Equal(t, `{{if .a}}<b>{{html .a}}</b>{{end}} {{html .b.c}}`, escapeHTMLVars(`{{if .a}}<b>{{.a}}</b>{{end}} {{ .b.c }}`))
	require.Equal(t, `<div>{{.report_html}}</div>`, escapeHTMLVars(`<div>{{.report_html}}</div>`), "a trusted variable is markup")
}

// The paid ATS report email shows the (sanitised) report as markup under
// both engines: text/template outputs it as is; service-notification's
// html/template receives a trusted variable as template.HTML
// (service-notification#829).
func TestATSReportEmail_RendersSanitisedReport(t *testing.T) {
	var body string
	for _, d := range Catalog(Templates{}) {
		if d.Name == DefaultTemplateATSReport {
			body = d.Data["html"]
		}
	}
	require.NotEmpty(t, body)
	report := SanitizeHTML(`<html><head><style>body{color:red}</style><script>alert(1)</script></head><body>` +
		`<h2 onclick="x()">Your CV</h2><table><tr><td style="color:red">Score</td><td>82</td></tr></table>` +
		`<p><a href="javascript:alert(1)">bad</a> <a href="https://stawicv.com/dashboard/">good</a></p></body></html>`)
	require.NotContains(t, report, "<script")
	require.NotContains(t, report, "<style")
	require.NotContains(t, report, "body{color")
	require.NotContains(t, report, "onclick")
	require.NotContains(t, report, "style=")
	require.NotContains(t, report, "javascript:")
	require.Contains(t, report, "<h2>Your CV</h2>")
	require.Contains(t, report, `href="https://stawicv.com/dashboard/"`)

	vars := map[string]any{"overall_score": 82.0, "dashboard_url": "https://stawicv.com/dashboard/#cv", "report_html": report}
	var out strings.Builder
	require.NoError(t, texttemplate.Must(texttemplate.New("t").Parse(body)).Execute(&out, vars))
	require.Contains(t, out.String(), "<h2>Your CV</h2>", "text/template: the report is markup")

	hvars := map[string]any{"overall_score": 82.0, "dashboard_url": "https://stawicv.com/dashboard/#cv", "report_html": htmltemplate.HTML(report)}
	var hout strings.Builder
	require.NoError(t, htmltemplate.Must(htmltemplate.New("t").Parse(body)).Execute(&hout, hvars))
	require.Contains(t, hout.String(), "<h2>Your CV</h2>", "html/template: a trusted variable is markup")
	require.Contains(t, hout.String(), `href="https://stawicv.com/dashboard/#cv"`)
}
