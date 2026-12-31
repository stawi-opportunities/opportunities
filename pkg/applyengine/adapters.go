package applyengine

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// InternalApplyRequest is what the Stawi CV internal adapter sends through
// the existing Stawi Hire apply contract. The submitter implementation is
// responsible for calling ApplyToJob and linking the candidate application.
type InternalApplyRequest struct {
	CandidateID    string
	OpportunityID  string
	JobID          string
	Title          string
	Employer       string
	CoverNote      string
	Consent        bool
	IdempotencyKey string
}

// InternalApplyResult reports the linked employer application.
type InternalApplyResult struct {
	ApplicationID string
	Created       bool
	Status        string
	Stage         string
}

// InternalSubmitter is implemented where the existing Stawi Hire/ATS apply
// contract and candidate tracker live. The adapter never invents success when
// it is nil or errors.
type InternalSubmitter interface {
	ApplyInternal(ctx context.Context, req InternalApplyRequest) (InternalApplyResult, error)
}

// InternalAdapter handles jobs published on Stawi CV (Stawi Hire jobs and
// free posts), delegating submission to the existing apply contract.
type InternalAdapter struct {
	Submitter InternalSubmitter
}

func (a *InternalAdapter) matches(opp Opportunity) bool {
	ch := strings.ToLower(strings.TrimSpace(opp.ApplyChannel))
	if ch == "stawi_hire" || ch == "stawi_post" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(opp.Source), "stawi_hire") ||
		strings.HasPrefix(opp.ID, "stawi_hire:")
}

func (a *InternalAdapter) Capabilities(Opportunity) Capabilities {
	canSubmit := a != nil && a.Submitter != nil
	modes := []Mode{ModeAssistedPrepare}
	if canSubmit {
		modes = []Mode{ModeAutoSubmit}
	}
	return Capabilities{
		Key: "stawi_cv", Kind: TargetStawiCV, Modes: modes,
		SupportsServerSubmit: canSubmit, RequiresConsent: true, RequiresConfirmation: true,
	}
}

func (a *InternalAdapter) Matches(opp Opportunity) bool { return a.matches(opp) }

func (a *InternalAdapter) Plan(_ context.Context, req PlanRequest) (Plan, error) {
	caps := a.Capabilities(req.Opportunity)
	mode := ModeAssistedPrepare
	warnings := []string{}
	if caps.SupportsServerSubmit {
		mode = ModeAutoSubmit
	} else {
		warnings = append(warnings, "Instant submission through Stawi CV is unavailable right now; use the Stawi CV application form.")
	}
	if strings.TrimSpace(req.Opportunity.JobID()) == "" {
		warnings = append(warnings, "This job has no employer job reference yet.")
	}
	return basePlan(req, caps, mode, TargetStawiCV,
		[]string{"Explicit consent to share your profile and application with the employer", "Optional cover note"},
		[]string{"Stawi CV profile (experience, skills, education)"},
		warnings), nil
}

func (a *InternalAdapter) Submit(ctx context.Context, req SubmitRequest) (AdapterResult, error) {
	if a == nil || a.Submitter == nil {
		return AdapterResult{}, ErrNotConfigured
	}
	if req.Target.Closed {
		return AdapterResult{}, ErrJobClosed
	}
	if req.Target.JobID == "" {
		return AdapterResult{}, fmt.Errorf("%w: job reference missing", ErrInvalidInput)
	}
	res, err := a.Submitter.ApplyInternal(ctx, InternalApplyRequest{
		CandidateID: req.CandidateID, OpportunityID: req.Target.OpportunityID,
		JobID: req.Target.JobID, Title: req.Target.Title, Employer: req.Target.Employer,
		CoverNote: strings.TrimSpace(req.CoverNote), Consent: req.Consent,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		return AdapterResult{}, err
	}
	status := StatusSubmitted
	if !res.Created {
		status = StatusAlreadyApplied
	}
	return AdapterResult{
		Status: status, Submitted: true, ApplicationID: res.ApplicationID,
		Created: res.Created, Mode: ModeAutoSubmit,
		Message: map[bool]string{true: "Application submitted.", false: "You already have an active application for this job."}[res.Created],
		Pack:    buildPack(req.Candidate),
		Detail: map[string]any{"application_id": res.ApplicationID, "created": res.Created,
			"employer_status": res.Status, "employer_stage": res.Stage},
	}, nil
}

func (a *InternalAdapter) Status(_ context.Context, req StatusRequest) (SubmissionStatus, error) {
	if a == nil || a.Submitter == nil {
		return SubmissionStatus{Status: StatusUnsupported, Message: "submission unavailable"}, nil
	}
	return SubmissionStatus{Status: StatusSubmitted, ApplicationID: req.ApplicationID,
		Message: "Stawi CV records the employer-side application status on your tracker."}, nil
}

// ExternalAdapter is the honest generic fallback for external jobs: it
// prepares the candidate pack and official application link, and never
// claims to submit server-side.
type ExternalAdapter struct{}

func (ExternalAdapter) Capabilities(Opportunity) Capabilities {
	return Capabilities{
		Key: "external", Kind: TargetExternal,
		Modes: []Mode{ModeExternalDeeplink}, SupportsServerSubmit: false,
		RequiresConsent: true, RequiresConfirmation: true,
	}
}

func (ExternalAdapter) Matches(Opportunity) bool { return true }

func (ExternalAdapter) Plan(_ context.Context, req PlanRequest) (Plan, error) {
	caps := (ExternalAdapter{}).Capabilities(req.Opportunity)
	warnings := []string{
		"This is an external job. Stawi CV prepares your pack and opens the employer's application page; it does not submit the application for you.",
	}
	mode := ModeExternalDeeplink
	reqInfo := []string{"Explicit confirmation before leaving Stawi CV"}
	reqDocs := []string{"CV/profile pack"}
	if !validHTTPURL(req.Opportunity.ApplyURL) {
		reqInfo = []string{}
		reqDocs = []string{}
		warnings = []string{"This listing does not publish a valid application link; apply through the source below if you can find the employer's official page."}
		p := basePlan(req, caps, ModeUnsupported, TargetExternal, reqInfo, reqDocs, warnings)
		p.Eligible = false
		p.BlockedReason = "no_apply_url"
		p.ApplyURL = ""
		return p, nil
	}
	return basePlan(req, caps, mode, TargetExternal, reqInfo, reqDocs, warnings), nil
}

func (a ExternalAdapter) Submit(_ context.Context, req SubmitRequest) (AdapterResult, error) {
	if !validHTTPURL(req.Opportunity.ApplyURL) {
		return AdapterResult{}, ErrUnsupported
	}
	if req.Target.Closed {
		return AdapterResult{}, ErrJobClosed
	}
	return AdapterResult{
		Status: StatusExternalDeeplink, Submitted: false, Created: false,
		ApplyURL: req.Opportunity.ApplyURL, Mode: ModeExternalDeeplink,
		Message:  "Your pack is ready. Open the employer page to apply; Stawi CV did not submit anything.",
		Pack:     buildPack(req.Candidate),
		Warnings: []string{"Do not reuse a third-party ATS password; Stawi CV never asks for or stores one."},
		Detail:   map[string]any{"apply_url": req.Opportunity.ApplyURL, "submitted": false},
	}, nil
}

func (ExternalAdapter) Status(_ context.Context, _ StatusRequest) (SubmissionStatus, error) {
	return SubmissionStatus{Status: StatusExternalDeeplink, Message: "External application prepared; not submitted by Stawi CV."}, nil
}

// ATSAdapter prepares a grounded pack and link for a detected ATS platform.
// It intentionally does not submit server-side (no credentials stored and no
// browser automation/scraping); submit returns an honest assisted result.
type ATSAdapter struct {
	Platform string
}

// atsPlatform detects the common hosted ATS hosts without importing the
// destination package (which integration tests import via testhelpers).
var atsHostPlatforms = map[string]string{
	"greenhouse.io": "greenhouse", "lever.co": "lever", "workable.com": "workable",
	"smartrecruiters.com": "smartrecruiters", "ashbyhq.com": "ashby",
	"myworkdayjobs.com": "workday", "bamboohr.com": "bamboohr",
	"recruitee.com": "recruitee", "personio.de": "personio", "personio.com": "personio",
}

func atsPlatform(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for suffix, platform := range atsHostPlatforms {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return platform
		}
	}
	return ""
}

func (a ATSAdapter) platform() string { return strings.ToLower(strings.TrimSpace(a.Platform)) }

func (a ATSAdapter) Capabilities(Opportunity) Capabilities {
	return Capabilities{
		Key: a.platform(), Kind: TargetATS, Modes: []Mode{ModeAssistedPrepare},
		SupportsServerSubmit: false, RequiresConsent: true, RequiresConfirmation: true,
	}
}

func (a ATSAdapter) Matches(opp Opportunity) bool {
	p := a.platform()
	if p == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(opp.ATSPlatform), p) {
		return true
	}
	if atsPlatform(opp.ApplyURL) == p {
		return true
	}
	// Destination enrichment stores a method like "ats:greenhouse".
	for _, key := range []string{"destination_method", "apply_method", "extraction_method"} {
		if v, ok := opp.Attributes[key].(string); ok && strings.EqualFold(v, "ats:"+p) {
			return true
		}
	}
	return strings.EqualFold(opp.Source, "ats:"+p)
}

func (a ATSAdapter) Plan(_ context.Context, req PlanRequest) (Plan, error) {
	caps := a.Capabilities(req.Opportunity)
	warnings := []string{
		fmt.Sprintf("This employer uses %s. Stawi CV prepares your pack and official application link; it does not submit on the ATS.", a.platform()),
		"Stawi CV never stores third-party ATS passwords and does not use browser automation or scraping.",
	}
	if !validHTTPURL(req.Opportunity.ApplyURL) {
		p := basePlan(req, caps, ModeUnsupported, TargetATS, []string{}, []string{}, warnings)
		p.Eligible = false
		p.BlockedReason = "no_apply_url"
		p.ApplyURL = ""
		return p, nil
	}
	return basePlan(req, caps, ModeAssistedPrepare, TargetATS,
		[]string{"Explicit confirmation before leaving Stawi CV"},
		[]string{"CV/profile pack and any documents the employer requests"}, warnings), nil
}

func (a ATSAdapter) Submit(_ context.Context, req SubmitRequest) (AdapterResult, error) {
	if !validHTTPURL(req.Opportunity.ApplyURL) {
		return AdapterResult{}, ErrUnsupported
	}
	if req.Target.Closed {
		return AdapterResult{}, ErrJobClosed
	}
	return AdapterResult{
		Status: StatusPrepared, Submitted: false, Created: false,
		ApplyURL: req.Opportunity.ApplyURL, Mode: ModeAssistedPrepare,
		Message:  fmt.Sprintf("Your pack is ready. Complete the application on the employer's %s page; Stawi CV did not submit anything.", a.platform()),
		Pack:     buildPack(req.Candidate),
		Warnings: []string{"Stawi CV never stores third-party ATS passwords or auto-submits external applications."},
		Detail:   map[string]any{"apply_url": req.Opportunity.ApplyURL, "platform": a.platform(), "submitted": false},
	}, nil
}

func (a ATSAdapter) Status(_ context.Context, _ StatusRequest) (SubmissionStatus, error) {
	return SubmissionStatus{Status: StatusPrepared, Message: "Assisted preparation only; not submitted by Stawi CV."}, nil
}
