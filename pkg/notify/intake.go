package notify

import (
	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// Templates that answer a job post sent by WhatsApp or SMS (apps/ats
// MESSAGE_TEMPLATE_POST_INTAKE_LINK / _HELP). Each has an English and a
// Swahili version and an "sms" and a "whatsapp" body (plain text). The
// replies go out inside the 24-hour window the poster's own message opened,
// so WhatsApp sends the body as text: no Meta-approved template (extra
// "whatsapp") is named, and the Swahili body is never a Meta template. The
// matching setup Job saves them (SyncCatalog); the ATS only sends them.
const (
	DefaultTemplatePostIntakeLink = "template.opportunities.post.intake.link"
	DefaultTemplatePostIntakeHelp = "template.opportunities.post.intake.help"
)

// IntakeCatalog is the post-intake reply templates. Their variables are the
// ATS reply payload (business.IntakeReply): job and link for the link
// reply; missing and post_url (the site's post-a-job page) for the help
// reply. Links come from the payload, never from the template.
func IntakeCatalog(linkName, helpName string) []Definition {
	linkName = OrDefault(linkName, DefaultTemplatePostIntakeLink)
	helpName = OrDefault(helpName, DefaultTemplatePostIntakeHelp)
	both := func(body string) map[string]string { return map[string]string{"sms": body, "whatsapp": body} }
	return []Definition{
		{
			Name: linkName, LanguageCode: "en",
			Description: "Post intake: the confirm link for a job sent by message (variables job, link).",
			Data: both(brand.Name + ": we got your {{if .job}}{{.job}} {{end}}job. Within 24 hours, open {{.link}} , " +
				"sign in with this phone number and check it before it goes up. Never ask job seekers for money."),
		},
		{
			Name: linkName, LanguageCode: "sw",
			Description: "Post intake: kiungo cha kuthibitisha kazi iliyotumwa kwa ujumbe (job, link).",
			Data: both(brand.Name + ": tumepokea kazi yako{{if .job}} ya {{.job}}{{end}}. Ndani ya saa 24, fungua {{.link}} , " +
				"ingia kwa nambari hii ya simu na uhakikishe maelezo kabla haijachapishwa. Usiwaombe watafuta kazi pesa."),
		},
		{
			Name: helpName, LanguageCode: "en",
			Description: "Post intake: how to write a job post message (variables missing, post_url).",
			Data: both(brand.Name + ": to post a job (your first one is free), send one message like this:\n" +
				"JOB: House help\nTOWN: Kisumu\nPAY: 12000 a month\nSTART: now\n" +
				"DETAILS: Cooking and cleaning, two children.{{if .post_url}}\nOr post at {{.post_url}}{{end}}"),
		},
		{
			Name: helpName, LanguageCode: "sw",
			Description: "Post intake: jinsi ya kuandika ujumbe wa kazi (missing, post_url).",
			Data: both(brand.Name + ": kutangaza kazi (ya kwanza ni bure), tuma ujumbe mmoja hivi:\n" +
				"KAZI: Msaidizi wa nyumbani\nMJI: Kisumu\nMSHAHARA: 12000 kwa mwezi\nKUANZA: sasa\n" +
				"MAELEZO: Kupika na kusafisha, watoto wawili.{{if .post_url}}\nAu tangaza kwenye {{.post_url}}{{end}}"),
		},
	}
}

// MetaTemplateNewApplicant is the Meta utility template telling a free post's
// poster that someone applied (body {{1}} = the job title), the WhatsApp form of
// template.opportunities.ats.applicant.new.
const MetaTemplateNewApplicant = "stawi_new_applicant"

// MetaTemplateMatches is the Meta utility template a match alert is sent as
// when service-notification delivers it on WhatsApp (body {{1}} = the number
// of new matches; the link is a static button). The match alert templates
// name it in extra.whatsapp (matchesWhatsApp); the owner submits it
// (docs/ops/whatsapp-owner-checklist.md).
const MetaTemplateMatches = "stawi_job_matches"

// MetaTemplateFreeTeaser is the Meta utility template for the free teaser
// (body {{1}} = the job title, {{2}} = how many more strong matches,
// {{3}} = the local Starter price; the subscribe link is a static button).
// The free teaser names it only when Templates.WhatsAppFreeTeaser is set to
// it, after Meta approves it (docs/ops/whatsapp-owner-checklist.md 8.5).
const MetaTemplateFreeTeaser = "stawi_free_match"
