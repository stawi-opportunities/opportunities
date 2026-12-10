package notify_test

import (
	htmltemplate "html/template"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// renderStrict renders one part of def the way service-notification does
// (html/template for "html", text/template otherwise) under missingkey=error.
func renderStrict(t *testing.T, def notify.Definition, part string, vars map[string]any) string {
	t.Helper()
	body, ok := def.Data[part]
	require.True(t, ok, "%s has no %s part", def.Name, part)
	var b strings.Builder
	if part == "html" {
		tpl, err := htmltemplate.New(def.Name + "/" + part).Option("missingkey=error").Parse(body)
		require.NoError(t, err, part)
		require.NoError(t, tpl.Execute(&b, vars), "%s %s", def.Name, part)
		return b.String()
	}
	tpl, err := template.New(def.Name + "/" + part).Option("missingkey=error").Parse(body)
	require.NoError(t, err, part)
	require.NoError(t, tpl.Execute(&b, vars), "%s %s", def.Name, part)
	return b.String()
}

// The paid match alert and digest render every part, never failing, when a
// message arrives without matches: the key missing, an empty list, or null.
// A matches.ready message without matches failed in service-notification
// with "index of untyped nil" on the subject (the deployment smoke test sent
// the pre-v8.3.25 payload, title and dashboard_url only, after #384).
func TestCatalog_MatchAlertsRenderWithoutMatches(t *testing.T) {
	defs := catalogByName(notify.Templates{})
	base := func() map[string]any {
		return map[string]any{"dashboard_url": "https://site.test/dashboard/#matches"}
	}
	cases := []struct {
		name string
		vars func() map[string]any
	}{
		{"matches missing", base},
		{"matches empty", func() map[string]any {
			v := base()
			v["matches"], v["several"], v["count"] = []any{}, false, float64(0)
			return v
		}},
		{"matches null", func() map[string]any {
			v := base()
			v["matches"] = nil
			return v
		}},
		{"legacy flat payload", func() map[string]any {
			v := base()
			v["title"] = "Go Engineer"
			return v
		}},
	}
	wantSubject := map[string]string{
		notify.DefaultTemplateMatchesReady:  "A strong new match",
		notify.DefaultTemplateMatchesDigest: "A strong new match for you",
	}
	for _, name := range []string{notify.DefaultTemplateMatchesReady, notify.DefaultTemplateMatchesDigest} {
		def, ok := defs[name]
		require.True(t, ok, name)
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				require.Equal(t, wantSubject[name], renderStrict(t, def, "subject", tc.vars()))
				for _, part := range []string{"html", "text", "whatsapp", "sms"} {
					out := renderStrict(t, def, part, tc.vars())
					require.Contains(t, out, "https://site.test/dashboard/#matches", part)
					require.NotContains(t, out, "<no value>", part)
					require.NotContains(t, out, "%!", part)
				}
			})
		}
	}
}

// With matches the guarded templates read as before: the alert subject names
// the first match, the WhatsApp text the count.
func TestCatalog_MatchAlertWithMatchesUnchanged(t *testing.T) {
	def := catalogByName(notify.Templates{})[notify.DefaultTemplateMatchesReady]
	vars := map[string]any{
		"dashboard_url": "https://site.test/dashboard/#matches", "several": false, "count": float64(1),
		"matches": []any{map[string]any{"title": "Nurse", "company": "Acme", "fit_pct": float64(91),
			"apply_url": "", "job_url": "https://site.test/jobs/nurse/"}},
	}
	require.Equal(t, "A strong new match: Nurse", renderStrict(t, def, "subject", vars))
	require.Contains(t, renderStrict(t, def, "whatsapp", vars), "You have new job matches on "+brand.Name+" (1).")
	require.Contains(t, renderStrict(t, def, "text", vars), "- Nurse at Acme (91% fit)")
}
