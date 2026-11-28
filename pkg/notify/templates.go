package notify

// Templates holds config-driven service-notification template names.
// Same idea as profile's MessageTemplateContactVerification env field.
type Templates struct {
	MatchesReady     string
	MatchesDigest    string
	WeeklyJobsDigest string
	CVStaleNudge     string
	ATSReport        string
	// ATSInterviewScheduled must match the ATS app's
	// MESSAGE_TEMPLATE_ATS_INTERVIEW_SCHEDULED.
	ATSInterviewScheduled string
}

// Ready returns the matches-ready template (every-match alert).
func (t Templates) Ready() string {
	return OrDefault(t.MatchesReady, DefaultTemplateMatchesReady)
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
