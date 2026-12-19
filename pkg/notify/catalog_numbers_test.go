package notify_test

import (
	"encoding/json"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// service-notification stores a message's payload and reads its numbers back
// as json.Number, which printf's number verbs cannot print: every template
// prints a number as it is, and a zero reads as "none".
func TestCatalog_NumbersAsStoredByServiceNotification(t *testing.T) {
	for _, def := range notify.SyncCatalog(notify.Templates{}) {
		for part, body := range def.Data {
			require.NotRegexp(t, `printf\s+"%[-+# 0-9.]*[a-zA-Z]"`, body, "%s/%s", def.Name, part)
		}
	}
	stored := func(v map[string]any) map[string]any {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		out := map[string]any{}
		require.NoError(t, dec.Decode(&out))
		return out
	}
	byName := catalogByName(notify.Templates{})
	render := func(name, part string, vars map[string]any) string {
		var b strings.Builder
		body := byName[name].Data[part]
		require.NotEmpty(t, body, name)
		require.NoError(t, template.Must(template.New(name).Parse(body)).Execute(&b, vars))
		require.NotContains(t, b.String(), "%!")
		return b.String()
	}

	report := stored(map[string]any{"overall_score": 44, "jobs_scored": 0, "avg_match_fit": 0, "dashboard_url": "https://x.test/"})
	require.Equal(t, "Your Stawi CV ATS report (score 44)", render(notify.DefaultTemplateATSReport, "subject", report))
	require.Contains(t, render(notify.DefaultTemplateATSReport, "text", report), "Score: 44.")
	html := render(notify.DefaultTemplateATSReport, "html", report)
	require.Contains(t, html, "<strong>44</strong>")
	require.NotContains(t, html, "Jobs scored", "a report without matched jobs names no count")

	for _, part := range []string{"html", "text", "whatsapp"} {
		require.Contains(t, render(notify.DefaultTemplateMatchesFree, part, stored(teaserVars(4))), "4 more strong matches", part)
		require.NotContains(t, render(notify.DefaultTemplateMatchesFree, part, stored(teaserVars(0))), "more strong", part)
	}
	alert := stored(map[string]any{"count": 1, "several": false, "dashboard_url": "https://x.test/",
		"matches": []any{map[string]any{"title": "Nurse", "fit_pct": 91, "job_url": "https://x.test/j/"}}})
	require.Contains(t, render(notify.DefaultTemplateMatchesReady, "html", alert), "91% fit")
	require.Contains(t, render(notify.DefaultTemplateMatchesReady, "whatsapp", alert), "Stawi CV (1)")
}
