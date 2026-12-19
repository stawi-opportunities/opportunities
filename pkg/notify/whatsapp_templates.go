package notify

import (
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// Meta templates the owner submits for the product notifications
// (docs/ops/whatsapp-owner-checklist.md 8.6 onwards). A notification names
// one only once the owner has it approved and sets its WHATSAPP_TEMPLATE_*
// variable on matching (Templates.WhatsApp*); until then it has no
// extra.whatsapp, goes out on WhatsApp as free-form text (delivered only
// inside the 24-hour window) and service-notification falls back to the
// recipient's email address when Meta refuses it.
const (
	MetaTemplateRenewalDue        = "stawi_renewal_due"
	MetaTemplatePassEnding        = "stawi_pass_ending"
	MetaTemplatePassEnded         = "stawi_pass_ended"
	MetaTemplateATSReport         = "stawi_ats_report"
	MetaTemplateCVUpdate          = "stawi_cv_update"
	MetaTemplateInterviewInvite   = "stawi_interview_invite"
	MetaTemplateInterviewBooked   = "stawi_interview_booked"
	MetaTemplateApplicationUpdate = "stawi_application_update"
	MetaTemplateNewJobs           = "stawi_new_jobs"
	MetaTemplatePostLive          = "stawi_post_live"
	MetaTemplatePostNotApproved   = "stawi_post_not_approved"
)

// Payload keys holding WhatsApp template parameters. Meta rejects an empty
// parameter, so the senders fill each with a non-empty fallback (WAText);
// the email and SMS bodies keep reading the plain variables, which may be
// empty. A key a sender leaves out (an ATS report without a score) makes
// service-notification skip the template and fall back to email.
const (
	WAKeyPlanName     = "wa_plan_name"
	WAKeyAccessUntil  = "wa_access_until"
	WAKeyCheckoutRef  = "checkout_ref"
	WAKeyScore        = "wa_score"
	WAKeyDays         = "wa_days"
	WAKeyEmployerName = "wa_employer_name"
	WAKeyJobTitle     = "wa_job_title"
	WAKeySlotLocal    = "slot_local"
	WAKeyCount        = "wa_count"
	WAKeyCountry      = "wa_country"
	WAKeyReason       = "wa_reason"
)

// Fallbacks for WhatsApp parameters the data does not have.
const (
	WAFallbackPlanName = "Starter"
	WAFallbackDate     = "soon"
	WAFallbackEmployer = "An employer"
	WAFallbackJobTitle = "a role"
	WAFallbackCountry  = "your area"
	WAFallbackReason   = "it does not meet our posting rules"
)

// WAText is value on one line with single spaces (Meta rejects a parameter
// with a newline, a tab or four spaces in a row), or fallback when that is
// empty.
func WAText(value, fallback string) string {
	if v := strings.Join(strings.Fields(value), " "); v != "" {
		return v
	}
	return fallback
}

// WADate is t as "2 January 2006", or WAFallbackDate for a zero time.
func WADate(t time.Time) string {
	if t.IsZero() {
		return WAFallbackDate
	}
	return t.UTC().Format("2 January 2006")
}

// WANumber is n as a whole number, or "" when it is not positive (the
// parameter is then left out).
func WANumber(n float64) string {
	if n <= 0 {
		return ""
	}
	return strconv.FormatFloat(n, 'f', 0, 64)
}

// whatsAppTemplate is extra.whatsapp naming the approved Meta template name
// with its body parameters (payload keys, in {{n}} order) and the payload
// keys of its dynamic URL buttons. An empty name gives no extra: the
// template is not approved yet.
func whatsAppTemplate(name string, params []string, buttons ...string) map[string]any {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	def := map[string]any{
		"name": name, "language": "en",
		"languages": whatsAppTemplateLanguages(), "params": toAny(params),
	}
	if len(buttons) > 0 {
		def["button_params"] = toAny(buttons)
	}
	return map[string]any{"whatsapp": def}
}

func toAny(ss []string) []any {
	out := make([]any, 0, len(ss))
	for _, s := range ss {
		out = append(out, s)
	}
	return out
}

// SeekerLocation is the zone to show a seeker times in: their own IANA zone
// when it is valid, else their country's (an ISO-3166 alpha-2 code), else UTC.
func SeekerLocation(zone, country string) *time.Location {
	if zone = strings.TrimSpace(zone); zone != "" {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc
		}
	}
	if loc := locale.Zone(country); loc != nil {
		return loc
	}
	return time.UTC
}

// LocalSlot is t as a seeker reads it, e.g. "Mon 15 Dec 2026, 10:00 EAT",
// in SeekerLocation(zone, country).
func LocalSlot(t time.Time, zone, country string) string {
	return t.In(SeekerLocation(zone, country)).Format("Mon 2 Jan 2006, 15:04 MST")
}
