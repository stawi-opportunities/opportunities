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
)

// PostReviewCatalog is the post review templates; the matching setup Job
// saves them (SyncCatalog).
func PostReviewCatalog() []Definition {
	short := brand.Name + " moderation: a job post{{if .job_title}} \"{{.job_title}}\"{{end}} is waiting for review" +
		"{{if .reason}} ({{.reason}}){{end}}. Review it: {{.review_url}}"
	return []Definition{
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
