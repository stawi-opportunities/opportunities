package applications

import (
	"strings"
	"testing"
	"time"
)

func TestGenerateFollowupDraft_GroundedInApplicationFacts(t *testing.T) {
	applied := time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)
	d := GenerateFollowupDraft(FollowupInput{
		JobTitle: "Operations Supervisor", Employer: "Acme Logistics",
		AppliedAt: &applied, JobSource: "LinkedIn", Stage: "applied",
	})
	if d.Subject != "Follow-up on my Operations Supervisor application at Acme Logistics" {
		t.Fatalf("subject = %q", d.Subject)
	}
	for _, want := range []string{
		"Operations Supervisor", "Acme Logistics", "21 December 2026", "Hello Acme Logistics hiring team",
	} {
		if !strings.Contains(d.Body, want) {
			t.Errorf("body missing %q:\n%s", want, d.Body)
		}
	}
	if len(d.Facts) < 3 {
		t.Fatalf("facts = %v", d.Facts)
	}
	if len(d.Missing) == 0 || !strings.Contains(strings.Join(d.Missing, " "), "recruiter") {
		t.Fatalf("missing should state recruiter name absent: %v", d.Missing)
	}
	// Never invent a named recruiter or a date that was not stored.
	for _, bad := range []string{"Dear John", "Hiring Manager Jane", "last week"} {
		if strings.Contains(d.Body, bad) {
			t.Errorf("body invented %q:\n%s", bad, d.Body)
		}
	}
}

func TestGenerateFollowupDraft_HonestAboutMissingFacts(t *testing.T) {
	d := GenerateFollowupDraft(FollowupInput{JobTitle: "Driver"})
	if strings.Contains(d.Subject, " at ") {
		t.Fatalf("subject invented employer: %q", d.Subject)
	}
	if strings.Contains(d.Body, " submitted on ") {
		t.Fatalf("body invented application date:\n%s", d.Body)
	}
	joinedMissing := strings.Join(d.Missing, "\n")
	for _, want := range []string{"Employer name is not recorded", "Application date is not recorded"} {
		if !strings.Contains(joinedMissing, want) {
			t.Errorf("missing = %v, want %q", d.Missing, want)
		}
	}
	if !strings.Contains(d.Body, "the Driver role") || !strings.Contains(d.Body, "[Your name]") {
		t.Fatalf("body = %s", d.Body)
	}
	empty := GenerateFollowupDraft(FollowupInput{})
	if !strings.Contains(empty.Body, "the role") || !strings.Contains(strings.Join(empty.Missing, " "), "Job title is not recorded") {
		t.Fatalf("empty input draft = %+v", empty)
	}
}

func TestGenerateFollowupDraft_IncludesCandidateContextOnlyVerbatim(t *testing.T) {
	d := GenerateFollowupDraft(FollowupInput{
		JobTitle: "Nurse", Employer: "Afya", Context: "I spoke with the matron on 12 December.",
	})
	if !strings.Contains(d.Body, "I spoke with the matron on 12 December.") {
		t.Fatalf("context not included: %s", d.Body)
	}
	if !strings.Contains(strings.Join(d.Facts, "\n"), "I spoke with the matron on 12 December.") {
		t.Fatalf("context not in facts: %v", d.Facts)
	}
}
