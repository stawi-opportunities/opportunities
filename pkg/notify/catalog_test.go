package notify_test

import (
	"bytes"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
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
		"matches": []any{}, "teaser": "You have 2 new matches. Upgrade to see them",
		"upgrade_url": "https://site.test/pricing/", "dashboard_url": "https://site.test/dashboard/#matches",
	}
	require.Equal(t, "You have 2 new matches. Upgrade to see them", render("subject", teaserOnly))
	html := render("html", teaserOnly)
	require.Contains(t, html, "You have 2 new matches. Upgrade to see them")
	require.Contains(t, html, `href="https://site.test/pricing/"`)

	mixed := map[string]any{
		"matches":     []any{map[string]any{"title": "Go Engineer", "company": "Acme"}},
		"teaser":      "You have 1 new match. Upgrade to see it",
		"upgrade_url": "https://site.test/pricing/", "dashboard_url": "https://site.test/dashboard/#matches",
	}
	require.Equal(t, "New matches for you", render("subject", mixed))
	text := render("text", mixed)
	require.Contains(t, text, "Go Engineer @ Acme")
	require.Contains(t, text, "You have 1 new match. Upgrade to see it: https://site.test/pricing/")
}

// The pass emails name the end date and link to the renew URL, and the
// reminder says plainly that nothing renews or is charged.
func TestCatalog_PassEmailsRender(t *testing.T) {
	defs := map[string]notify.Definition{}
	for _, d := range notify.Catalog(notify.Templates{}) {
		defs[d.Name] = d
	}
	vars := map[string]any{
		"plan_name": "Starter", "access_until": "29 December 2026",
		"renew_url":     "https://site.test/dashboard/?renew=starter#billing",
		"dashboard_url": "https://site.test/dashboard/#billing",
	}
	for _, name := range []string{notify.DefaultTemplatePassEndingSoon, notify.DefaultTemplatePassEnded} {
		def, ok := defs[name]
		require.True(t, ok, name)
		for _, part := range []string{"subject", "html", "text"} {
			var b strings.Builder
			require.NoError(t, template.Must(template.New(part).Parse(def.Data[part])).Execute(&b, vars), name+"/"+part)
			out := b.String()
			if part == "subject" {
				require.Contains(t, out, "Starter", name)
				continue
			}
			require.Contains(t, out, "29 December 2026", name+"/"+part)
			require.Contains(t, out, "renew=starter", name+"/"+part)
		}
	}
	var b strings.Builder
	require.NoError(t, template.Must(template.New("t").Parse(defs[notify.DefaultTemplatePassEndingSoon].Data["text"])).Execute(&b, vars))
	require.Contains(t, b.String(), "do not renew automatically")
}

// Templates carry the product name from pkg/brand and never a site host:
// every link comes from the payload (dashboard_url, plans_url, book_url),
// which the services build from PUBLIC_SITE_URL.
func TestCatalog_BrandAndNoHostLiterals(t *testing.T) {
	branded := 0
	for _, def := range notify.Catalog(notify.Templates{}) {
		for part, body := range def.Data {
			require.NotContains(t, body, "Stawi Opportunities", "%s %s", def.Name, part)
			for _, host := range []string{"stawi.org", "stawicv.com", "http://", "https://"} {
				require.NotContains(t, body, host, "%s %s: links must come from the payload", def.Name, part)
			}
			if strings.Contains(body, brand.Name) {
				branded++
			}
		}
	}
	require.GreaterOrEqual(t, branded, 5, "footers and subjects name the product")
}
