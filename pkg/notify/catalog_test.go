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

func renderPart(t *testing.T, def notify.Definition, part string, vars map[string]any) string {
	t.Helper()
	var b strings.Builder
	tpl := template.Must(template.New(def.Name + "/" + part).Option("missingkey=error").Parse(def.Data[part]))
	require.NoError(t, tpl.Execute(&b, vars), part)
	return b.String()
}

// teaserVars are the variables alerts.Dispatcher sends with the free teaser.
func teaserVars(more float64) map[string]any {
	return map[string]any{
		"candidate_id": "c1", "match_batch_id": "b1", "dashboard_url": "https://site.test/dashboard/#matches",
		"title": "Go Engineer", "company": "Acme", "job_url": "https://site.test/jobs/go-engineer/",
		"matches": []any{map[string]any{"canonical_id": "o1", "title": "Go Engineer", "company": "Acme",
			"slug": "go-engineer", "job_url": "https://site.test/jobs/go-engineer/"}},
		"count": float64(1), "more_count": more, "more_plural": more > 1, "delay_text": "2 days",
		"plan_name": "Starter", "price": "US$11 (KES 1,433 today)", "subscribe_url": "https://site.test/dashboard/?renew=starter#billing",
	}
}

// The free teaser renders every part under missingkey=error with what the
// dispatcher sends: one match without fit score or apply link, that
// subscribers got it the delay ago with N more, the local price and the
// one-tap subscribe link.
func TestCatalog_FreeTeaserRenders(t *testing.T) {
	def := catalogByName(notify.Templates{})[notify.DefaultTemplateMatchesFree]
	require.NotEmpty(t, def.Name)
	require.Equal(t, "A strong match for you: Go Engineer", renderPart(t, def, "subject", teaserVars(4)))
	for _, part := range []string{"html", "text", "whatsapp"} {
		out := renderPart(t, def, part, teaserVars(4))
		require.Contains(t, out, "Go Engineer", part)
		require.Contains(t, out, "2 days ago", part)
		require.Contains(t, out, "4 more strong matches", part)
		require.Contains(t, out, "US$11 (KES 1,433 today)", part)
		require.Contains(t, out, "https://site.test/dashboard/?renew=starter#billing", part)
		require.Contains(t, out, "https://site.test/jobs/go-engineer/", part)
		require.NotContains(t, strings.ToLower(out), "hurry", part)
		require.NotContains(t, strings.ToLower(out), "only today", part)
	}
	one := renderPart(t, def, "text", teaserVars(1))
	require.Contains(t, one, "You have 1 more strong match waiting.")
	none := renderPart(t, def, "text", teaserVars(0))
	require.NotContains(t, none, "more strong", "no count when there are no others")
	require.Contains(t, none, "Subscribers got this match 2 days ago.")
}

// The paid alert and digest render every part under missingkey=error with
// what their senders send: each match with its fit % and apply link.
func TestCatalog_PaidAlertsRender(t *testing.T) {
	row := func(title string, pct float64, apply string) map[string]any {
		return map[string]any{"canonical_id": "o", "title": title, "company": "Acme", "slug": "s",
			"job_url": "https://site.test/jobs/s/", "apply_url": apply, "score": pct / 100, "fit_pct": pct}
	}
	defs := catalogByName(notify.Templates{})
	for _, name := range []string{notify.DefaultTemplateMatchesReady, notify.DefaultTemplateMatchesDigest} {
		one := map[string]any{"candidate_id": "c", "match_batch_id": "b", "dashboard_url": "https://site.test/dashboard/#matches",
			"count": float64(1), "several": false,
			"matches": []any{row("Nurse", 93, "https://apply.test/1")}}
		html := renderPart(t, defs[name], "html", one)
		require.Contains(t, html, "93% fit", name)
		require.Contains(t, html, `href="https://apply.test/1"`, name)
		require.NotContains(t, html, "2 best", name)
		text := renderPart(t, defs[name], "text", one)
		require.Contains(t, text, "Apply: https://apply.test/1", name)
		subject := renderPart(t, defs[name], "subject", one)
		require.NotContains(t, subject, "2 best", name)
		renderPart(t, defs[name], "whatsapp", one)

		noApply := map[string]any{"dashboard_url": "https://site.test/dashboard/#matches",
			"count": float64(1), "several": false,
			"matches": []any{row("Midwife", 88, "")}}
		require.Contains(t, renderPart(t, defs[name], "text", noApply), "See the job: https://site.test/jobs/s/", name, "no apply link: the listing page")
	}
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
		{"alert, one match", notify.DefaultTemplateMatchesReady, map[string]any{"matches": []any{map[string]any{"title": "Data Analyst"}}}, "A strong new match: Data Analyst"},
		{"alert, several flag ignored", notify.DefaultTemplateMatchesReady, map[string]any{"several": true, "matches": []any{map[string]any{"title": "Data Analyst"}}}, "A strong new match: Data Analyst"},
		{"digest", notify.DefaultTemplateMatchesDigest, map[string]any{"several": true}, "A strong new match for you"},
		{"digest, no matches", notify.DefaultTemplateMatchesDigest, map[string]any{}, "A strong new match for you"},
		{"teaser", notify.DefaultTemplateMatchesFree, map[string]any{"title": "Data Analyst"}, "A strong match for you: Data Analyst"},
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

// The pass emails name the end date and link to the renew URL, and the
// reminder says plainly that nothing is charged by itself.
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
	require.Contains(t, b.String(), "Nothing is taken from your phone automatically")
	require.NotContains(t, b.String(), "costs", "no amount is named when it is unknown")
	vars["price"] = "US$11 (KES 1,433 today)"
	for _, name := range []string{notify.DefaultTemplatePassEndingSoon, notify.DefaultTemplatePassEnded} {
		for _, part := range []string{"html", "text"} {
			b.Reset()
			require.NoError(t, template.Must(template.New("t").Parse(defs[name].Data[part])).Execute(&b, vars))
			require.Contains(t, b.String(), "US$11 (KES 1,433 today)", "%s/%s: the dollar price and today's amount", name, part)
		}
	}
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
