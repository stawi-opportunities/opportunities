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
}
