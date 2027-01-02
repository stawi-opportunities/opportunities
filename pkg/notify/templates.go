package notify

// Templates holds config-driven service-notification template names.
// Same idea as profile's MessageTemplateContactVerification env field.
type Templates struct {
	MatchesReady     string
	MatchesFree      string
	MatchesDigest    string
	WeeklyJobsDigest string
	CVStaleNudge     string
	ATSReport        string
	// ATSInterviewScheduled must match the ATS app's
	// MESSAGE_TEMPLATE_ATS_INTERVIEW_SCHEDULED.
	ATSInterviewScheduled string
	// PassEndingSoon / PassEnded are the one-month pass reminder and
	// expiry emails, each with a link to buy the next month.
	PassEndingSoon string
	PassEnded      string
	// ATSApplicationUpdated must match the ATS app's
	// MESSAGE_TEMPLATE_ATS_APPLICATION_UPDATED.
	ATSApplicationUpdated string
	// ATSWorkspaceInvite must match MESSAGE_TEMPLATE_ATS_WORKSPACE_INVITE.
	ATSWorkspaceInvite string
	// ATSInterviewProposed must match MESSAGE_TEMPLATE_ATS_INTERVIEW_PROPOSED.
	ATSInterviewProposed string
	// ATSApplicantNew must match MESSAGE_TEMPLATE_ATS_APPLICANT_NEW.
	ATSApplicantNew string
	// PostIntakeLink / PostIntakeHelp / PostIntakePay are the replies to a
	// job post sent by WhatsApp or SMS; they must match the ATS app's
	// MESSAGE_TEMPLATE_POST_INTAKE_LINK / _HELP / _PAY.
	PostIntakeLink string
	PostIntakeHelp string
	PostIntakePay  string
	// PostExpiring must match the ATS app's MESSAGE_TEMPLATE_POST_EXPIRING.
	PostExpiring string
	// WhatsAppFreeTeaser is the Meta template the free teaser (MatchesFree)
	// is sent as on WhatsApp once the owner has it approved
	// (MetaTemplateFreeTeaser). Empty keeps the approved MetaTemplateMatches,
	// so WhatsApp delivery never asks Meta for an unapproved template.
	WhatsAppFreeTeaser string
	// RenewalDue is the "renewal due, pay now" notice of a monthly
	// subscription whose renewal could not be charged automatically.
	RenewalDue string
	// ReminderDue is the follow-up reminder, InterviewReminder the
	// InterviewInvite is the connected-email interview notice,
	// JobClosed the tracked-job closure notice,
	// DeadlineReminder the external-application deadline reminder and
	// HearBackPrompt the one-time "did you hear back?" prompt.
	ReminderDue       string
	InterviewReminder string
	InterviewInvite   string
	JobClosed         string
	DeadlineReminder  string
	HearBackPrompt    string

	// WhatsApp* name the Meta template each notification is sent as on
	// WhatsApp, once the owner has it approved and sets its
	// WHATSAPP_TEMPLATE_* variable (MetaTemplate* are the names submitted).
	// Empty (the default) names no template: see whatsAppTemplate.
	WhatsAppRenewalDue        string
	WhatsAppPassEnding        string
	WhatsAppPassEnded         string
	WhatsAppATSReport         string
	WhatsAppCVUpdate          string
	WhatsAppInterviewInvite   string
	WhatsAppInterviewBooked   string
	WhatsAppApplicationUpdate string
	// WhatsAppPostLive / WhatsAppPostNotApproved: the poster's notice that
	// a held free post was released / rejected by a moderator.
	WhatsAppPostLive        string
	WhatsAppPostNotApproved string
	// WhatsAppNewJobs is used only while WeeklyJobsDigestEnabled.
	WhatsAppNewJobs         string
	WeeklyJobsDigestEnabled bool
}

// RenewalDueTemplate returns the subscription "renewal due" template.
func (t Templates) RenewalDueTemplate() string {
	return OrDefault(t.RenewalDue, DefaultTemplateRenewalDue)
}

// ReminderDueTemplate returns the follow-up reminder template.
func (t Templates) ReminderDueTemplate() string {
	return OrDefault(t.ReminderDue, DefaultTemplateReminderDue)
}

// InterviewReminderTemplate returns the pre-interview reminder template.
func (t Templates) InterviewReminderTemplate() string {
	return OrDefault(t.InterviewReminder, DefaultTemplateInterviewReminder)
}

// InterviewInviteTemplate returns the connected-email interview invitation
// notice template.
func (t Templates) InterviewInviteTemplate() string {
	return OrDefault(t.InterviewInvite, DefaultTemplateInterviewInvite)
}

// JobClosedTemplate returns the tracked-job closure template.
func (t Templates) JobClosedTemplate() string {
	return OrDefault(t.JobClosed, DefaultTemplateJobClosed)
}

// DeadlineReminderTemplate returns the external-application deadline reminder.
func (t Templates) DeadlineReminderTemplate() string {
	return OrDefault(t.DeadlineReminder, DefaultTemplateDeadlineReminder)
}

// HearBackPromptTemplate returns the one-time "did you hear back?" prompt.
func (t Templates) HearBackPromptTemplate() string {
	return OrDefault(t.HearBackPrompt, DefaultTemplateHearBackPrompt)
}

// Ready returns the matches-ready template (every-match alert).
func (t Templates) Ready() string {
	return OrDefault(t.MatchesReady, DefaultTemplateMatchesReady)
}

// Free returns the free-tier match alert template (unlocked matches plus a
// teaser for the locked ones).
func (t Templates) Free() string {
	return OrDefault(t.MatchesFree, DefaultTemplateMatchesFree)
}

// Digest returns the paid-subscriber match digest template.
func (t Templates) Digest() string {
	return OrDefault(t.MatchesDigest, DefaultTemplateMatchesDigest)
}

// WeeklyJobs returns the unpaid re-engagement digest template.
func (t Templates) WeeklyJobs() string {
	return OrDefault(t.WeeklyJobsDigest, DefaultTemplateWeeklyJobsDigest)
}

// CVStale returns the CV refresh nudge template.
func (t Templates) CVStale() string {
	return OrDefault(t.CVStaleNudge, DefaultTemplateCVStaleNudge)
}

// ATSReportEmail returns the paid CV ATS report email template.
func (t Templates) ATSReportEmail() string {
	return OrDefault(t.ATSReport, DefaultTemplateATSReport)
}

// ATSInterviewScheduledTemplate returns the ATS interview-booked template.
func (t Templates) ATSInterviewScheduledTemplate() string {
	return OrDefault(t.ATSInterviewScheduled, DefaultTemplateATSInterviewScheduled)
}

// PassEndingSoonTemplate returns the "your pass ends in 3 days" template.
func (t Templates) PassEndingSoonTemplate() string {
	return OrDefault(t.PassEndingSoon, DefaultTemplatePassEndingSoon)
}

// PassEndedTemplate returns the "your pass has ended" template.
func (t Templates) PassEndedTemplate() string {
	return OrDefault(t.PassEnded, DefaultTemplatePassEnded)
}

// ATSApplicationUpdatedTemplate returns the ATS application-status template.
func (t Templates) ATSApplicationUpdatedTemplate() string {
	return OrDefault(t.ATSApplicationUpdated, DefaultTemplateATSApplicationUpdated)
}

// ATSInterviewProposedTemplate returns the "pick an interview time" template.
func (t Templates) ATSInterviewProposedTemplate() string {
	return OrDefault(t.ATSInterviewProposed, DefaultTemplateATSInterviewProposed)
}

// ATSWorkspaceInviteTemplate returns the Hire workspace invitation template.
func (t Templates) ATSWorkspaceInviteTemplate() string {
	return OrDefault(t.ATSWorkspaceInvite, DefaultTemplateATSWorkspaceInvite)
}

// ATSApplicantNewTemplate returns the "new applicant" template (to a free
// post's poster).
func (t Templates) ATSApplicantNewTemplate() string {
	return OrDefault(t.ATSApplicantNew, DefaultTemplateATSApplicantNew)
}
