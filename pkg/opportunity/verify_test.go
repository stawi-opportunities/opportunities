package opportunity

import (
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func newRegistry(t *testing.T) *Registry {
	t.Helper()
	reg, err := LoadFromDir("../../definitions/opportunity-kinds")
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestVerify_MissingTitle(t *testing.T) {
	reg := newRegistry(t)
	src := &domain.Source{Kinds: []string{"job"}}
	opp := &domain.ExternalOpportunity{Kind: "job", Description: "long enough description here for sure"}
	r := Verify(opp, src, reg)
	if r.OK || !contains(r.Missing, "title") {
		t.Fatalf("expected Missing to include 'title', got %+v", r)
	}
}

func TestVerify_KindNotInSourceContract(t *testing.T) {
	reg := newRegistry(t)
	src := &domain.Source{Kinds: []string{"job"}}
	opp := &domain.ExternalOpportunity{
		Kind:          "scholarship",
		Title:         "MSc Climate Science",
		Description:   "Long description that is well above the minimum length required for verify to be happy.",
		IssuingEntity: "ETH",
		Attributes:    map[string]any{"deadline": "2026-12-01", "field_of_study": "Climate"},
	}
	r := Verify(opp, src, reg)
	if r.OK || r.Mismatch == "" {
		t.Fatalf("expected Mismatch, got %+v", r)
	}
}

func TestVerify_KindRequiredAttributeMissing(t *testing.T) {
	reg := newRegistry(t)
	src := &domain.Source{Kinds: []string{"scholarship"}}
	opp := &domain.ExternalOpportunity{
		Kind:          "scholarship",
		Title:         "MSc Climate Science",
		Description:   "Long description that is well above the minimum length required for verify to be happy.",
		IssuingEntity: "ETH",
		// Missing deadline (universal) + field_of_study (kind)
	}
	r := Verify(opp, src, reg)
	if r.OK {
		t.Fatal("expected fail")
	}
	if !contains(r.Missing, "deadline") || !contains(r.Missing, "field_of_study") {
		t.Fatalf("expected Missing to include deadline (universal) + field_of_study (kind), got %+v", r.Missing)
	}
}

func TestVerify_ScholarshipHappyPath(t *testing.T) {
	reg := newRegistry(t)
	src := &domain.Source{Kinds: []string{"scholarship"}}
	deadline := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	opp := &domain.ExternalOpportunity{
		Kind:          "scholarship",
		Title:         "MSc Climate Science",
		Description:   "Long description that is well above the minimum length required for verify to be happy.",
		IssuingEntity: "ETH Zurich",
		ApplyURL:      "https://eth.example/apply",
		Deadline:      &deadline,
		Attributes:    map[string]any{"field_of_study": "Climate"},
	}
	r := Verify(opp, src, reg)
	if !r.OK {
		t.Fatalf("expected OK, got %+v", r)
	}
}

func TestVerify_AlwaysRequiresApplyURL(t *testing.T) {
	reg := newRegistry(t)
	src := &domain.Source{Kinds: []string{"scholarship"}}
	deadline := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	opp := &domain.ExternalOpportunity{
		Kind:          "scholarship",
		Title:         "MSc Climate Science",
		Description:   "Long description that is well above the minimum length required for verify to be happy.",
		IssuingEntity: "ETH Zurich",
		ApplyURL:      "   ",
		Deadline:      &deadline,
		Attributes:    map[string]any{"field_of_study": "Climate"},
	}

	r := Verify(opp, src, reg)
	if r.OK || !contains(r.Missing, "apply_url") {
		t.Fatalf("expected apply_url to be required for every kind, got %+v", r)
	}
}

func TestVerify_HappyPath(t *testing.T) {
	reg := newRegistry(t)
	src := &domain.Source{Kinds: []string{"job"}}
	opp := &domain.ExternalOpportunity{
		Kind:           "job",
		Title:          "Senior Go Engineer",
		Description:    "Long description that is well above the minimum length required for verify to be happy.",
		IssuingEntity:  "Acme",
		ApplyURL:       "https://acme.example/apply",
		AnchorLocation: &domain.Location{Country: "KE"},
		Attributes:     map[string]any{"employment_type": "full-time"},
	}
	r := Verify(opp, src, reg)
	if !r.OK {
		t.Fatalf("expected OK, got %+v", r)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// A one-line job ad is a description; the same length for another kind
// (a tender, a deal) is not, and no kind takes a few words.
func TestVerify_DescriptionLengthByKind(t *testing.T) {
	reg := newRegistry(t)
	line := "Watchman needed, night shift, Kisumu"
	deadline := time.Now().Add(72 * time.Hour)
	job := &domain.ExternalOpportunity{Kind: "job", Title: "Watchman", Description: line, ApplyURL: "https://x.test/1"}
	if r := Verify(job, &domain.Source{Kinds: []string{"job"}}, reg); !r.OK {
		t.Fatalf("one-line job ad rejected: %+v", r)
	}
	short := *job
	short.Description = "Watchman needed"
	if r := Verify(&short, &domain.Source{Kinds: []string{"job"}}, reg); r.OK || !contains(r.Missing, "description") {
		t.Fatalf("two words accepted as a description: %+v", r)
	}
	deal := &domain.ExternalOpportunity{Kind: "deal", Title: "50% off", Description: line, IssuingEntity: "Acme",
		ApplyURL: "https://x.test/2", Deadline: &deadline}
	if r := Verify(deal, &domain.Source{Kinds: []string{"deal"}}, reg); r.OK || !contains(r.Missing, "description") {
		t.Fatalf("one-line deal accepted: %+v", r)
	}
}
