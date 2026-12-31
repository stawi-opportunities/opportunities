package applyengine

import (
	"sort"
	"strings"
)

func buildPack(c CandidateInfo) *CandidatePack {
	skills := dedupeStrings(append(append(append([]string{}, c.Skills...), c.StrongSkills...), c.Languages...))
	headline := strings.TrimSpace(c.CurrentTitle)
	if headline == "" {
		headline = strings.TrimSpace(c.TargetJobTitle)
	}
	p := &CandidatePack{
		Name: strings.TrimSpace(c.Name), Headline: headline, Summary: strings.TrimSpace(c.Summary),
		Skills: skills, Education: strings.TrimSpace(c.Education),
		Certifications: strings.TrimSpace(c.Certifications), Languages: dedupeStrings(c.Languages),
	}
	if p.Name == "" && p.Headline == "" && p.Summary == "" && len(p.Skills) == 0 &&
		p.Education == "" && p.Certifications == "" {
		return nil
	}
	return p
}

func missingCandidateItems(c CandidateInfo) []string {
	var missing []string
	if strings.TrimSpace(c.Name) == "" {
		missing = append(missing, "Your name")
	}
	if strings.TrimSpace(c.CurrentTitle) == "" && strings.TrimSpace(c.TargetJobTitle) == "" {
		missing = append(missing, "Current or target job title")
	}
	if strings.TrimSpace(c.Summary) == "" && len(c.Skills) == 0 && len(c.StrongSkills) == 0 {
		missing = append(missing, "CV summary or skills")
	}
	return missing
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func basePlan(req PlanRequest, caps Capabilities, mode Mode, kind TargetKind, reqInfo, reqDocs, warnings []string) Plan {
	p := Plan{
		OpportunityID: req.Opportunity.ID, JobID: req.Target.JobID,
		JobTitle: req.Opportunity.Title, Employer: req.Opportunity.Employer,
		Source: req.Opportunity.Source, TargetKind: kind, AdapterKey: caps.Key,
		Mode: mode, Eligible: true, ApplyURL: req.Opportunity.ApplyURL,
		Instructions: strings.TrimSpace(req.Opportunity.HowToApply),
		RequiredInfo: reqInfo, RequiredDocuments: reqDocs,
		Missing: missingCandidateItems(req.Candidate), Warnings: warnings,
		ConsentRequired: caps.RequiresConsent, ConfirmationRequired: caps.RequiresConfirmation,
		ConsentVersion: ConsentVersion, Capabilities: caps, Pack: buildPack(req.Candidate),
		OptedIn: req.Preferences.Enabled, ConsentRecorded: req.Preferences.ConsentAt != nil,
	}
	if p.RequiredInfo == nil {
		p.RequiredInfo = []string{}
	}
	if p.RequiredDocuments == nil {
		p.RequiredDocuments = []string{}
	}
	if p.Missing == nil {
		p.Missing = []string{}
	}
	if p.Warnings == nil {
		p.Warnings = []string{}
	}
	if req.Target.Closed {
		p.Eligible = false
		p.BlockedReason = req.Target.ClosedReason
		if p.BlockedReason == "" {
			p.BlockedReason = "job_closed"
		}
		p.Mode = ModeUnsupported
		p.Warnings = append(p.Warnings, "This job is closed and no longer accepts applications.")
	}
	return p
}
