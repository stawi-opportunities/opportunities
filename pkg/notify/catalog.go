package notify

import (
	"regexp"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// Definition is one service-notification template the opportunities product owns.
// Name is the template id used in Notification.Template (and MESSAGE_TEMPLATE_* env).
// Data keys become TemplateData.Type (email channel uses "subject", "html", "text").
// Detail strings are Go text/templates executed against the notification payload.
type Definition struct {
	// Name is the stable template id (e.g. template.opportunities.matches.digest).
	Name string
	// LanguageCode defaults to "en" when empty.
	LanguageCode string
	// Description is stored for operators (extra metadata).
	Description string
	// Data maps channel/part type → Go template body.
	// Email routing expects at least "subject" and "html" (see service-notification emailsmtp).
	Data map[string]string
	// Extra is stored on the template next to the description, e.g.
	// "whatsapp": the Meta-approved template service-notification sends.
	Extra map[string]any
}

// Catalog returns every opportunities template that must exist in service-notification.
// Names come from cfg (resolved via Templates helpers) so env overrides stay consistent.
func Catalog(cfg Templates) []Definition {
	defs := catalog(cfg)
	for i := range defs {
		if h, ok := defs[i].Data["html"]; ok {
			defs[i].Data["html"] = escapeHTMLVars(h)
		}
	}
	return defs
}

// htmlVar is a bare variable output in a template: {{.name}} or {{.a.b}}.
var htmlVar = regexp.MustCompile(`\{\{\s*(\.[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)*)\s*\}\}`)

// escapeHTMLVars HTML-escapes every variable an html body outputs
// ({{.x}} becomes {{html .x}}): payload values (company names, titles)
// are text, never markup, whichever template engine service-notification
// runs (text/template's html function; html/template treats it as its own
// escaper and does not escape twice). Conditions ({{if .x}}) are untouched.
// A trusted variable (name ending in TrustedHTMLSuffix, sanitised by the
// sender with SanitizeHTML) is output as markup.
func escapeHTMLVars(body string) string {
	return htmlVar.ReplaceAllStringFunc(body, func(m string) string {
		path := htmlVar.FindStringSubmatch(m)[1]
		if strings.HasSuffix(path, TrustedHTMLSuffix) {
			return m
		}
		return "{{html " + path + "}}"
	})
}

// matchesWhatsApp is extra.whatsapp of the match alert templates. A match
// alert names no channel: service-notification sends it on WhatsApp to a
// seeker reached by phone, usually outside the 24-hour window, so as the
// Meta template MetaTemplateMatches with the alert's count as {{1}}. Meta
// templates are English only (whatsAppTemplateLanguages).
func matchesWhatsApp() map[string]any {
	return map[string]any{"whatsapp": map[string]any{
		"name": MetaTemplateMatches, "language": "en",
		"languages": whatsAppTemplateLanguages(), "params": []any{"count"},
	}}
}

// whatsAppTemplateLanguages maps every notification language to the one
// language the Meta templates are approved in: English. A Swahili recipient
// is sent the en template; service-notification falls back to "language"
// for any language missing here, so it never asks Meta for an unapproved sw
// template.
func whatsAppTemplateLanguages() map[string]any {
	return map[string]any{"en": "en"}
}

// matchesWhatsAppBody is the "whatsapp" body of the match alert templates: the
// text of MetaTemplateMatches, which is what a WhatsApp recipient reads.
const matchesWhatsAppBody = "Hi! You have {{printf \"%.0f\" .count}} new job matches on " + brand.Name + ". See them: {{.dashboard_url}}"

func catalog(cfg Templates) []Definition {
	return []Definition{
		{
			Name:         cfg.Ready(),
			LanguageCode: "en",
			Description:  "Per-match alert when match_alerts is enabled (Path A / preference rematch).",
			Extra:        matchesWhatsApp(),
			Data: map[string]string{
				"subject": "A new job matches your CV{{if .title}}: {{.title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>We found a strong fit for your profile.</p>
  {{if .title}}<p style="font-size:18px;font-weight:600">{{.title}}</p>{{end}}
  {{if .company}}<p style="color:#64748b">{{.company}}</p>{{end}}
  {{if .score}}<p>Match score: <strong>{{.score}}</strong></p>{{end}}
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">View matches</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + `</p>
</body></html>`,
				"text":     "New match{{if .title}}: {{.title}}{{end}}{{if .company}} at {{.company}}{{end}}.\nOpen: {{.dashboard_url}}\n",
				"whatsapp": matchesWhatsAppBody,
			},
		},
		{
			Name:         cfg.Free(),
			LanguageCode: "en",
			Description:  "Free-tier match alert (after the free-tier delay): unlocked matches, then a teaser count of the locked ones with an upgrade link.",
			Extra:        matchesWhatsApp(),
			Data: map[string]string{
				"subject": "{{if .matches}}New jobs that match your CV{{else}}{{.teaser}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  {{if .matches}}<p>New matches for your profile:</p>
  <ul style="padding-left:18px">
  {{range .matches}}
    <li style="margin-bottom:10px"><strong>{{.title}}</strong>{{if .company}} — {{.company}}{{end}}</li>
  {{end}}
  </ul>
  <p><a href="{{.dashboard_url}}">View them on your dashboard</a></p>{{end}}
  {{if .teaser}}<p style="font-size:16px;font-weight:600">{{.teaser}}</p>
  <p><a href="{{.upgrade_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Upgrade</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + `</p>
</body></html>`,
				"text":     "{{range .matches}}- {{.title}}{{if .company}} @ {{.company}}{{end}}\n{{end}}{{if .matches}}Dashboard: {{.dashboard_url}}\n{{end}}{{if .teaser}}{{.teaser}}: {{.upgrade_url}}\n{{end}}",
				"whatsapp": matchesWhatsAppBody,
			},
		},
		{
			Name:         cfg.Digest(),
			LanguageCode: "en",
			Description:  "Paid/trial match digest: up to 3 highest-scoring unseen matches.",
			Extra:        matchesWhatsApp(),
			Data: map[string]string{
				"subject": "{{if .count}}{{printf \"%.0f\" .count}} new jobs that fit your CV{{else}}New jobs that fit your CV{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Here are your highest-fit roles right now.</p>
  <ul style="padding-left:18px">
  {{range .matches}}
    <li style="margin-bottom:12px">
      <strong>{{.title}}</strong>{{if .company}} — {{.company}}{{end}}
      {{if .score}} <span style="color:#219c3f">({{.score}})</span>{{end}}
      {{if .apply_url}}<br/><a href="{{.apply_url}}">Apply</a>{{else if .slug}}<br/><a href="{{$.dashboard_url}}">Open dashboard</a>{{end}}
    </li>
  {{else}}
    <li>No new matches this period — keep your CV fresh for better results.</li>
  {{end}}
  </ul>
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open dashboard</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · You can change digest frequency in Settings</p>
</body></html>`,
				"text":     "Your top matches ({{if .count}}{{printf \"%.0f\" .count}}{{end}}):\n{{range .matches}}- {{.title}}{{if .company}} @ {{.company}}{{end}}\n{{end}}\nDashboard: {{.dashboard_url}}\n",
				"whatsapp": matchesWhatsAppBody,
			},
		},
		{
			Name:         cfg.WeeklyJobs(),
			LanguageCode: "en",
			Description:  "Unpaid re-engagement: sample of new jobs (not personalised match scores).",
			Data: map[string]string{
				"subject": "New jobs this week{{if .country}} in {{.country}}{{end}}. See which fit your CV",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Fresh openings you might like{{if .country}} ({{.country}}){{end}}.</p>
  <ul style="padding-left:18px">
  {{range .jobs}}
    <li style="margin-bottom:10px">
      <strong>{{.title}}</strong>{{if .company}} — {{.company}}{{end}}
      {{if .apply_url}}<br/><a href="{{.apply_url}}">View</a>{{end}}
    </li>
  {{else}}
    <li>No new listings in this window.</li>
  {{end}}
  </ul>
  <p>Subscribe for personalised AI matches scored against your CV.</p>
  <p><a href="{{.plans_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">See plans</a></p>
</body></html>`,
				"text": "New roles{{if .country}} in {{.country}}{{end}}:\n{{range .jobs}}- {{.title}}{{if .company}} @ {{.company}}{{end}}\n{{end}}\nPlans: {{.plans_url}}\n",
			},
		},
		{
			Name:         cfg.CVStale(),
			LanguageCode: "en",
			Description:  "Nudge when CV has not been updated for a long period.",
			Data: map[string]string{
				"subject": "Is your CV up to date? An old CV gets weaker matches",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your CV on ` + brand.Name + ` looks out of date{{if .days_since_upload}} (about {{printf "%.0f" .days_since_upload}} days){{end}}.</p>
  <p>Updating skills and recent roles improves match quality.</p>
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Update CV</a></p>
</body></html>`,
				"text": "Your CV may be stale{{if .days_since_upload}} (~{{printf \"%.0f\" .days_since_upload}} days){{end}}. Update: {{.dashboard_url}}\n",
			},
		},
		{
			Name:         cfg.ATSReportEmail(),
			LanguageCode: "en",
			Description:  "One-time paid CV ATS report delivery.",
			Data: map[string]string{
				"subject": "Your " + brand.Name + " ATS report (score {{if .overall_score}}{{printf \"%.0f\" .overall_score}}{{end}})",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your ATS report is ready.</p>
  <p>Overall score: <strong>{{if .overall_score}}{{printf "%.0f" .overall_score}}{{end}}</strong>
  {{if .jobs_scored}} · Jobs scored: {{printf "%.0f" .jobs_scored}}{{end}}
  {{if .avg_match_fit}} · Avg job fit: {{printf "%.0f" .avg_match_fit}}{{end}}</p>
  {{if .target_role}}<p>Target role: {{.target_role}}</p>{{end}}
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open CV hub</a></p>
  {{if .report_html}}<hr/><div>{{.report_html}}</div>{{end}}
</body></html>`,
				"text": "Your ATS report is ready. Score: {{if .overall_score}}{{printf \"%.0f\" .overall_score}}{{end}}. Dashboard: {{.dashboard_url}}\n",
			},
		},
		{
			Name:         cfg.ATSInterviewScheduledTemplate(),
			LanguageCode: "en",
			Description:  "ATS: candidate interview booked (sent by the ATS app; variables job_title, slot_start, slot_end, book_url, ics).",
			Data: map[string]string{
				"subject": "Interview scheduled{{if .job_title}}: {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your interview{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}} is booked.</p>
  {{if .slot_start}}<p>When: {{.slot_start}}{{if .slot_end}} to {{.slot_end}}{{end}}</p>{{end}}
  {{if .book_url}}<p><a href="{{.book_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">View or reschedule</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · A calendar invite is attached when your email client supports it.</p>
</body></html>`,
				"text": "Your interview{{if .job_title}} for {{.job_title}}{{end}} is booked.\n{{if .slot_start}}When: {{.slot_start}}{{if .slot_end}} to {{.slot_end}}{{end}}\n{{end}}{{if .book_url}}Details: {{.book_url}}\n{{end}}",
			},
		},
		{
			Name:         cfg.ATSInterviewProposedTemplate(),
			LanguageCode: "en",
			Description:  "ATS: an employer proposed an interview; the candidate picks a time (variables job_title, employer_name, duration_min, book_url).",
			Data: map[string]string{
				"subject": "Pick a time for your interview{{if .job_title}}: {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>{{if .employer_name}}{{.employer_name}}{{else}}An employer{{end}} would like to interview you{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}.</p>
  <p>Choose a time that suits you{{if .duration_min}} (about {{.duration_min}} minutes){{end}}. You get a calendar invite once it is booked.</p>
  {{if .book_url}}<p><a href="{{.book_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Choose a time</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + `</p>
</body></html>`,
				"text": "{{if .employer_name}}{{.employer_name}}{{else}}An employer{{end}} would like to interview you{{if .job_title}} for {{.job_title}}{{end}}.\nChoose a time{{if .duration_min}} (about {{.duration_min}} minutes){{end}}: {{.book_url}}\n",
			},
		},
		{
			Name:         cfg.ATSApplicantNewTemplate(),
			LanguageCode: "en",
			// A phone-only poster gets it on WhatsApp, usually outside the 24-hour
			// window: the Meta utility template MetaTemplateNewApplicant (English only).
			Extra: map[string]any{"whatsapp": map[string]any{
				"name": MetaTemplateNewApplicant, "language": "en",
				"languages": whatsAppTemplateLanguages(), "params": []any{"job_title"},
			}},
			Description: "ATS: someone applied to a free job post (to the poster; variables job_title, applicants_url). Email, SMS and WhatsApp bodies: a phone-only poster gets it by phone.",
			Data: map[string]string{
				"subject": "New applicant{{if .job_title}} for {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Someone applied{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}.</p>
  <p>See their profile, shortlist or turn them down, and set up a meeting in your applicants.</p>
  {{if .applicants_url}}<p><a href="{{.applicants_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">See applicants</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Never ask an applicant for money.</p>
</body></html>`,
				"text":     "Someone applied{{if .job_title}} for {{.job_title}}{{end}}.\nSee your applicants: {{.applicants_url}}\n",
				"sms":      brand.Name + ": someone applied{{if .job_title}} for {{.job_title}}{{end}}.{{if .applicants_url}} See applicants: {{.applicants_url}}{{else}} See your applicants in Stawi CV Hire.{{end}}",
				"whatsapp": brand.Name + ": someone applied{{if .job_title}} for {{.job_title}}{{end}}.{{if .applicants_url}} See applicants: {{.applicants_url}}{{else}} See your applicants in Stawi CV Hire.{{end}}",
			},
		},
		{
			Name:         cfg.PassEndingSoonTemplate(),
			LanguageCode: "en",
			Description:  "Paid plan renewal notice. With pay_url: a monthly subscription's renewal is due and could not be charged automatically (pay link). Without: a one-month pass ends in 3 days (passes do not renew). Variables plan_name, access_until, renew_url, pay_url, dashboard_url.",
			Data: map[string]string{
				"subject": "{{if .pay_url}}Your {{if .plan_name}}{{.plan_name}} {{end}}renewal is due{{else}}Your {{if .plan_name}}{{.plan_name}} {{end}}pass ends on {{.access_until}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
{{if .pay_url}}
  <p>Your {{if .plan_name}}<strong>{{.plan_name}}</strong> {{end}}plan renews every month{{if .access_until}}, and the next month starts on <strong>{{.access_until}}</strong>{{end}}.</p>
  <p>We could not take this month's payment automatically. Pay it to keep your matches and apply details.</p>
  <p><a href="{{.pay_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Pay for this month</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Don't want to renew? Cancel the renewal under Billing on your <a href="{{.dashboard_url}}">dashboard</a>.</p>
{{else}}
  <p>Your {{if .plan_name}}<strong>{{.plan_name}}</strong> {{end}}pass ends on <strong>{{.access_until}}</strong>.</p>
  <p>Passes do not renew automatically and you will not be charged. To keep your matches and apply details after that date, buy another month — it starts when this one ends.</p>
  <p><a href="{{.renew_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Renew for another month</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Turn these reminders off under Billing on your <a href="{{.dashboard_url}}">dashboard</a>.</p>
{{end}}
</body></html>`,
				"text": "{{if .pay_url}}Your {{if .plan_name}}{{.plan_name}} {{end}}plan renews every month. We could not take this month's payment automatically.\nPay for this month: {{.pay_url}}\nCancel the renewal under Billing on your dashboard: {{.dashboard_url}}\n{{else}}Your {{if .plan_name}}{{.plan_name}} {{end}}pass ends on {{.access_until}}. Passes do not renew automatically and you will not be charged.\nRenew for another month: {{.renew_url}}\n{{end}}",
			},
		},
		{
			Name:         cfg.PassEndedTemplate(),
			LanguageCode: "en",
			Description:  "Paid pass has ended; variables plan_name, access_until, renew_url, dashboard_url.",
			Data: map[string]string{
				"subject": "Your {{if .plan_name}}{{.plan_name}} {{end}}pass has ended",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your {{if .plan_name}}<strong>{{.plan_name}}</strong> {{end}}pass ended on <strong>{{.access_until}}</strong>, and your account is back on the free plan.</p>
  <p>Buy another month to get your full matches and apply details back.</p>
  <p><a href="{{.renew_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Renew for another month</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + `</p>
</body></html>`,
				"text": "Your {{if .plan_name}}{{.plan_name}} {{end}}pass ended on {{.access_until}}; your account is back on the free plan.\nRenew for another month: {{.renew_url}}\n",
			},
		},
		{
			Name:         cfg.ATSApplicationUpdatedTemplate(),
			LanguageCode: "en",
			Description:  "ATS: a candidate's application changed (variables status: received|rejected|hired, job_title, employer_name, applications_url).",
			Data: map[string]string{
				"subject": "{{if eq .status \"received\"}}Application received{{else if eq .status \"hired\"}}Congratulations{{else}}Update on your application{{end}}{{if .job_title}}: {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  {{if eq .status "received"}}<p>Your application{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}{{if .employer_name}} at {{.employer_name}}{{end}} was received. The employer will be in touch.</p>
  {{else if eq .status "hired"}}<p>Congratulations: {{if .employer_name}}{{.employer_name}}{{else}}the employer{{end}} has marked you as hired{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}.</p>
  {{else}}<p>Thank you for applying{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}. The employer has decided not to move forward with your application.</p>{{end}}
  {{if .applications_url}}<p><a href="{{.applications_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Your applications</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + `</p>
</body></html>`,
				"text": "{{if eq .status \"received\"}}Your application{{if .job_title}} for {{.job_title}}{{end}} was received.{{else if eq .status \"hired\"}}Congratulations, you were hired{{if .job_title}} for {{.job_title}}{{end}}.{{else}}The employer has decided not to move forward with your application{{if .job_title}} for {{.job_title}}{{end}}.{{end}}\n{{if .applications_url}}Your applications: {{.applications_url}}\n{{end}}",
			},
		},
		{
			Name:         cfg.ATSWorkspaceInviteTemplate(),
			LanguageCode: "en",
			Description:  "ATS: invitation to a company workspace in Stawi CV Hire (variables workspace_name, role, invite_url, expires_at).",
			Data: map[string]string{
				"subject": "You're invited to {{if .workspace_name}}{{.workspace_name}} on {{end}}Stawi CV Hire",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>You have been invited to join {{if .workspace_name}}<strong>{{.workspace_name}}</strong>{{else}}a company workspace{{end}} on Stawi CV Hire{{if .role}} as {{.role}}{{end}}.</p>
  <p><a href="{{.invite_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Accept the invitation</a></p>
  <p style="font-size:12px;color:#94a3b8">The link works once{{if .expires_at}} and expires on {{.expires_at}}{{end}}. If you did not expect it, ignore this email. ` + brand.Name + `</p>
</body></html>`,
				"text": "You have been invited to join {{if .workspace_name}}{{.workspace_name}}{{else}}a company workspace{{end}} on Stawi CV Hire{{if .role}} as {{.role}}{{end}}.\nAccept: {{.invite_url}}\nThe link works once{{if .expires_at}} and expires on {{.expires_at}}{{end}}.\n",
			},
		},
		{
			Name:         cfg.PaymentReceiptTemplate(),
			LanguageCode: "en",
			Description:  "Receipt of a paid checkout, sent once when the purchase is activated; variables item_name, amount (as charged, e.g. KES 1,300), paid_on, reference, renews (monthly plans), access_until, dashboard_url.",
			Data: map[string]string{
				"subject": "Your " + brand.Name + " receipt{{if .item_name}}: {{.item_name}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Thank you for your payment.</p>
  <table style="border-collapse:collapse">
    <tr><td style="padding:4px 12px 4px 0;color:#64748b">Item</td><td style="padding:4px 0"><strong>{{.item_name}}</strong></td></tr>
    <tr><td style="padding:4px 12px 4px 0;color:#64748b">Amount</td><td style="padding:4px 0"><strong>{{.amount}}</strong></td></tr>
    <tr><td style="padding:4px 12px 4px 0;color:#64748b">Paid on</td><td style="padding:4px 0">{{.paid_on}}</td></tr>
    {{if .access_until}}<tr><td style="padding:4px 12px 4px 0;color:#64748b">Paid until</td><td style="padding:4px 0">{{.access_until}}</td></tr>{{end}}
    <tr><td style="padding:4px 12px 4px 0;color:#64748b">Reference</td><td style="padding:4px 0">{{.reference}}</td></tr>
  </table>
  {{if .renews}}<p>Your plan renews every month until you cancel it under Billing on your dashboard.</p>{{end}}
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open your dashboard</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Keep this email as your receipt.</p>
</body></html>`,
				"text": "Thank you for your payment.\nItem: {{.item_name}}\nAmount: {{.amount}}\nPaid on: {{.paid_on}}\n{{if .access_until}}Paid until: {{.access_until}}\n{{end}}Reference: {{.reference}}\n{{if .renews}}Your plan renews every month until you cancel it under Billing on your dashboard.\n{{end}}Dashboard: {{.dashboard_url}}\n",
			},
		},
	}
}

// RequiredTemplateNames is the default set of template ids (no env overrides).
func RequiredTemplateNames() []string {
	return RequiredTemplateNamesFor(Templates{})
}

// RequiredTemplateNamesFor is the template ids for cfg (env overrides
// applied).
func RequiredTemplateNamesFor(cfg Templates) []string {
	defs := Catalog(cfg)
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}
