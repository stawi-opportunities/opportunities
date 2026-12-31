package matching_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestBuildFitExplanation_GroundsMatchedRequirementsAndSeparatesGaps(t *testing.T) {
	seeker := &matching.SeekerProfile{
		Titles:       []string{"Backend Engineer"},
		Skills:       []string{"Go", "PostgreSQL"},
		Years:        4,
		Band:         matching.BandMid,
		HomeCountry:  "KE",
		EvidenceText: "Backend engineer with Go, PostgreSQL and distributed API experience.",
	}
	job := matching.JobFacts{
		Title: "Backend Engineer",
		Description: "We need a backend engineer with Go and PostgreSQL. " +
			"Nice to have: Kubernetes. Must have: CPA certification.",
		SkillsRequired:   []string{"Go", "CPA certification"},
		SkillsNiceToHave: []string{"Kubernetes"},
	}
	fit := matching.FitResult{Location: matching.LocationMatch, Why: "Matches your 4 years as Backend Engineer"}

	exp := matching.BuildFitExplanation(seeker, job, &fit, matching.FitWhyNow{Reason: matching.WhyNowProfilePreferences})

	require.NotEmpty(t, exp.Summary)
	require.Contains(t, exp.EvidenceSources, "candidate_profile_or_cv")
	require.Contains(t, exp.EvidenceSources, "candidate_skills")
	require.Contains(t, exp.EvidenceSources, "job_listing")

	// Matched requirements cite real candidate fields; unmatched skills are
	// never listed as matched.
	met := map[string]matching.FitRequirement{}
	for _, r := range exp.RequirementsMet {
		met[r.Requirement] = r
	}
	require.Contains(t, met, "Go")
	require.Contains(t, met["Go"].Evidence, "Go")
	require.Contains(t, met["Go"].Evidence, "skills")
	require.NotContains(t, met, "CPA certification")
	require.NotContains(t, met, "Kubernetes")

	// Gaps are separated into hard must-have vs soft nice-to-have.
	gaps := map[string]matching.FitGap{}
	for _, g := range exp.Gaps {
		gaps[g.Requirement] = g
	}
	require.Contains(t, gaps, "CPA certification")
	require.Equal(t, matching.FitGapHard, gaps["CPA certification"].Kind)
	require.Contains(t, gaps["CPA certification"].Evidence, "not found")
	require.Equal(t, matching.FitGapSoft, gaps["Kubernetes"].Kind)
	require.NotEmpty(t, gaps["Kubernetes"].Action, "soft gaps carry honest guidance")
	require.NotContains(t, gaps["Kubernetes"].Action, "claim")
}

func TestBuildFitExplanation_SoftGapGuidanceDoesNotFabricateExperience(t *testing.T) {
	seeker := &matching.SeekerProfile{
		Skills:       []string{"Go"},
		EvidenceText: "Go developer building APIs.",
	}
	job := matching.JobFacts{
		Title:       "Backend Engineer",
		Description: "Backend engineer with Go and SQL experience. SQL is required.",
	}

	exp := matching.BuildFitExplanation(seeker, job, nil, matching.FitWhyNow{Reason: matching.WhyNowProfilePreferences})
	var gap *matching.FitGap
	for i := range exp.Gaps {
		if exp.Gaps[i].Requirement == "sql" {
			gap = &exp.Gaps[i]
		}
	}
	require.NotNil(t, gap, "missing SQL is reported as a gap")
	require.Equal(t, matching.FitGapSoft, gap.Kind, "a missing skill is a gap to check, not an invented lack")
	require.Contains(t, gap.Action, "If you have real experience")
	require.Contains(t, gap.Action, "do not require it")
}

func TestBuildFitExplanation_HardBlockerFromFitRules(t *testing.T) {
	seeker := &matching.SeekerProfile{
		Titles:          []string{"ICU Nurse"},
		HomeCountry:     "KE",
		AcceptCountries: []string{"KE"},
		EvidenceText:    "ICU Nurse in Nairobi with critical care experience.",
	}
	job := matching.JobFacts{
		Title:        "ICU Nurse",
		LocationText: "Manchester",
		Description:  "ICU Nurse role in Manchester.",
	}
	fit := matching.Fit(seeker, matching.FitInput{Job: job, Semantic: 0.8}, matching.DefaultFitCalibration())
	require.True(t, fit.Blocked)

	exp := matching.BuildFitExplanation(seeker, job, &fit, matching.FitWhyNow{Reason: matching.WhyNowBrowse})
	require.NotEmpty(t, exp.Gaps)
	foundHard := false
	for _, g := range exp.Gaps {
		if g.Kind == matching.FitGapHard && g.Requirement == "Work location: Manchester" {
			foundHard = true
			require.Contains(t, g.Evidence, "does not match your stated locations")
		}
	}
	require.True(t, foundHard, "blocked fit rules are hard blockers, not soft gaps")
}

func TestBuildFitExplanation_MissingEvidenceIsStated(t *testing.T) {
	job := matching.JobFacts{Title: "Backend Engineer", Description: "Go and PostgreSQL required."}
	exp := matching.BuildFitExplanation(nil, job, nil, matching.FitWhyNow{Reason: matching.WhyNowBrowse})
	require.Empty(t, exp.RequirementsMet)
	require.Empty(t, exp.Gaps)
	require.Contains(t, exp.Summary, "No CV or profile evidence")
	require.NotContains(t, exp.Summary, "matched from")
}

func TestFitWhyNow_FeedAndJobPageReasons(t *testing.T) {
	require.Equal(t, matching.WhyNowActiveRecommendation,
		matching.FitWhyNowFor(matching.FilterMatches, true).Reason)
	require.Equal(t, matching.WhyNowProfilePreferences,
		matching.FitWhyNowFor(matching.FilterMatches, false).Reason)
	require.Equal(t, matching.WhyNowBrowse,
		matching.FitWhyNowFor(matching.FilterAll, false).Reason)

	seeker := &matching.SeekerProfile{Titles: []string{"Data Engineer"}}
	require.Equal(t, matching.WhyNowActiveRecommendation,
		matching.FitWhyNowForJobPage(true, true, seeker, "Data Engineer").Reason)
	require.Equal(t, matching.WhyNowProfilePreferences,
		matching.FitWhyNowForJobPage(false, true, seeker, "Data Engineer").Reason)
	require.Equal(t, matching.WhyNowSimilarRole,
		matching.FitWhyNowForJobPage(false, false, seeker, "Senior Data Engineer").Reason)
	require.Equal(t, matching.WhyNowBrowse,
		matching.FitWhyNowForJobPage(false, false, seeker, "Chef").Reason)
	for _, why := range []matching.FitWhyNow{
		matching.FitWhyNowFor(matching.FilterMatches, false),
		matching.FitWhyNowFor(matching.FilterAll, false),
		matching.FitWhyNowFor(matching.FilterMatches, true),
	} {
		require.NotEmpty(t, why.Explanation)
	}
}

func TestKeywordEvidence_SharedOrderAndFiller(t *testing.T) {
	got := matching.KeywordEvidence(
		"Backend engineer with golang, postgres and distributed systems experience",
		"We are hiring a backend engineer who knows golang, kubernetes, terraform and postgres. Responsibilities include designing distributed systems.",
		"Backend Engineer",
	)
	require.ElementsMatch(t, []string{"backend", "engineer", "golang", "postgres", "distributed", "systems"}, got.Matched)
	require.ElementsMatch(t, []string{"kubernetes", "terraform", "designing"}, got.Missing)
	require.NotContains(t, got.Matched, "hiring")
	require.NotContains(t, got.Missing, "hiring")
	require.Positive(t, got.TitleHits)
}

type staticSeekers struct{ p *matching.SeekerProfile }

func (s staticSeekers) SeekerProfiles(_ context.Context, ids []string) (map[string]*matching.SeekerProfile, error) {
	out := map[string]*matching.SeekerProfile{}
	for _, id := range ids {
		out[id] = s.p
	}
	return out, nil
}

func TestFanOut_PersistsStructuredExplanationOnMatchMetadata(t *testing.T) {
	seeker := &matching.SeekerProfile{
		Titles:          []string{"Backend Engineer"},
		Band:            matching.BandMid,
		HomeCountry:     "KE",
		AcceptCountries: []string{"KE"},
		Skills:          []string{"Go"},
		EvidenceText:    "Backend engineer in Nairobi with Go and API experience.",
	}
	job := matching.JobFacts{
		Title:          "Backend Engineer",
		Country:        "KE",
		LocationText:   "Nairobi, Kenya",
		Description:    "Backend engineer with Go and SQL experience.",
		SkillsRequired: []string{"Go", "SQL"},
	}
	store := &fakeStore{}
	res, err := matching.FanOut(context.Background(), matching.FanOutInput{
		CanonicalID:   "o-1",
		OpportunityID: "o-1",
		Kind:          "job",
		Country:       "KE",
		Embedding:     unitVec(1024, 0),
		FirstSeenAt:   time.Now(),
		Job:           &job,
	}, matching.FanOutDeps{
		KNN: &fakeKNN{hits: []matching.CandidateHit{
			{CandidateID: "c1", Distance: 0.2, MinScore: 0.5, Kinds: []string{"job"}},
		}},
		Store: store, EventLog: &fakeEventLog{},
		Reranker: matching.NoopReranker{},
		Weights:  matching.DefaultWeights(),
		Seekers:  staticSeekers{p: seeker},
		Now:      func() time.Time { return time.Now() },
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.MatchesWritten)
	require.Len(t, store.ms, 1)
	fit, ok := store.ms[0].Metadata["fit"].(map[string]any)
	require.True(t, ok, "fit metadata persisted")
	exp, ok := fit["explanation"].(matching.FitExplanation)
	require.True(t, ok, "structured explanation persisted")
	require.Equal(t, matching.WhyNowProfilePreferences, exp.WhyNow.Reason)
	require.NotEmpty(t, exp.Summary)
	require.NotEmpty(t, exp.RequirementsMet)
	gaps := map[string]string{}
	for _, g := range exp.Gaps {
		gaps[g.Requirement] = g.Kind
	}
	require.Equal(t, matching.FitGapSoft, gaps["SQL"])
}
