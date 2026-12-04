package notify

import (
	"context"
	"fmt"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// Templates that answer a job post sent by WhatsApp or SMS (apps/ats
// MESSAGE_TEMPLATE_POST_INTAKE_LINK / _HELP). Each has an English and a
// Swahili version and an "sms" and a "whatsapp" body (plain text). The
// replies go out inside the 24-hour window the poster's own message opened,
// so WhatsApp needs no Meta-approved template for them.
const (
	DefaultTemplatePostIntakeLink = "template.opportunities.post.intake.link"
	DefaultTemplatePostIntakeHelp = "template.opportunities.post.intake.help"
)

// IntakeCatalog is the post-intake reply templates; siteURL is the site
// origin ("https://stawicv.com") the help text points to.
func IntakeCatalog(linkName, helpName, siteURL string) []Definition {
	linkName = OrDefault(linkName, DefaultTemplatePostIntakeLink)
	helpName = OrDefault(helpName, DefaultTemplatePostIntakeHelp)
	postURL := strings.TrimRight(siteURL, "/") + "/post-job/"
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
			Description: "Post intake: how to write a job post message (variables missing).",
			Data: both(brand.Name + ": to post a job (your first one is free), send one message like this:\n" +
				"JOB: House help\nTOWN: Kisumu\nPAY: 12000 a month\nSTART: now\n" +
				"DETAILS: Cooking and cleaning, two children.\nOr post at " + postURL),
		},
		{
			Name: helpName, LanguageCode: "sw",
			Description: "Post intake: jinsi ya kuandika ujumbe wa kazi (missing).",
			Data: both(brand.Name + ": kutangaza kazi (ya kwanza ni bure), tuma ujumbe mmoja hivi:\n" +
				"KAZI: Msaidizi wa nyumbani\nMJI: Kisumu\nMSHAHARA: 12000 kwa mwezi\nKUANZA: sasa\n" +
				"MAELEZO: Kupika na kusafisha, watoto wawili.\nAu tangaza kwenye " + postURL),
		},
	}
}

// EnsureDefinitions saves each of defs that service-notification does not
// have yet (in its language).
func EnsureDefinitions(ctx context.Context, cli TemplateAdmin, defs []Definition) error {
	RegisterTemplates(defs)
	if cli == nil {
		return fmt.Errorf("notify: ensure templates: notification client is nil")
	}
	var failed []string
	for _, def := range defs {
		if err := ensureOne(ctx, cli, def, false); err != nil {
			failed = append(failed, def.Name+"/"+def.LanguageCode)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("notify: failed to ensure %d template(s): %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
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
