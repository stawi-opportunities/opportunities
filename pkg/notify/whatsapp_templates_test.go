package notify_test

import (
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// approvedTemplates is every WHATSAPP_TEMPLATE_* set to the name submitted
// to Meta.
func approvedTemplates() notify.Templates {
	return notify.Templates{
		WhatsAppRenewalDue:        notify.MetaTemplateRenewalDue,
		WhatsAppPassEnding:        notify.MetaTemplatePassEnding,
		WhatsAppPassEnded:         notify.MetaTemplatePassEnded,
		WhatsAppATSReport:         notify.MetaTemplateATSReport,
		WhatsAppCVUpdate:          notify.MetaTemplateCVUpdate,
		WhatsAppInterviewInvite:   notify.MetaTemplateInterviewInvite,
		WhatsAppInterviewBooked:   notify.MetaTemplateInterviewBooked,
		WhatsAppApplicationUpdate: notify.MetaTemplateApplicationUpdate,
		WhatsAppNewJobs:           notify.MetaTemplateNewJobs,
		WhatsAppPostLive:          notify.MetaTemplatePostLive,
		WhatsAppPostNotApproved:   notify.MetaTemplatePostNotApproved,
		WeeklyJobsDigestEnabled:   true,
	}
}

// Each notification names its Meta template, with the parameters in the
// order of the template's {{n}}, once the owner sets its name.
func TestWhatsAppTemplates_NamedOnceApproved(t *testing.T) {
	tests := []struct {
		notification string
		meta         string
		params       []any
		buttons      []any
	}{
		{notify.DefaultTemplateRenewalDue, notify.MetaTemplateRenewalDue,
			[]any{notify.WAKeyPlanName, notify.WAKeyAccessUntil}, []any{notify.WAKeyCheckoutRef}},
		{notify.DefaultTemplatePassEndingSoon, notify.MetaTemplatePassEnding,
			[]any{notify.WAKeyPlanName, notify.WAKeyAccessUntil}, nil},
		{notify.DefaultTemplatePassEnded, notify.MetaTemplatePassEnded,
			[]any{notify.WAKeyPlanName, notify.WAKeyAccessUntil}, nil},
		{notify.DefaultTemplateATSReport, notify.MetaTemplateATSReport, []any{notify.WAKeyScore}, nil},
		{notify.DefaultTemplateCVStaleNudge, notify.MetaTemplateCVUpdate, []any{notify.WAKeyDays}, nil},
		{notify.DefaultTemplateATSInterviewProposed, notify.MetaTemplateInterviewInvite,
			[]any{notify.WAKeyEmployerName, notify.WAKeyJobTitle}, nil},
		{notify.DefaultTemplateATSInterviewScheduled, notify.MetaTemplateInterviewBooked,
			[]any{notify.WAKeyJobTitle, notify.WAKeySlotLocal}, nil},
		{notify.DefaultTemplateATSApplicationUpdated, notify.MetaTemplateApplicationUpdate,
			[]any{notify.WAKeyJobTitle, notify.WAKeyEmployerName}, nil},
		{notify.DefaultTemplateWeeklyJobsDigest, notify.MetaTemplateNewJobs,
			[]any{notify.WAKeyCount, notify.WAKeyCountry}, nil},
		{notify.DefaultTemplatePostReviewReleased, notify.MetaTemplatePostLive, []any{notify.WAKeyJobTitle}, nil},
		{notify.DefaultTemplatePostReviewRejected, notify.MetaTemplatePostNotApproved,
			[]any{notify.WAKeyJobTitle, notify.WAKeyReason}, nil},
	}
	approved := syncCatalogByName(approvedTemplates())
	pending := syncCatalogByName(notify.Templates{})
	for _, tt := range tests {
		t.Run(tt.notification, func(t *testing.T) {
			def, ok := approved[tt.notification]
			require.True(t, ok)
			wa, ok := def.Extra["whatsapp"].(map[string]any)
			require.True(t, ok, "an approved template is named")
			require.Equal(t, tt.meta, wa["name"])
			requireEnglishOnly(t, wa, tt.notification)
			require.Equal(t, tt.params, wa["params"])
			if tt.buttons == nil {
				require.NotContains(t, wa, "button_params")
			} else {
				require.Equal(t, tt.buttons, wa["button_params"])
			}

			_, named := pending[tt.notification].Extra["whatsapp"]
			require.False(t, named, "no template is named before the owner sets it")
		})
	}
}

// The weekly new-jobs digest names its template only while the digest is on.
func TestWhatsAppTemplates_NewJobsOnlyWhileDigestEnabled(t *testing.T) {
	cfg := approvedTemplates()
	cfg.WeeklyJobsDigestEnabled = false
	_, named := catalogByName(cfg)[notify.DefaultTemplateWeeklyJobsDigest].Extra["whatsapp"]
	require.False(t, named)
}

// The renewal notice (a subscription that could not be charged) and the pass
// reminder of a month paid by mobile money (nothing renews) are separate notifications now: each body
// says only its own thing.
func TestCatalog_RenewalDueAndPassEndingAreSeparate(t *testing.T) {
	defs := catalogByName(notify.Templates{})
	vars := map[string]any{
		"plan_name": "Starter", "access_until": "29 December 2026", "pay_url": "https://pay.test/c/sess_1",
		"renew_url": "https://site.test/dashboard/?renew=starter#billing", "dashboard_url": "https://site.test/dashboard/#billing",
	}
	render := func(name, part string) string {
		var b strings.Builder
		require.NoError(t, template.Must(template.New(part).Parse(defs[name].Data[part])).Execute(&b, vars), name+"/"+part)
		return b.String()
	}
	for _, part := range []string{"html", "text"} {
		due := render(notify.DefaultTemplateRenewalDue, part)
		require.Contains(t, due, "https://pay.test/c/sess_1")
		require.Contains(t, due, "could not take this month's payment")
		require.NotContains(t, due, "Nothing is taken from your phone")

		ending := render(notify.DefaultTemplatePassEndingSoon, part)
		require.Contains(t, ending, "Nothing is taken from your phone automatically")
		require.NotContains(t, ending, "pay.test")
	}
	require.Equal(t, "Your Starter renewal is due", render(notify.DefaultTemplateRenewalDue, "subject"))
}

// The booked interview email shows the seeker's local time when the sender
// has it, and the UTC slot otherwise (older outbox rows).
func TestCatalog_InterviewBookedShowsLocalTime(t *testing.T) {
	def := catalogByName(notify.Templates{})[notify.DefaultTemplateATSInterviewScheduled]
	for _, part := range []string{"html", "text"} {
		var b strings.Builder
		require.NoError(t, template.Must(template.New(part).Option("missingkey=zero").Parse(def.Data[part])).Execute(&b, map[string]any{
			"job_title": "Cook", "slot_start": "2026-12-15T07:00:00Z", "slot_local": "Tue 15 Dec 2026, 10:00 EAT",
		}))
		require.Contains(t, b.String(), "When: Tue 15 Dec 2026, 10:00 EAT", part)
		require.NotContains(t, b.String(), "2026-12-15T07:00:00Z", part)
	}
}

func TestWAText_NeverEmpty(t *testing.T) {
	require.Equal(t, "Gold", notify.WAText(" Gold ", notify.WAFallbackPlanName))
	require.Equal(t, "Starter", notify.WAText("  ", notify.WAFallbackPlanName))
	require.Equal(t, "Head cook (night shift)", notify.WAText("Head  cook\n\t(night     shift)", notify.WAFallbackJobTitle),
		"Meta rejects newlines, tabs and runs of spaces")
	require.Equal(t, "soon", notify.WADate(time.Time{}))
	require.Equal(t, "29 December 2026", notify.WADate(time.Date(2026, 12, 29, 23, 0, 0, 0, time.UTC)))
	require.Equal(t, "73", notify.WANumber(72.6))
	require.Empty(t, notify.WANumber(0), "no score: the WhatsApp parameter is left out")
}

// A booked slot reads in the seeker's zone, else their country's, else UTC.
func TestLocalSlot(t *testing.T) {
	slot := time.Date(2026, 12, 14, 7, 0, 0, 0, time.UTC)
	tests := []struct {
		name, zone, country, want string
	}{
		{"seeker zone", "Africa/Lagos", "KE", "Mon 14 Dec 2026, 08:00 WAT"},
		{"country zone", "", "KE", "Mon 14 Dec 2026, 10:00 EAT"},
		{"lower-case country", "", "za", "Mon 14 Dec 2026, 09:00 SAST"},
		{"invalid zone falls back to the country", "Mars/Olympus", "UG", "Mon 14 Dec 2026, 10:00 EAT"},
		{"nothing known", "", "", "Mon 14 Dec 2026, 07:00 UTC"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, notify.LocalSlot(slot, tt.zone, tt.country))
		})
	}
}

func syncCatalogByName(cfg notify.Templates) map[string]notify.Definition {
	out := map[string]notify.Definition{}
	for _, d := range notify.SyncCatalog(cfg) {
		out[d.Name] = d
	}
	return out
}
