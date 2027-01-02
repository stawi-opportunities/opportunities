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
	return escapeHTML(catalog(cfg))
}

// SyncCatalog is every template the setup Job saves in service-notification:
// the Catalog plus the ATS app's job posting messages (the WhatsApp/SMS
// post intake replies and the paid posting messages), which the ATS sends
// but never saves, and the post review messages (pkg/postreview).
func SyncCatalog(cfg Templates) []Definition {
	defs := Catalog(cfg)
	defs = append(defs, escapeHTML(IntakeCatalog(cfg.PostIntakeLink, cfg.PostIntakeHelp))...)
	defs = append(defs, escapeHTML(PostingCatalog(cfg.PostIntakePay, cfg.PostExpiring))...)
	return append(defs, escapeHTML(PostReviewCatalog(cfg))...)
}

// escapeHTML escapes the variables of every html body in defs.
func escapeHTML(defs []Definition) []Definition {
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

// freeTeaserWhatsApp is extra.whatsapp of the free teaser: the approved
// MetaTemplateMatches until the owner has the teaser template approved and
// sets Templates.WhatsAppFreeTeaser, then that one with its parameters.
func freeTeaserWhatsApp(cfg Templates) map[string]any {
	name := strings.TrimSpace(cfg.WhatsAppFreeTeaser)
	if name == "" {
		return matchesWhatsApp()
	}
	return map[string]any{"whatsapp": map[string]any{
		"name": name, "language": "en",
		"languages": whatsAppTemplateLanguages(), "params": []any{"title", "more_count", "price"},
	}}
}

// weeklyJobsWhatsApp is extra.whatsapp of the free weekly new-jobs digest,
// only while the digest is switched on (WEEKLY_JOBS_DIGEST_ENABLED).
func weeklyJobsWhatsApp(cfg Templates) map[string]any {
	if !cfg.WeeklyJobsDigestEnabled {
		return nil
	}
	return whatsAppTemplate(cfg.WhatsAppNewJobs, []string{WAKeyCount, WAKeyCountry})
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
// text of MetaTemplateMatches, which is what a WhatsApp recipient reads. It is
// also their "sms" body, for a seeker who chose SMS over WhatsApp. The count
// is in brackets so one match reads correctly too.
const matchesWhatsAppBody = "Hi! You have new job matches on " + brand.Name + "{{with index . \"count\"}} ({{.}}){{end}}. See them: {{.dashboard_url}}"

// freeTeaserWhatsAppBody is the "whatsapp" body of the free teaser, read by a
// recipient inside the 24-hour window; outside it the Meta template is sent.
const freeTeaserWhatsAppBody = "A strong match for you on " + brand.Name + ": {{.title}}{{if .company}} at {{.company}}{{end}}. {{.job_url}}\n" +
	"Subscribers got it {{.delay_text}} ago.{{if and .more_count (ne (print .more_count) \"0\")}} You have {{.more_count}} more strong {{if .more_plural}}matches{{else}}match{{end}} waiting.{{end}} " +
	"Get your best match the moment it appears, with the fit score and the apply link: {{.plan_name}}, {{.price}} a month. Subscribe: {{.subscribe_url}}"

// freeTeaserSMSBody is the free teaser for a seeker who chose SMS: short,
// with the job link and the subscribe link.
const freeTeaserSMSBody = brand.Name + ": a strong match for you: {{.title}} {{.job_url}} Subscribers got it {{.delay_text}} ago. Your best match the moment it appears, {{.price}}/month: {{.subscribe_url}}"

func catalog(cfg Templates) []Definition {
	return []Definition{
		{
			Name:         cfg.Ready(),
			LanguageCode: "en",
			Description:  "Paid every-match alert: at most one match at or above MATCHING_ALERT_MIN_SCORE, never one already alerted (variables count, several, matches[title, company, fit_pct, apply_url, job_url], dashboard_url).",
			Extra:        matchesWhatsApp(),
			Data: map[string]string{
				"subject": "A strong new match{{with index . \"matches\"}}: {{(index . 0).title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>A strong new match, the moment it appeared:</p>
  <ul style="padding-left:18px">
  {{range index . "matches"}}
    <li style="margin-bottom:12px">
      <strong>{{.title}}</strong>{{if .company}} at {{.company}}{{end}} <span style="color:#219c3f">{{.fit_pct}}% fit</span><br/>
      {{if .apply_url}}<a href="{{.apply_url}}">Apply</a> · {{end}}<a href="{{.job_url}}">See the job</a>
    </li>
  {{end}}
  </ul>
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">All your matches</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · We only alert you to matches we think are a very strong fit.</p>
</body></html>`,
				"text":     "A strong new match:\n{{range index . \"matches\"}}- {{.title}}{{if .company}} at {{.company}}{{end}} ({{.fit_pct}}% fit)\n  {{if .apply_url}}Apply: {{.apply_url}}{{else}}See the job: {{.job_url}}{{end}}\n{{end}}All your matches: {{.dashboard_url}}\n",
				"whatsapp": matchesWhatsAppBody,
				"sms":      matchesWhatsAppBody,
			},
		},
		{
			Name:         cfg.Free(),
			LanguageCode: "en",
			Description:  "Free teaser (once per free-tier delay): one strong match subscribers got that long ago, how many more strong matches the seeker has, the Starter price, with what mobile money charges today and a one-tap subscribe link (variables title, company, job_url, more_count, more_plural, delay_text, plan_name, price, subscribe_url).",
			Extra:        freeTeaserWhatsApp(cfg),
			Data: map[string]string{
				"subject": "A strong match for you: {{.title}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Here is a strong match for you:</p>
  <p style="font-size:18px;font-weight:600;margin-bottom:0">{{.title}}</p>
  {{if .company}}<p style="color:#64748b;margin-top:0">{{.company}}</p>{{end}}
  <p><a href="{{.job_url}}">See the job</a></p>
  <p>Subscribers got this match {{.delay_text}} ago.{{if and .more_count (ne (print .more_count) "0")}} You have {{.more_count}} more strong {{if .more_plural}}matches{{else}}match{{end}} waiting.{{end}}</p>
  <p>With {{.plan_name}} you get your best match the moment it appears, with its fit score and the link to apply. {{.plan_name}} is {{.price}} a month. Cancel any time.</p>
  <p><a href="{{.subscribe_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Subscribe for {{.price}} a month</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · On the free plan you get one match like this every {{.delay_text}} at most.</p>
</body></html>`,
				"text":     "A strong match for you: {{.title}}{{if .company}} at {{.company}}{{end}}\nSee the job: {{.job_url}}\n\nSubscribers got this match {{.delay_text}} ago.{{if and .more_count (ne (print .more_count) \"0\")}} You have {{.more_count}} more strong {{if .more_plural}}matches{{else}}match{{end}} waiting.{{end}}\nWith {{.plan_name}} you get your best match the moment it appears, with its fit score and the link to apply, for {{.price}} a month.\nSubscribe: {{.subscribe_url}}\n",
				"whatsapp": freeTeaserWhatsAppBody,
				"sms":      freeTeaserSMSBody,
			},
		},
		{
			Name:         cfg.Digest(),
			LanguageCode: "en",
			Description:  "Paid match digest: at most one unalerted match at or above MATCHING_ALERT_MIN_SCORE; not sent when none qualify.",
			Extra:        matchesWhatsApp(),
			Data: map[string]string{
				"subject": "A strong new match for you",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your best new match:</p>
  <ul style="padding-left:18px">
  {{range index . "matches"}}
    <li style="margin-bottom:12px">
      <strong>{{.title}}</strong>{{if .company}} at {{.company}}{{end}} <span style="color:#219c3f">{{.fit_pct}}% fit</span><br/>
      {{if .apply_url}}<a href="{{.apply_url}}">Apply</a> · {{end}}<a href="{{.job_url}}">See the job</a>
    </li>
  {{end}}
  </ul>
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">All your matches</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · You can change digest frequency in Settings</p>
</body></html>`,
				"text":     "Your best new match:\n{{range index . \"matches\"}}- {{.title}}{{if .company}} at {{.company}}{{end}} ({{.fit_pct}}% fit)\n  {{if .apply_url}}Apply: {{.apply_url}}{{else}}See the job: {{.job_url}}{{end}}\n{{end}}All your matches: {{.dashboard_url}}\n",
				"whatsapp": matchesWhatsAppBody,
				"sms":      matchesWhatsAppBody,
			},
		},
		{
			Name:         cfg.WeeklyJobs(),
			LanguageCode: "en",
			Description:  "Unpaid re-engagement: sample of new jobs (not personalised match scores).",
			Extra:        weeklyJobsWhatsApp(cfg),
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
			Description:  "Nudge when CV has not been updated for a long period (at most one per seeker every 30 days).",
			Extra:        whatsAppTemplate(cfg.WhatsAppCVUpdate, []string{WAKeyDays}),
			Data: map[string]string{
				"subject": "Is your CV up to date? An old CV gets weaker matches",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your CV on ` + brand.Name + ` looks out of date{{if and .days_since_upload (ne (print .days_since_upload) "0")}} (about {{.days_since_upload}} days){{end}}.</p>
  <p>Updating skills and recent roles improves match quality.</p>
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Update CV</a></p>
</body></html>`,
				"text": "Your CV may be stale{{if and .days_since_upload (ne (print .days_since_upload) \"0\")}} (~{{.days_since_upload}} days){{end}}. Update: {{.dashboard_url}}\n",
			},
		},
		{
			Name:         cfg.ATSReportEmail(),
			LanguageCode: "en",
			Description:  "One-time paid CV ATS report delivery.",
			Extra:        whatsAppTemplate(cfg.WhatsAppATSReport, []string{WAKeyScore}),
			Data: map[string]string{
				"subject": "Your " + brand.Name + " ATS report (score {{if and .overall_score (ne (print .overall_score) \"0\")}}{{.overall_score}}{{end}})",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your ATS report is ready.</p>
  <p>Overall score: <strong>{{if and .overall_score (ne (print .overall_score) "0")}}{{.overall_score}}{{end}}</strong>
  {{if and .jobs_scored (ne (print .jobs_scored) "0")}} · Jobs scored: {{.jobs_scored}}{{end}}
  {{if and .avg_match_fit (ne (print .avg_match_fit) "0")}} · Avg job fit: {{.avg_match_fit}}{{end}}</p>
  {{if .target_role}}<p>Target role: {{.target_role}}</p>{{end}}
  <p><a href="{{.dashboard_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open CV hub</a></p>
  {{if .report_html}}<hr/><div>{{.report_html}}</div>{{end}}
</body></html>`,
				"text": "Your ATS report is ready. Score: {{if and .overall_score (ne (print .overall_score) \"0\")}}{{.overall_score}}{{end}}. Dashboard: {{.dashboard_url}}\n",
			},
		},
		{
			Name:         cfg.ATSInterviewScheduledTemplate(),
			LanguageCode: "en",
			Description:  "ATS: candidate interview booked (sent by the ATS app; variables job_title, slot_start, slot_end, slot_local, book_url, ics).",
			Extra:        whatsAppTemplate(cfg.WhatsAppInterviewBooked, []string{WAKeyJobTitle, WAKeySlotLocal}),
			Data: map[string]string{
				"subject": "Interview scheduled{{if .job_title}}: {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your interview{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}} is booked.</p>
  {{if .slot_local}}<p>When: {{.slot_local}}</p>{{else if .slot_start}}<p>When: {{.slot_start}}{{if .slot_end}} to {{.slot_end}}{{end}}</p>{{end}}
  {{if .book_url}}<p><a href="{{.book_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">View or reschedule</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · A calendar invite is attached when your email client supports it.</p>
</body></html>`,
				"text": "Your interview{{if .job_title}} for {{.job_title}}{{end}} is booked.\n{{if .slot_local}}When: {{.slot_local}}\n{{else if .slot_start}}When: {{.slot_start}}{{if .slot_end}} to {{.slot_end}}{{end}}\n{{end}}{{if .book_url}}Details: {{.book_url}}\n{{end}}",
			},
		},
		{
			Name:         cfg.ATSInterviewProposedTemplate(),
			LanguageCode: "en",
			Description:  "ATS: an employer proposed an interview; the candidate picks a time (variables job_title, employer_name, duration_min, book_url).",
			Extra:        whatsAppTemplate(cfg.WhatsAppInterviewInvite, []string{WAKeyEmployerName, WAKeyJobTitle}),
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
			Description:  "A month paid by mobile money ends in 3 days (nothing renews by itself). Variables plan_name, access_until, price, renew_url, dashboard_url.",
			Extra:        whatsAppTemplate(cfg.WhatsAppPassEnding, []string{WAKeyPlanName, WAKeyAccessUntil}),
			Data: map[string]string{
				"subject": "Your {{if .plan_name}}{{.plan_name}} {{end}}month ends on {{.access_until}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your {{if .plan_name}}<strong>{{.plan_name}}</strong> {{end}}month ends on <strong>{{.access_until}}</strong>.</p>
  <p>Nothing is taken from your phone automatically.{{if .price}} The next month costs {{.price}}; you see the exact amount before you pay.{{end}} Pay early and it is added after the month you have, so you lose no days.</p>
  <p>If you do not pay, your plan stops on {{.access_until}} and you keep the free plan. You can pay for a new month at any time.</p>
  <p><a href="{{.renew_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Pay for the next month</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Turn these reminders off under Billing on your <a href="{{.dashboard_url}}">dashboard</a>.</p>
</body></html>`,
				"text": "Your {{if .plan_name}}{{.plan_name}} {{end}}month ends on {{.access_until}}. Nothing is taken from your phone automatically.{{if .price}} The next month costs {{.price}}; you see the exact amount before you pay.{{end}} Pay early and it is added after the month you have.\nPay for the next month: {{.renew_url}}\nIf you do not pay, your plan stops on {{.access_until}} and you keep the free plan.\n",
			},
		},
		{
			Name:         cfg.RenewalDueTemplate(),
			LanguageCode: "en",
			Description:  "A monthly subscription's renewal is due and could not be charged automatically: pay link. Variables plan_name, access_until, price, pay_url, checkout_ref, dashboard_url.",
			Extra:        whatsAppTemplate(cfg.WhatsAppRenewalDue, []string{WAKeyPlanName, WAKeyAccessUntil}, WAKeyCheckoutRef),
			Data: map[string]string{
				"subject": "Your {{if .plan_name}}{{.plan_name}} {{end}}renewal is due",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your {{if .plan_name}}<strong>{{.plan_name}}</strong> {{end}}plan renews every month{{if .access_until}}, and the next month starts on <strong>{{.access_until}}</strong>{{end}}.</p>
  <p>We could not take this month's payment{{if .price}} of {{.price}}{{end}} automatically. Pay it to keep your matches and apply details.</p>
  <p><a href="{{.pay_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Pay for this month</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Don't want to renew? Cancel the renewal under Billing on your <a href="{{.dashboard_url}}">dashboard</a>.</p>
</body></html>`,
				"text": "Your {{if .plan_name}}{{.plan_name}} {{end}}plan renews every month. We could not take this month's payment{{if .price}} of {{.price}}{{end}} automatically.\nPay for this month: {{.pay_url}}\nCancel the renewal under Billing on your dashboard: {{.dashboard_url}}\n",
			},
		},
		{
			Name:         cfg.PassEndedTemplate(),
			LanguageCode: "en",
			Description:  "A month paid by mobile money has ended; variables plan_name, access_until, price, renew_url, dashboard_url.",
			Extra:        whatsAppTemplate(cfg.WhatsAppPassEnded, []string{WAKeyPlanName, WAKeyAccessUntil}),
			Data: map[string]string{
				"subject": "Your {{if .plan_name}}{{.plan_name}} {{end}}month has ended",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your {{if .plan_name}}<strong>{{.plan_name}}</strong> {{end}}month ended on <strong>{{.access_until}}</strong>, and your account is back on the free plan.</p>
  <p>Pay for another month to get your full matches and apply details back{{if .price}}: {{.price}}{{end}}. A full month starts when you pay.</p>
  <p><a href="{{.renew_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Pay for another month</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + `</p>
</body></html>`,
				"text": "Your {{if .plan_name}}{{.plan_name}} {{end}}month ended on {{.access_until}}; your account is back on the free plan.\nPay for another month{{if .price}} ({{.price}}){{end}}: {{.renew_url}}\n",
			},
		},
		{
			Name:         cfg.ATSApplicationUpdatedTemplate(),
			LanguageCode: "en",
			Description:  "ATS: a candidate's application changed (variables status: received|rejected|hired, job_title, employer_name, applications_url).",
			Extra:        whatsAppTemplate(cfg.WhatsAppApplicationUpdate, []string{WAKeyJobTitle, WAKeyEmployerName}),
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
			Name:         cfg.ReminderDueTemplate(),
			LanguageCode: "en",
			Description:  "Candidate follow-up reminder: one reminder due for a tracked active application (variables job_title, employer, application_url, reminder_url, application_id, reminder_id).",
			Data: map[string]string{
				"subject": "Reminder: follow up on {{if .job_title}}{{.job_title}}{{else}}your application{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>You planned to follow up on your application{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}{{if .employer}} at {{.employer}}{{end}}.</p>
  <p>Review a follow-up draft, mark a response, snooze or dismiss it in your tracker.</p>
  <p><a href="{{.application_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open your application</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · You turned on follow-up reminders in your tracker settings.</p>
</body></html>`,
				"text": "You planned to follow up on your application{{if .job_title}} for {{.job_title}}{{end}}{{if .employer}} at {{.employer}}{{end}}.\nReview a follow-up draft, mark a response, snooze or dismiss it: {{.application_url}}\n",
			},
		},
		{
			Name:         cfg.InterviewReminderTemplate(),
			LanguageCode: "en",
			Description:  "Candidate pre-interview reminder, timezone-localised (variables job_title, employer, scheduled_local, location, meeting_link, application_url, reminder_url, application_id, reminder_id, interview_id).",
			Data: map[string]string{
				"subject": "Interview reminder: {{if .job_title}}{{.job_title}}{{else}}your interview{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your interview{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}{{if .employer}} at {{.employer}}{{end}} is coming up{{if .scheduled_local}}: {{.scheduled_local}}{{end}}.</p>
  {{if .location}}<p>Where: {{.location}}</p>{{end}}
  {{if .meeting_link}}<p><a href="{{.meeting_link}}">Join the interview</a></p>{{end}}
  <p><a href="{{.application_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open your tracker</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · You turned on interview reminders in your tracker settings.</p>
</body></html>`,
				"text": "Your interview{{if .job_title}} for {{.job_title}}{{end}}{{if .employer}} at {{.employer}}{{end}} is coming up{{if .scheduled_local}}: {{.scheduled_local}}{{end}}.\n{{if .location}}Where: {{.location}}\n{{end}}{{if .meeting_link}}Join: {{.meeting_link}}\n{{end}}Open your tracker: {{.application_url}}\n",
			},
		},
		{
			Name:         cfg.InterviewInviteTemplate(),
			LanguageCode: "en",
			Description:  "Candidate notice for an interview invitation detected in connected email (variables job_title, employer, interview_time, location, meeting_link, application_url, application_id, signal_id).",
			Data: map[string]string{
				"subject": "Interview invitation{{if .job_title}}: {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>We found an interview invitation in your connected email{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}{{if .employer}} at {{.employer}}{{end}}.</p>
  {{if .interview_time}}<p><strong>Time:</strong> {{.interview_time}}</p>{{end}}
  {{if .location}}<p><strong>Where:</strong> {{.location}}</p>{{end}}
  {{if .meeting_link}}<p><a href="{{.meeting_link}}">Join the interview</a></p>{{end}}
  <p>Check the details and confirm or correct this update in your tracker before you reply.</p>
  <p><a href="{{.application_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open your tracker</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · We only read job-related updates from the mailbox you connected.</p>
</body></html>`,
				"text": "We found an interview invitation in your connected email{{if .job_title}} for {{.job_title}}{{end}}{{if .employer}} at {{.employer}}{{end}}.\n{{if .interview_time}}Time: {{.interview_time}}\n{{end}}{{if .location}}Where: {{.location}}\n{{end}}{{if .meeting_link}}Join: {{.meeting_link}}\n{{end}}Check the details and confirm or correct this update in your tracker: {{.application_url}}\n",
			},
		},
		{
			Name:         cfg.JobClosedTemplate(),
			LanguageCode: "en",
			Description:  "A tracked active job closed, expired or was withdrawn (variables job_title, employer, application_url, reason, application_id).",
			Data: map[string]string{
				"subject": "Job closed: {{if .job_title}}{{.job_title}}{{else}}an application you tracked{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>The job you applied for{{if .job_title}} (<strong>{{.job_title}}</strong>){{end}}{{if .employer}} at {{.employer}}{{end}} has closed.</p>
  <p>Your application record stays in your tracker, and pending reminders were stopped. Open it to see your next steps.</p>
  <p><a href="{{.application_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open your application</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + `</p>
</body></html>`,
				"text": "The job you applied for{{if .job_title}} ({{.job_title}}){{end}}{{if .employer}} at {{.employer}}{{end}} has closed.\nYour application record stays in your tracker, and pending reminders were stopped: {{.application_url}}\n",
			},
		},
		{
			Name:         cfg.DeadlineReminderTemplate(),
			LanguageCode: "en",
			Description:  "Candidate application deadline reminder for a tracked external application with a real deadline (variables job_title, employer, deadline, application_url, reminder_url, application_id, reminder_id).",
			Data: map[string]string{
				"subject": "Deadline reminder: {{if .job_title}}{{.job_title}}{{else}}your application{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your application{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}{{if .employer}} at {{.employer}}{{end}} is due{{if .deadline}} on {{.deadline}}{{end}}.</p>
  <p>Stawi CV prepared your pack; complete and send the application yourself on the employer's site. Stawi CV does not submit external applications for you.</p>
  <p><a href="{{.application_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open your application</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · You turned on deadline reminders in your tracker settings.</p>
</body></html>`,
				"text": "Your application{{if .job_title}} for {{.job_title}}{{end}}{{if .employer}} at {{.employer}}{{end}} is due{{if .deadline}} on {{.deadline}}{{end}}.\nStawi CV does not submit external applications for you.\nOpen your application: {{.application_url}}\n",
			},
		},
		{
			Name:         cfg.HearBackPromptTemplate(),
			LanguageCode: "en",
			Description:  "One-time did-you-hear-back prompt for a confirmed external application with no ATS event or email signal (variables job_title, employer, application_url, application_id).",
			Data: map[string]string{
				"subject": "Did you hear back{{if .job_title}}: {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Did you hear back about your application{{if .job_title}} for <strong>{{.job_title}}</strong>{{end}}{{if .employer}} at {{.employer}}{{end}}?</p>
  <p>If you have not heard back, open your tracker to update your application, mark a response or draft a follow-up yourself. Stawi CV did not contact the employer for you.</p>
  <p><a href="{{.application_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Open your tracker</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · You turned on follow-up reminders in your tracker settings. This is a one-time prompt.</p>
</body></html>`,
				"text": "Did you hear back about your application{{if .job_title}} for {{.job_title}}{{end}}{{if .employer}} at {{.employer}}{{end}}?\nOpen your tracker to update your application or draft a follow-up yourself: {{.application_url}}\n",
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
