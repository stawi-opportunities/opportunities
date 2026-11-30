package matching_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// A seeker with no CV states a job and a country; that profile alone must
// match a short local ad for the same work, whether the ad is in Swahili
// and the seeker wrote English or the other way round. The title scorer
// here, like a real embedding model, rates a word against its translation
// below the occupation floor and against the same word far above it.
func TestFanOut_CVLessSeekerGetsInformalLocalAd(t *testing.T) {
	sameWord := informalTitleScores{
		"Cook":           {"Cook": 0.95, "Mpishi anahitajika": 0.55},
		"Mpishi":         {"Cook": 0.55, "Mpishi anahitajika": 0.90},
		"Watchman":       {"Security Guard": 0.62, "Watchman": 0.95},
		"Security guard": {"Security Guard": 0.97, "Watchman": 0.62},
	}
	seeker := func(title string) *matching.SeekerProfile {
		return candidatestore.SeekerProfileFromFields(&candidatestore.ProfileFields{
			TargetJobTitle: title, Countries: []string{"Kenya"},
		})
	}
	tests := []struct {
		name, seekerTitle string
		job               matching.JobFacts
	}{
		{"english seeker, swahili ad", "Cook", matching.JobFacts{Title: "Mpishi anahitajika",
			Description: "Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678", Country: "KE", LocationText: "Nairobi, Kenya", Language: "sw"}},
		{"swahili seeker, english ad", "Mpishi", matching.JobFacts{Title: "Cook",
			Description: "Cook needed for a busy restaurant in Nairobi.", Country: "KE", LocationText: "Nairobi, Kenya", Language: "en"}},
		{"watchman seeker, security guard ad", "Watchman", matching.JobFacts{Title: "Security Guard",
			Description: "Night shift security guard, Kisumu.", Country: "KE", LocationText: "Kisumu, Kenya", Language: "en"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := seeker(tc.seekerTitle)
			require.NotEmpty(t, p.QueryText(), "a stated job alone gives a match query")
			store := &fakeStore{}
			job := tc.job
			_, err := matching.FanOut(context.Background(), matching.FanOutInput{
				CanonicalID: "o1", OpportunityID: "o1", Kind: "job", Embedding: unitVec(1024, 0), Job: &job,
			}, matching.FanOutDeps{
				KNN:   &fakeKNN{hits: []matching.CandidateHit{{CandidateID: "seeker", Distance: 0.3, MinScore: 0.45, Kinds: []string{"job"}}}},
				Store: store, EventLog: &fakeEventLog{}, Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
				Seekers: mapSeekers{m: map[string]*matching.SeekerProfile{"seeker": p}},
				Titles:  sameWord.forJob(job.Title),
			})
			require.NoError(t, err)
			require.Len(t, store.ms, 1, "%s (titles %v) gets %q", tc.seekerTitle, p.Titles, job.Title)
		})
	}
}

// A seeker from Kenya works in Swahili without listing it; one from
// Germany who lists no languages does not.
func TestLanguageFit_HomeCountryLanguage(t *testing.T) {
	sw := matching.JobFacts{Title: "Mpishi", Language: "sw"}
	require.True(t, matching.LanguageFit(&matching.SeekerProfile{HomeCountry: "KE"}, sw))
	require.True(t, matching.LanguageFit(&matching.SeekerProfile{HomeCountry: "TZ", Languages: []string{"en"}}, sw))
	require.False(t, matching.LanguageFit(&matching.SeekerProfile{HomeCountry: "DE"}, sw))
	require.True(t, matching.LanguageFit(&matching.SeekerProfile{HomeCountry: "ET"}, matching.JobFacts{Title: "Cook", Language: "am"}))
	require.False(t, matching.LanguageFit(&matching.SeekerProfile{HomeCountry: "KE"}, matching.JobFacts{Title: "German-Speaking Support Agent"}))
}

// informalTitleScores[seekerTitle][jobTitle] is a title similarity.
type informalTitleScores map[string]map[string]float64

// forJob scores seeker titles against one listing title (fan-out passes
// the listing title first, then the seeker titles).
func (s informalTitleScores) forJob(jobTitle string) matching.TitleSimilarity {
	m := map[string]float64{}
	for seekerTitle, byJob := range s {
		m[seekerTitle] = byJob[jobTitle]
	}
	return fixedTitlesBySeeker(m)
}
