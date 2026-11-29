package notify_test

import (
	"bytes"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func catalogByName(cfg notify.Templates) map[string]notify.Definition {
	out := map[string]notify.Definition{}
	for _, d := range notify.Catalog(cfg) {
		out[d.Name] = d
	}
	return out
}

func TestCatalog_IncludesATSInterviewScheduled(t *testing.T) {
	// ATS sends this template for every booked interview; nothing else
	// creates it, so without it the send fails and the message stays in the
	// ATS outbox.
	def, ok := catalogByName(notify.Templates{})["template.opportunities.ats.interview.scheduled"]
	require.True(t, ok, "catalog must include the ATS interview template")
	require.Equal(t, notify.DefaultTemplateATSInterviewScheduled, def.Name)
	require.Contains(t, notify.RequiredTemplateNames(), def.Name)

	vars := map[string]any{
		"job_title":  "Backend Engineer",
		"slot_start": "2026-12-01T09:00:00Z",
		"slot_end":   "2026-12-01T09:30:00Z",
		"book_url":   "https://opportunities.example.test/ats/interviews/i1",
		"ics":        "BEGIN:VCALENDAR\r\nEND:VCALENDAR",
	}
	for _, part := range []string{"subject", "html", "text"} {
		body, ok := def.Data[part]
		require.True(t, ok, "missing %s part", part)
		tpl, err := template.New(part).Option("missingkey=zero").Parse(body)
		require.NoError(t, err, part)
		var buf bytes.Buffer
		require.NoError(t, tpl.Execute(&buf, vars), part)
		require.Contains(t, buf.String(), "Backend Engineer", part)
		if part != "subject" {
			require.Contains(t, buf.String(), vars["book_url"], part)
			require.Contains(t, buf.String(), vars["slot_start"], part)
		}
	}
}

func TestCatalog_ATSInterviewScheduledOverride(t *testing.T) {
	names := catalogByName(notify.Templates{ATSInterviewScheduled: "template.custom.interview"})
	_, ok := names["template.custom.interview"]
	require.True(t, ok)
	for n := range names {
		require.False(t, strings.HasSuffix(n, "ats.interview.scheduled"), "default name must be replaced by the override")
	}
}

// The free-tier alert shows the unlocked matches and, for the locked ones,
// only the teaser and the upgrade link.
func TestCatalog_FreeAlertRendersTeaser(t *testing.T) {
	var def notify.Definition
	for _, d := range notify.Catalog(notify.Templates{}) {
		if d.Name == notify.DefaultTemplateMatchesFree {
			def = d
		}
	}
	require.NotEmpty(t, def.Name)
	render := func(part string, vars map[string]any) string {
		var b strings.Builder
		require.NoError(t, template.Must(template.New(part).Parse(def.Data[part])).Execute(&b, vars))
		return b.String()
	}
	teaserOnly := map[string]any{
		"matches": []any{}, "teaser": "2 new jobs match your CV. See them all",
		"upgrade_url": "https://site.test/pricing/", "dashboard_url": "https://site.test/dashboard/#matches",
	}
	require.Equal(t, "2 new jobs match your CV. See them all", render("subject", teaserOnly))
	html := render("html", teaserOnly)
	require.Contains(t, html, "2 new jobs match your CV. See them all")
	require.Contains(t, html, `href="https://site.test/pricing/"`)

	mixed := map[string]any{
		"matches":     []any{map[string]any{"title": "Go Engineer", "company": "Acme"}},
		"teaser":      "1 new job matches your CV. See it",
		"upgrade_url": "https://site.test/pricing/", "dashboard_url": "https://site.test/dashboard/#matches",
	}
	require.Equal(t, "New jobs that match your CV", render("subject", mixed))
	text := render("text", mixed)
	require.Contains(t, text, "Go Engineer @ Acme")
	require.Contains(t, text, "1 new job matches your CV. See it: https://site.test/pricing/")
}

// Subject lines name the job seeker's outcome (jobs that fit their CV) and
// render cleanly whether or not the optional fields are sent.
func TestCatalog_SubjectLines(t *testing.T) {
	defs := catalogByName(notify.Templates{})
	subject := func(name string, vars map[string]any) string {
		t.Helper()
		def, ok := defs[name]
		require.True(t, ok, name)
		var b strings.Builder
		tpl := template.Must(template.New(name).Option("missingkey=zero").Parse(def.Data["subject"]))
		require.NoError(t, tpl.Execute(&b, vars))
		return b.String()
	}
	cases := []struct {
		name string
		tpl  string
		vars map[string]any
		want string
	}{
		{"alert with title", notify.DefaultTemplateMatchesReady, map[string]any{"title": "Data Analyst"}, "A new job matches your CV: Data Analyst"},
		{"alert without title", notify.DefaultTemplateMatchesReady, map[string]any{}, "A new job matches your CV"},
		{"digest with count", notify.DefaultTemplateMatchesDigest, map[string]any{"count": float64(3)}, "3 new jobs that fit your CV"},
		{"digest without count", notify.DefaultTemplateMatchesDigest, map[string]any{}, "New jobs that fit your CV"},
		{"weekly jobs in a country", notify.DefaultTemplateWeeklyJobsDigest, map[string]any{"country": "Kenya"}, "New jobs this week in Kenya. See which fit your CV"},
		{"weekly jobs", notify.DefaultTemplateWeeklyJobsDigest, map[string]any{}, "New jobs this week. See which fit your CV"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := subject(tc.tpl, tc.vars)
			require.Equal(t, tc.want, got)
			require.LessOrEqual(t, len(got), 70, "subject lines stay short enough for a phone inbox")
		})
	}
}
