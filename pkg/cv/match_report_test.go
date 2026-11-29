package cv

import (
	"strings"
	"testing"
	"time"
)

func TestBuildMatchAwareReport(t *testing.T) {
	overall := &CVStrengthReport{
		OverallScore: 72,
		Components:   ScoreComponents{ATS: 70, Keywords: 65, Impact: 80, RoleFit: 75, Clarity: 70},
		TargetRole:   "Backend Engineer",
		GeneratedAt:  time.Now().UTC(),
	}
	cvText := "Backend Engineer with Go, PostgreSQL, Kubernetes experience shipping APIs."
	jobs := []MatchedJob{
		{Title: "Go Backend Engineer", Company: "Acme", Score: 0.82, Snippet: "Go PostgreSQL Kubernetes APIs"},
		{Title: "Java Developer", Company: "Other", Score: 0.4, Snippet: "Java Spring Hibernate"},
	}
	r := BuildMatchAwareReport(overall, cvText, jobs)
	if r.JobsScored != 2 {
		t.Fatalf("jobs_scored=%d", r.JobsScored)
	}
	if r.MatchedJobs[0].FitScore <= r.MatchedJobs[1].FitScore {
		t.Fatalf("expected Go job higher fit: %d vs %d", r.MatchedJobs[0].FitScore, r.MatchedJobs[1].FitScore)
	}
	html := RenderMatchAwareHTML(r)
	if !strings.Contains(html, "CV ATS Report") || !strings.Contains(html, "Backend Engineer") {
		t.Fatalf("html missing expected content")
	}
	if !strings.Contains(html, "· Stawi CV</p>") || strings.Contains(html, "Stawi Opportunities") {
		t.Fatalf("report must name the product Stawi CV")
	}
}

// A free-tier report lists only the shortlist, by title and company, with
// no match score, CV fit or apply link, and a locked count with an upgrade
// line for the rest.
func TestRenderMatchAwareHTML_FreeTierLimited(t *testing.T) {
	cvText := "Backend Engineer with Go, PostgreSQL, Kubernetes experience shipping APIs."
	jobs := []MatchedJob{{Title: "Go Backend Engineer", Company: "Acme", Score: 0.82, ApplyURL: "https://x.test/a", Snippet: "Go PostgreSQL Kubernetes APIs"}}
	r := BuildMatchAwareReport(&CVStrengthReport{OverallScore: 72, TargetRole: "Backend Engineer"}, cvText, jobs)
	r.LimitToFreeTier(6)
	if r.AvgMatchFit != 0 || r.MatchedJobs[0].FitScore != 0 || r.MatchedJobs[0].MatchScore != 0 || r.MatchedJobs[0].ApplyURL != "" {
		t.Fatalf("limited report keeps a score or apply URL: %+v", r)
	}
	html := RenderMatchAwareHTML(r)
	for _, want := range []string{"Go Backend Engineer", "Acme", "6 more matches are locked on the free plan"} {
		if !strings.Contains(html, want) {
			t.Fatalf("limited html lacks %q", want)
		}
	}
	for _, leak := range []string{"Match engine score", "CV fit", "x.test", "Average CV"} {
		if strings.Contains(html, leak) {
			t.Fatalf("limited html leaks %q", leak)
		}
	}
}
