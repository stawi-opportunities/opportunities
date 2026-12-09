package notify

import (
	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// Paid job posting messages (apps/ats MESSAGE_TEMPLATE_POST_INTAKE_PAY and
// MESSAGE_TEMPLATE_POST_EXPIRING).
const (
	// DefaultTemplatePostIntakePay answers a job post sent by WhatsApp or
	// SMS that needs paying with its checkout link (variables job, link),
	// inside the 24-hour window the poster's message opened.
	DefaultTemplatePostIntakePay = "template.opportunities.post.intake.pay"
	// DefaultTemplatePostExpiring tells a poster their post ends soon, with
	// the link to add days (variables job_title, expires_at, extend_url).
	DefaultTemplatePostExpiring = "template.opportunities.post.expiring"
	// MetaTemplatePostExpiring is the Meta utility template the expiry
	// reminder is sent as on WhatsApp (body {{1}} = the job title), owner
	// checklist docs/ops/whatsapp-owner-checklist.md 8.4.
	MetaTemplatePostExpiring = "stawi_post_expiring"
)

// PostingCatalog is the paid-posting templates the ATS sends; the matching
// setup Job saves them (SyncCatalog).
func PostingCatalog(payName, expiringName string) []Definition {
	payName = OrDefault(payName, DefaultTemplatePostIntakePay)
	expiringName = OrDefault(expiringName, DefaultTemplatePostExpiring)
	both := func(body string) map[string]string { return map[string]string{"sms": body, "whatsapp": body} }
	expiringText := brand.Name + ": your job post{{if .job_title}} \"{{.job_title}}\"{{end}} comes down on {{.expires_at}}. " +
		"To keep it up, add days: {{.extend_url}}"
	return []Definition{
		{
			Name: payName, LanguageCode: "en",
			Description: "Post intake: the checkout link for a job post sent by message that needs paying (variables job, link).",
			Data: both(brand.Name + ": your {{if .job}}{{.job}} {{end}}job post goes up once it is paid. Pay here: {{.link}} " +
				"Never ask job seekers for money."),
		},
		{
			Name: payName, LanguageCode: "sw",
			Description: "Post intake: kiungo cha malipo cha tangazo la kazi lililotumwa kwa ujumbe (job, link).",
			Data: both(brand.Name + ": tangazo lako{{if .job}} la {{.job}}{{end}} litachapishwa likishalipiwa. Lipa hapa: {{.link}} " +
				"Usiwaombe watafuta kazi pesa."),
		},
		{
			Name: expiringName, LanguageCode: "en",
			// A phone-only poster gets it on WhatsApp, usually outside the
			// 24-hour window: the Meta utility template
			// MetaTemplatePostExpiring (English only, {{1}} = job_title,
			// static "Add days" button to the post-a-job page).
			Extra: map[string]any{"whatsapp": map[string]any{
				"name": MetaTemplatePostExpiring, "language": "en",
				"languages": whatsAppTemplateLanguages(), "params": []any{"job_title"},
			}},
			Description: "Job post ends soon (to the poster; variables job_title, expires_at, extend_url). Email, SMS and WhatsApp bodies.",
			Data: map[string]string{
				"subject": "Your job post{{if .job_title}} \"{{.job_title}}\"{{end}} ends on {{.expires_at}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your job post{{if .job_title}} <strong>{{.job_title}}</strong>{{end}} comes off ` + brand.Name + ` on <strong>{{.expires_at}}</strong>.</p>
  <p>Still looking? Add days to keep it up. Applicants you already have stay in your list either way.</p>
  {{if .extend_url}}<p><a href="{{.extend_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Add days</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Never ask an applicant for money.</p>
</body></html>`,
				"text":     "Your job post{{if .job_title}} \"{{.job_title}}\"{{end}} comes down on {{.expires_at}}.\nAdd days to keep it up: {{.extend_url}}\n",
				"sms":      expiringText,
				"whatsapp": expiringText,
			},
		},
	}
}
