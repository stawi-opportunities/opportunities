package applyengine

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// PackFact is one grounded field used in a prepared pack, with the source it
// came from. Facts are copied verbatim from the candidate's stored profile/CV
// or the job snapshot; nothing is inferred or invented.
type PackFact struct {
	Label  string `json:"label"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// PreparedPack is the explicit, non-submitting candidate pack for an external
// application: grounded facts, checklist, gaps and copyable text.
type PreparedPack struct {
	OpportunityID string         `json:"opportunity_id"`
	JobID         string         `json:"job_id,omitempty"`
	JobTitle      string         `json:"job_title"`
	Employer      string         `json:"employer,omitempty"`
	Source        string         `json:"source,omitempty"`
	TargetKind    TargetKind     `json:"target_kind"`
	AdapterKey    string         `json:"adapter_key"`
	Mode          Mode           `json:"mode"`
	Eligible      bool           `json:"eligible"`
	BlockedReason string         `json:"blocked_reason,omitempty"`
	ApplyURL      string         `json:"apply_url,omitempty"`
	Deadline      *time.Time     `json:"deadline,omitempty"`
	Instructions  string         `json:"instructions,omitempty"`
	Facts         []PackFact     `json:"facts"`
	Checklist     []string       `json:"checklist"`
	RequiredInfo  []string       `json:"required_info"`
	Documents     []string       `json:"required_documents"`
	Missing       []string       `json:"missing"`
	Warnings      []string       `json:"warnings"`
	Candidate     *CandidatePack `json:"candidate_pack,omitempty"`
	Text          string         `json:"text"`
	Notice        string         `json:"notice"`
	GeneratedAt   time.Time      `json:"generated_at"`
}

// PreparePack is the explicit candidate action to build an external
// application pack. It uses the same consent-conscious Plan preview as
// submit, never submits, and never invents candidate facts. It is intended
// for assisted external applications, not server-side auto-submit targets.
func (s *Service) PreparePack(ctx context.Context, in PlanInput) (PreparedPack, error) {
	plan, err := s.Plan(ctx, in)
	if err != nil {
		return PreparedPack{}, err
	}
	if plan.Mode == ModeAutoSubmit {
		return PreparedPack{}, fmt.Errorf("%w: use the Stawi CV application flow for this job", ErrUnsupported)
	}
	return BuildPreparedPack(plan, in.Opportunity, s.now()), nil
}

// BuildPreparedPack renders a grounded pack from an already computed plan.
// Every fact comes from the plan's CandidatePack or the job snapshot, and the
// copyable text repeats only those facts plus clearly marked gaps.
func BuildPreparedPack(plan Plan, opp Opportunity, now time.Time) PreparedPack {
	facts := make([]PackFact, 0, 12)
	addFact := func(label, value, source string) {
		if v := strings.TrimSpace(value); v != "" {
			facts = append(facts, PackFact{Label: label, Value: v, Source: source})
		}
	}
	// Job facts from the real listing/application snapshot.
	addFact("Role", opp.Title, "job_listing")
	addFact("Employer", opp.Employer, "job_listing")
	if opp.ApplyURL != "" {
		addFact("Official application link", opp.ApplyURL, "job_listing")
	}
	addFact("How to apply", opp.HowToApply, "job_listing")
	if opp.Deadline != nil && !opp.Deadline.IsZero() {
		addFact("Application deadline", opp.Deadline.UTC().Format("Mon, 2 Jan 2006 15:04 UTC"), "job_listing")
	}

	// Candidate facts from stored profile/CV only.
	var pack *CandidatePack
	if plan.Pack != nil {
		pack = plan.Pack
		addFact("Name", plan.Pack.Name, "profile")
		addFact("Headline", plan.Pack.Headline, "profile")
		addFact("Summary", plan.Pack.Summary, "profile")
		if len(plan.Pack.Skills) > 0 {
			addFact("Skills", strings.Join(plan.Pack.Skills, ", "), "profile")
		}
		addFact("Education", plan.Pack.Education, "profile")
		addFact("Certifications", plan.Pack.Certifications, "profile")
		if len(plan.Pack.Languages) > 0 {
			addFact("Languages", strings.Join(plan.Pack.Languages, ", "), "profile")
		}
	}

	checklist := make([]string, 0, len(plan.RequiredDocuments)+len(plan.RequiredInfo)+len(plan.Missing)+3)
	for _, doc := range plan.RequiredDocuments {
		checklist = append(checklist, "Prepare: "+strings.TrimSpace(doc))
	}
	for _, info := range plan.RequiredInfo {
		checklist = append(checklist, "Review: "+strings.TrimSpace(info))
	}
	for _, gap := range plan.Missing {
		checklist = append(checklist, "Add from your profile: "+strings.TrimSpace(gap))
	}
	if validHTTPURL(opp.ApplyURL) {
		checklist = append(checklist, "Open the employer's official application page and submit the application yourself")
	} else {
		checklist = append(checklist, "Find the employer's official application page before sending anything")
	}
	checklist = append(checklist, "After you send it, confirm in your tracker that you submitted the application")
	checklist = dedupeOrdered(checklist)

	notice := "Stawi CV prepared this pack from your stored profile/CV and this job's details. It has not submitted anything; complete and send the application yourself on the employer's site."
	out := PreparedPack{
		OpportunityID: plan.OpportunityID, JobID: plan.JobID,
		JobTitle: plan.JobTitle, Employer: plan.Employer, Source: plan.Source,
		TargetKind: plan.TargetKind, AdapterKey: plan.AdapterKey, Mode: plan.Mode,
		Eligible: plan.Eligible, BlockedReason: plan.BlockedReason,
		ApplyURL: plan.ApplyURL, Deadline: opp.Deadline,
		Instructions: plan.Instructions,
		Facts:        facts, Checklist: checklist,
		RequiredInfo: nonNil(plan.RequiredInfo), Documents: nonNil(plan.RequiredDocuments),
		Missing: nonNil(plan.Missing), Warnings: nonNil(plan.Warnings),
		Candidate: pack, Notice: notice, GeneratedAt: now.UTC(),
	}
	out.Text = renderPreparedPackText(out)
	return out
}

func renderPreparedPackText(p PreparedPack) string {
	var b strings.Builder
	b.WriteString("Application pack\n")
	if p.JobTitle != "" {
		fmt.Fprintf(&b, "Role: %s\n", p.JobTitle)
	}
	if p.Employer != "" {
		fmt.Fprintf(&b, "Employer: %s\n", p.Employer)
	}
	if p.Deadline != nil && !p.Deadline.IsZero() {
		fmt.Fprintf(&b, "Deadline: %s\n", p.Deadline.UTC().Format("Mon, 2 Jan 2006 15:04 UTC"))
	}
	if p.ApplyURL != "" {
		fmt.Fprintf(&b, "Official application link: %s\n", p.ApplyURL)
	}
	if p.Instructions != "" {
		fmt.Fprintf(&b, "How to apply: %s\n", p.Instructions)
	}
	b.WriteString("\nYour profile pack\n")
	wroteProfile := false
	for _, f := range p.Facts {
		if f.Source != "profile" {
			continue
		}
		fmt.Fprintf(&b, "%s: %s\n", f.Label, f.Value)
		wroteProfile = true
	}
	if !wroteProfile {
		b.WriteString("No profile or CV facts are stored yet; add them before applying.\n")
	}
	b.WriteString("\nChecklist\n")
	for _, item := range p.Checklist {
		fmt.Fprintf(&b, "- [ ] %s\n", item)
	}
	if len(p.Missing) > 0 {
		b.WriteString("\nNot in your record yet\n")
		for _, item := range p.Missing {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	if len(p.Warnings) > 0 {
		b.WriteString("\nNotes\n")
		for _, item := range p.Warnings {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	fmt.Fprintf(&b, "\n%s\n", p.Notice)
	return b.String()
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func dedupeOrdered(in []string) []string {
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
	return out
}
