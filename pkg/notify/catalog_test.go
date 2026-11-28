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
