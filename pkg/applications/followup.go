package applications

import (
	"fmt"
	"strings"
	"time"
)

// FollowupInput is the real application data a follow-up draft may use.
// Generation never looks beyond these fields, so every fact in the draft is
// traceable to the candidate's own application record or the candidate's
// optional note.
type FollowupInput struct {
	JobTitle  string
	Employer  string
	AppliedAt *time.Time
	JobSource string
	Stage     string
	// Context is optional text the candidate supplied for this draft.
	Context string
}

// FollowupDraft is a short, polite, grounded follow-up message plus the
// provenance of what was used and what was missing.
type FollowupDraft struct {
	Subject    string   `json:"subject"`
	Body       string   `json:"body"`
	Facts      []string `json:"facts"`
	Missing    []string `json:"missing"`
	Provenance string   `json:"provenance,omitempty"`
	Model      string   `json:"model,omitempty"`
}

// GenerateFollowupDraft builds a short follow-up message from the real
// role, employer, application date and optional candidate context. It never
// invents a contact name, date or employer detail: missing facts are left out
// of the message and named in Missing instead.
func GenerateFollowupDraft(in FollowupInput) FollowupDraft {
	title := strings.TrimSpace(in.JobTitle)
	employer := strings.TrimSpace(in.Employer)
	context := strings.TrimSpace(in.Context)

	out := FollowupDraft{Facts: []string{}, Missing: []string{}}

	if title != "" {
		out.Facts = append(out.Facts, "Role: "+title+" (from your application record)")
	} else {
		out.Missing = append(out.Missing, "Job title is not recorded; the draft refers to the role without naming it.")
	}
	if employer != "" {
		out.Facts = append(out.Facts, "Employer: "+employer+" (from your application record)")
	} else {
		out.Missing = append(out.Missing, "Employer name is not recorded; the draft does not name the employer.")
	}
	var appliedLine string
	if in.AppliedAt != nil && !in.AppliedAt.IsZero() {
		date := in.AppliedAt.UTC().Format("2 January 2006")
		appliedLine = date
		out.Facts = append(out.Facts, "Application date: "+date+" (from your application record)")
	} else {
		out.Missing = append(out.Missing, "Application date is not recorded; the draft does not state a date.")
	}
	if src := strings.TrimSpace(in.JobSource); src != "" {
		out.Facts = append(out.Facts, "Where you found it: "+src+" (from your application record)")
	}
	if context != "" {
		out.Facts = append(out.Facts, "Extra context you provided: "+context)
	}
	out.Missing = append(out.Missing,
		"A recruiter or hiring manager name is not in your application record; the draft uses a generic greeting.",
		"Your name and contact details are not added automatically; add your signature before sending.",
	)

	subject := "Follow-up on my application"
	if title != "" {
		subject = "Follow-up on my " + title + " application"
	}
	if employer != "" {
		subject += " at " + employer
	}
	out.Subject = subject

	var b strings.Builder
	if employer != "" {
		fmt.Fprintf(&b, "Hello %s hiring team,\n\n", employer)
	} else {
		b.WriteString("Hello,\n\n")
	}

	rolePhrase := "the role"
	if title != "" {
		rolePhrase = "the " + title + " role"
	}
	if employer != "" && appliedLine != "" {
		fmt.Fprintf(&b, "I am following up on my application for %s at %s, which I submitted on %s.\n", rolePhrase, employer, appliedLine)
	} else if employer != "" {
		fmt.Fprintf(&b, "I am following up on my application for %s at %s.\n", rolePhrase, employer)
	} else if appliedLine != "" {
		fmt.Fprintf(&b, "I am following up on my application for %s, which I submitted on %s.\n", rolePhrase, appliedLine)
	} else {
		fmt.Fprintf(&b, "I am following up on my application for %s.\n", rolePhrase)
	}

	if context != "" {
		fmt.Fprintf(&b, "\n%s\n", context)
	}

	b.WriteString("\nI remain very interested in the opportunity and would be glad to provide any further information you need. Thank you for your time and consideration.\n\nKind regards,\n[Your name]")
	out.Body = b.String()
	return out
}
