package notify

import "github.com/stawi-opportunities/opportunities/pkg/brand"

// Post review messages (pkg/postreview), sent by the matching service.
const (
	// DefaultTemplatePostReviewHeld tells a moderator a free post waits for
	// review (variables job_title, reason, review_url). Moderators are
	// addressed by contact id and sent on the SMS channel: an email contact
	// gets the email body, a phone contact the SMS. It has no WhatsApp
	// body: a free-form WhatsApp message outside the 24-hour window is
	// rejected by Meta.
	DefaultTemplatePostReviewHeld = "template.opportunities.post.review.held"
	// DefaultTemplatePostReviewReleased tells a poster a moderator put
	// their post up (variables job_title, job_url).
	DefaultTemplatePostReviewReleased = "template.opportunities.post.review.released"
	// DefaultTemplatePostReviewRejected tells a poster a moderator rejected
	// their post (variables job_title, reason).
	DefaultTemplatePostReviewRejected = "template.opportunities.post.review.rejected"
)

// PostReviewCatalog is the post review templates; the matching setup Job
// saves them (SyncCatalog). The poster's notices name their Meta template
// once cfg sets it (WHATSAPP_TEMPLATE_POST_LIVE / _POST_NOT_APPROVED).
func PostReviewCatalog(cfg Templates) []Definition {
	short := brand.Name + " moderation: a job post{{if .job_title}} \"{{.job_title}}\"{{end}} is waiting for review" +
		"{{if .reason}} ({{.reason}}){{end}}. Review it: {{.review_url}}"
	released := brand.Name + ": your job post{{if .job_title}} \"{{.job_title}}\"{{end}} is now live. See it: {{.job_url}} " +
		"Never ask job seekers for money."
	rejected := brand.Name + ": your job post{{if .job_title}} \"{{.job_title}}\"{{end}} was not approved" +
		"{{if .reason}}: {{.reason}}{{end}}. You can post again with the details corrected."
	return []Definition{
		{
			Name: DefaultTemplatePostReviewReleased, LanguageCode: "en",
			Description: "Post review: a moderator released a held free job post (to the poster; variables job_title, job_url).",
			Extra:       whatsAppTemplate(cfg.WhatsAppPostLive, []string{WAKeyJobTitle}),
			Data: map[string]string{
				"subject": "Your job post{{if .job_title}} \"{{.job_title}}\"{{end}} is live",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your job post{{if .job_title}} <strong>{{.job_title}}</strong>{{end}} was reviewed and is now live on ` + brand.Name + `.</p>
  <p>We will tell you when someone applies.</p>
  {{if .job_url}}<p><a href="{{.job_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">See your post</a></p>{{end}}
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Never ask an applicant for money.</p>
</body></html>`,
				"text":     "Your job post{{if .job_title}} \"{{.job_title}}\"{{end}} was reviewed and is now live.\nSee it: {{.job_url}}\n",
				"sms":      released,
				"whatsapp": released,
			},
		},
		{
			Name: DefaultTemplatePostReviewRejected, LanguageCode: "en",
			Description: "Post review: a moderator rejected a held free job post (to the poster; variables job_title, reason).",
			Extra:       whatsAppTemplate(cfg.WhatsAppPostNotApproved, []string{WAKeyJobTitle, WAKeyReason}),
			Data: map[string]string{
				"subject": "Your job post{{if .job_title}} \"{{.job_title}}\"{{end}} was not approved",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>Your job post{{if .job_title}} <strong>{{.job_title}}</strong>{{end}} was reviewed and not approved, so it is not shown on ` + brand.Name + `.</p>
  {{if .reason}}<p>Reason: {{.reason}}</p>{{end}}
  <p>You can post the job again with the details corrected.</p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` · Never ask an applicant for money.</p>
</body></html>`,
				"text":     "Your job post{{if .job_title}} \"{{.job_title}}\"{{end}} was reviewed and not approved.{{if .reason}}\nReason: {{.reason}}{{end}}\nYou can post it again with the details corrected.\n",
				"sms":      rejected,
				"whatsapp": rejected,
			},
		},
		{
			Name: DefaultTemplatePostReviewHeld, LanguageCode: "en",
			Description: "Post review: a free job post is held until a moderator reviews it (to each moderator contact; variables job_title, reason, review_url).",
			Data: map[string]string{
				"subject": "Job post to review{{if .job_title}}: {{.job_title}}{{end}}",
				"html": `<!DOCTYPE html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a">
  <p>A job post{{if .job_title}} <strong>{{.job_title}}</strong>{{end}} is hidden until a moderator reviews it{{if .reason}} ({{.reason}}){{end}}.</p>
  <p>Release it or reject it with a reason. The poster is waiting.</p>
  <p><a href="{{.review_url}}" style="display:inline-block;padding:10px 16px;background:#219c3f;color:#fff;text-decoration:none;border-radius:8px">Posts to review</a></p>
  <p style="font-size:12px;color:#94a3b8">` + brand.Name + ` moderation</p>
</body></html>`,
				"text": "A job post{{if .job_title}} \"{{.job_title}}\"{{end}} is hidden until a moderator reviews it{{if .reason}} ({{.reason}}){{end}}.\nPosts to review: {{.review_url}}\n",
				"sms":  short,
			},
		},
	}
}
