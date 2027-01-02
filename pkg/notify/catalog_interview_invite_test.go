package notify_test

import (
	htmltemplate "html/template"
	"strings"
	"testing"
	texttemplate "text/template"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// renderZero renders a part the way service-notification renders a payload
// that omitted a key (missingkey=zero): optional signals fields leave no
// placeholder behind.
func renderZero(t *testing.T, def notify.Definition, part string, vars map[string]any) string {
	t.Helper()
	var b strings.Builder
	if part == "html" {
		tpl, err := htmltemplate.New(def.Name + "/" + part).Option("missingkey=zero").Parse(def.Data[part])
		require.NoError(t, err, part)
		require.NoError(t, tpl.Execute(&b, vars), part)
		return b.String()
	}
	tpl, err := texttemplate.New(def.Name + "/" + part).Option("missingkey=zero").Parse(def.Data[part])
	require.NoError(t, err, part)
	require.NoError(t, tpl.Execute(&b, vars), part)
	return b.String()
}

// The interview invitation notice renders the time, place and safe meeting
// link stored on the signal, plus a tracker deep link. Raw mailbox content and
// sender details are never template variables.
func TestCatalog_InterviewInviteRendersDetectedDetailsOnly(t *testing.T) {
	def, ok := catalogByName(notify.Templates{})[notify.DefaultTemplateInterviewInvite]
	require.True(t, ok, "catalog must include the interview invitation notice")
	require.Contains(t, notify.RequiredTemplateNames(), notify.DefaultTemplateInterviewInvite)
	vars := map[string]any{
		"application_id":  "app-1",
		"signal_id":       "sig-1",
		"job_title":       "Backend Engineer",
		"employer":        "Acme Ltd",
		"interview_time":  "Tue, 5 Jan 2027 09:30 UTC",
		"location":        "Nairobi office",
		"meeting_link":    "https://meet.example.com/abc",
		"application_url": "https://site.test/dashboard/?application=app-1#applications",
		// Never supplied by the delivery worker; make the privacy assertion explicit.
		"excerpt": "SECRET_EXCERPT_MARKER",
		"body":    "SECRET_BODY_MARKER",
		"sender":  "recruiter@acme.test",
	}
	require.Equal(t, "Interview invitation: Backend Engineer", renderStrict(t, def, "subject", vars))
	for _, part := range []string{"html", "text"} {
		out := renderStrict(t, def, part, vars)
		require.Contains(t, out, "Backend Engineer", part)
		require.Contains(t, out, "Acme Ltd", part)
		require.Contains(t, out, "Tue, 5 Jan 2027 09:30 UTC", part)
		require.Contains(t, out, "Nairobi office", part)
		require.Contains(t, out, "https://meet.example.com/abc", part)
		require.Contains(t, out, "https://site.test/dashboard/?application=app-1#applications", part)
		require.NotContains(t, out, "SECRET_EXCERPT_MARKER", part)
		require.NotContains(t, out, "SECRET_BODY_MARKER", part)
		require.NotContains(t, out, "recruiter@acme.test", part)
	}
}

// Optional time, place and link fields render safely when the classifier did
// not extract them: the tracker link still works and no placeholder leaks.
func TestCatalog_InterviewInviteRendersWithoutOptionalFields(t *testing.T) {
	def := catalogByName(notify.Templates{})[notify.DefaultTemplateInterviewInvite]
	vars := map[string]any{
		"application_id":  "app-1",
		"signal_id":       "sig-1",
		"job_title":       "Backend Engineer",
		"employer":        "",
		"interview_time":  "",
		"location":        "",
		"meeting_link":    "",
		"application_url": "https://site.test/dashboard/?application=app-1#applications",
	}
	varsMissingOptional := map[string]any{
		"job_title":       "Backend Engineer",
		"application_url": "https://site.test/dashboard/?application=app-1#applications",
	}
	for _, tc := range []struct {
		name   string
		vars   map[string]any
		render func(t *testing.T, def notify.Definition, part string, vars map[string]any) string
	}{
		{"empty optional fields", vars, renderStrict},
		{"missing optional fields", varsMissingOptional, renderZero},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subject := tc.render(t, def, "subject", tc.vars)
			require.Contains(t, subject, "Backend Engineer")
			require.LessOrEqual(t, len(subject), 70)
			text := tc.render(t, def, "text", tc.vars)
			require.Contains(t, text, "https://site.test/dashboard/?application=app-1#applications")
			require.NotContains(t, text, "Where:")
			require.NotContains(t, text, "Join:")
			require.NotContains(t, text, "Time:")
			require.NotContains(t, text, "<no value>")
			require.NotContains(t, text, "%!")
			html := tc.render(t, def, "html", tc.vars)
			require.Contains(t, html, "https://site.test/dashboard/?application=app-1#applications")
			require.NotContains(t, html, "Where:")
			require.NotContains(t, html, "Join the interview")
			require.NotContains(t, html, "Time:")
			require.NotContains(t, html, "<no value>")
		})
	}
}

func TestCatalog_InterviewInviteOverride(t *testing.T) {
	names := catalogByName(notify.Templates{InterviewInvite: "template.custom.interview.invite"})
	def, ok := names["template.custom.interview.invite"]
	require.True(t, ok)
	require.NotEmpty(t, def.Data["subject"])
	for n := range names {
		require.False(t, strings.HasSuffix(n, "interview.invite") && n != "template.custom.interview.invite")
	}
}
