package applications

import (
	"strings"
	"testing"
	"time"
)

func TestGenerateInterviewBrief_GroundedFactsAndGaps(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	job := &JobContext{
		Title: "Data Analyst", Employer: "Acme Ltd", URL: "https://acme.example/jobs/1",
		Description: `<p>We need a Data Analyst with Python and SQL. Build dashboards and report insights to the team. Python is used daily.</p>`,
		City:        "Nairobi", Country: "Kenya", Remote: false, EmploymentType: "full_time",
		Seniority: "mid", Currency: "KES", PostedAt: &now,
	}
	cand := &CandidateContext{
		Name: "Amina", CurrentTitle: "Junior Analyst", YearsExperience: 3,
		Skills: []string{"Python", "SQL"}, StrongSkills: []string{"Python"},
		WorkHistory: []CandidateWorkEntry{{Title: "Junior Analyst", Company: "Beta Co", Summary: "Built weekly reports for the operations team"}},
	}
	scheduled := time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC)
	iv := &InterviewContext{InterviewID: "iv1", StageType: "technical", ScheduledAt: &scheduled,
		Timezone: "Africa/Nairobi", Location: "Nairobi office", MeetingLink: "https://meet.example/abc"}

	b := GenerateInterviewBrief(InterviewBriefInput{Application: Application{JobTitle: "Data Analyst", EmployerName: "Acme Ltd"}, Job: job, Candidate: cand, Interview: iv, Now: now})

	// Facts carry sources and no inferred company details.
	factLabels := map[string]string{}
	for _, f := range b.Facts {
		factLabels[f.Label] = f.Source
	}
	if factLabels["Role"] != "job_posting" || factLabels["Employer"] != "job_posting" || factLabels["Your current title"] != "candidate_profile" {
		t.Fatalf("facts = %+v", b.Facts)
	}
	if !strings.Contains(b.CompanyContextNote, "No external company website") {
		t.Fatalf("company context note = %q", b.CompanyContextNote)
	}
	if len(b.Inferences) == 0 || !strings.Contains(strings.ToLower(b.Inferences[0].Label), "inference") {
		t.Fatalf("inferences should be labelled: %+v", b.Inferences)
	}
	if len(b.LikelyQuestions) < 5 || len(b.LikelyQuestions) > 10 {
		t.Fatalf("likely questions count = %d", len(b.LikelyQuestions))
	}

	var pythonQ, missingTermQ *BriefQuestion
	for i := range b.LikelyQuestions {
		q := &b.LikelyQuestions[i]
		if strings.Contains(q.Question, "Python") {
			pythonQ = q
		}
		if strings.Contains(q.Question, "dashboards") {
			missingTermQ = q
		}
	}
	if pythonQ == nil {
		t.Fatalf("no Python question in %+v", b.LikelyQuestions)
	}
	if !strings.Contains(strings.Join(pythonQ.AnswerOutline.Evidence, " "), "Python") || pythonQ.AnswerOutline.Missing {
		t.Fatalf("Python outline should cite real profile skill: %+v", pythonQ.AnswerOutline)
	}
	if strings.Contains(pythonQ.GapNote, "No direct evidence") || !strings.Contains(pythonQ.GapNote, "lists Python") {
		t.Fatalf("Python gap note should reflect real skill evidence without claiming a work example: %q", pythonQ.GapNote)
	}
	if missingTermQ == nil {
		t.Fatalf("no dashboards question in %+v", b.LikelyQuestions)
	}
	if missingTermQ.GapNote == "" || !strings.Contains(missingTermQ.GapNote, "No direct evidence") {
		t.Fatalf("missing term should have gap note: %+v", missingTermQ)
	}
	if !missingTermQ.AnswerOutline.Missing {
		t.Fatalf("missing term outline should mark missing: %+v", missingTermQ.AnswerOutline)
	}
	if len(b.QuestionsToAsk) < 3 || len(b.Checklist) < 5 {
		t.Fatalf("questions/checklist missing: %d/%d", len(b.QuestionsToAsk), len(b.Checklist))
	}
	if b.Logistics.Timezone != "Africa/Nairobi" || !strings.Contains(b.Logistics.LocalTime, "18:00") {
		t.Fatalf("timezone-aware logistics = %+v", b.Logistics)
	}
	if !strings.Contains(strings.Join(b.Logistics.Missing, "\n"), "duration") {
		t.Fatalf("expected duration missing note: %v", b.Logistics.Missing)
	}
}

func TestGenerateInterviewBrief_MissingEvidenceNeverInvvents(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	b := GenerateInterviewBrief(InterviewBriefInput{Application: Application{}, Now: now})
	if !strings.Contains(strings.Join(b.MissingEvidence, "\n"), "No CV or profile experience details") {
		t.Fatalf("missing profile should be stated: %v", b.MissingEvidence)
	}
	if !strings.Contains(strings.Join(b.MissingEvidence, "\n"), "Full job posting description is not available") {
		t.Fatalf("missing posting should be stated: %v", b.MissingEvidence)
	}
	if !strings.Contains(b.RoleSummary, "limited") {
		t.Fatalf("role summary = %q", b.RoleSummary)
	}
	for _, q := range b.LikelyQuestions {
		if !q.AnswerOutline.Missing && len(q.AnswerOutline.Evidence) == 0 {
			t.Fatalf("outline claims evidence with none: %+v", q)
		}
	}
	if len(b.Logistics.Missing) < 2 {
		t.Fatalf("logistics missing = %v", b.Logistics.Missing)
	}
	// Do not fabricate an employer or role in the summary.
	if strings.Contains(b.RoleSummary, " at ") {
		t.Fatalf("role summary fabricated employer: %q", b.RoleSummary)
	}
}

func TestGenerateInterviewBrief_InvalidTimezoneAndUnsafeLink(t *testing.T) {
	scheduled := time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC)
	b := GenerateInterviewBrief(InterviewBriefInput{
		Interview: &InterviewContext{ScheduledAt: &scheduled, Timezone: "Not/AZone", MeetingLink: "javascript:alert(1)"},
		Now:       scheduled,
	})
	if !strings.Contains(strings.Join(b.Logistics.Missing, "\n"), "not recognised") {
		t.Fatalf("invalid timezone not noted: %v", b.Logistics.Missing)
	}
	if !strings.Contains(strings.Join(b.Logistics.Missing, "\n"), "not an http(s) link") {
		t.Fatalf("unsafe link not noted: %v", b.Logistics.Missing)
	}
}
