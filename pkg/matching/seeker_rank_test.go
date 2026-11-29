package matching_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fixedTitles struct {
	sims map[string]float64
	err  error
}

func (f fixedTitles) TitleSimilarity(_ context.Context, _, jobTitles []string) ([]float64, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([]float64, len(jobTitles))
	for i, t := range jobTitles {
		out[i] = f.sims[t]
	}
	return out, nil
}

func seekerHits() []matching.OppHit {
	now := time.Now()
	return []matching.OppHit{
		{OpportunityID: "london", Title: "ICU Nurse", LocationText: "London", Distance: 0.25, FirstSeenAt: now},
		{OpportunityID: "intern", Title: "Nursing Intern", Country: "KE", Distance: 0.27, FirstSeenAt: now},
		{OpportunityID: "scheduler", Title: "Scheduler", Country: "KE", Distance: 0.30, FirstSeenAt: now},
		{OpportunityID: "german", Title: "Intensivpfleger", Remote: true, Language: "de", Distance: 0.30, FirstSeenAt: now},
		{OpportunityID: "icu", Title: "Critical Care Nurse", IssuingEntity: "Aga Khan", LocationText: "Nairobi, Kenya", Distance: 0.30, FirstSeenAt: now},
		{OpportunityID: "icu-dup", Title: "Critical Care Nurse ", IssuingEntity: "Aga Khan", Country: "KE", Distance: 0.31, FirstSeenAt: now},
		{OpportunityID: "rn", Title: "Registered Nurse", Country: "KE", Distance: 0.33, FirstSeenAt: now},
	}
}

func TestGapFill_SeekerRulesKeepOnlyPlausibleMatches(t *testing.T) {
	store := &fakeStore{}
	res, err := matching.GapFill(context.Background(), matching.GapFillInput{
		CandidateID: "u", Embedding: unitVec(1024, 0), Since: time.Now().Add(-time.Hour),
		MinScore: 0.45, Seeker: nairobiNurse(),
	}, matching.GapFillDeps{
		KNN: &fakeRevKNN{hits: seekerHits()}, Store: store, EventLog: &fakeEventLog{},
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
		Titles: fixedTitles{sims: map[string]float64{
			"Critical Care Nurse": 0.86, "Critical Care Nurse ": 0.86, "Registered Nurse": 0.84, "Scheduler": 0.55,
		}},
	})
	require.NoError(t, err)
	var ids []string
	for _, m := range store.ms {
		ids = append(ids, m.OpportunityID)
	}
	require.Equal(t, []string{"icu", "rn"}, ids,
		"abroad, internship, other occupation, other language and the repost are all dropped")
	require.Equal(t, 2, res.MatchesWritten)
	require.GreaterOrEqual(t, store.ms[0].Score, store.ms[1].Score)
}

func TestGapFill_SeekerRulesWithoutTitleScorer(t *testing.T) {
	for name, titles := range map[string]matching.TitleSimilarity{
		"no scorer":   nil,
		"scorer down": fixedTitles{err: errors.New("embedder unavailable")},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeStore{}
			_, err := matching.GapFill(context.Background(), matching.GapFillInput{
				CandidateID: "u", Embedding: unitVec(1024, 0), Since: time.Now().Add(-time.Hour),
				MinScore: 0.1, Seeker: nairobiNurse(),
			}, matching.GapFillDeps{
				KNN: &fakeRevKNN{hits: seekerHits()}, Store: store, EventLog: &fakeEventLog{},
				Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(), Titles: titles,
			})
			require.NoError(t, err)
			for _, m := range store.ms {
				require.NotContains(t, []string{"london", "intern", "german", "icu-dup"}, m.OpportunityID,
					"location, seniority, language and repost rules hold without title scores")
			}
			require.NotEmpty(t, store.ms)
		})
	}
}

type mapSeekers struct {
	m   map[string]*matching.SeekerProfile
	err error
}

func (s mapSeekers) SeekerProfiles(_ context.Context, _ []string) (map[string]*matching.SeekerProfile, error) {
	return s.m, s.err
}

func TestFanOut_SeekerRulesApplyToNewListings(t *testing.T) {
	hits := []matching.CandidateHit{
		{CandidateID: "nairobi-nurse", Distance: 0.3, MinScore: 0.45, Kinds: []string{"job"}},
		{CandidateID: "lagos-nurse", Distance: 0.3, MinScore: 0.45, Kinds: []string{"job"}},
		{CandidateID: "kenyan-driver", Distance: 0.3, MinScore: 0.45, Kinds: []string{"job"}},
		{CandidateID: "no-profile", Distance: 0.3, MinScore: 0.45, Kinds: []string{"job"}},
	}
	seekers := map[string]*matching.SeekerProfile{
		"nairobi-nurse": nairobiNurse(),
		"lagos-nurse":   {Titles: []string{"Registered Nurse"}, Band: matching.BandMid, HomeCountry: "NG", AcceptCountries: []string{"NG"}},
		"kenyan-driver": {Titles: []string{"Truck Driver"}, Band: matching.BandMid, HomeCountry: "KE", AcceptCountries: []string{"KE"}},
	}
	titles := fixedTitlesBySeeker{"ICU Nurse": 0.86, "Registered Nurse": 0.84, "Truck Driver": 0.5}
	job := &matching.JobFacts{Title: "Critical Care Nurse", LocationText: "Nairobi, Kenya"}

	store := &fakeStore{}
	_, err := matching.FanOut(context.Background(), matching.FanOutInput{
		CanonicalID: "o1", OpportunityID: "o1", Kind: "job", Embedding: unitVec(1024, 0), Job: job,
	}, matching.FanOutDeps{
		KNN: &fakeKNN{hits: hits}, Store: store, EventLog: &fakeEventLog{},
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
		Seekers: mapSeekers{m: seekers}, Titles: titles,
	})
	require.NoError(t, err)
	got := map[string]bool{}
	for _, m := range store.ms {
		got[m.CandidateID] = true
	}
	require.True(t, got["nairobi-nurse"], "a local nurse gets the Nairobi nursing job")
	require.False(t, got["lagos-nurse"], "a nurse in Lagos does not get an on-site Nairobi job")
	require.False(t, got["kenyan-driver"], "a driver does not get a nursing job")
	require.True(t, got["no-profile"], "without a profile the semantic score still applies")

	// Lookup failure soft-fails to the semantic score for everyone.
	store = &fakeStore{}
	_, err = matching.FanOut(context.Background(), matching.FanOutInput{
		CanonicalID: "o1", OpportunityID: "o1", Kind: "job", Embedding: unitVec(1024, 0), Job: job,
	}, matching.FanOutDeps{
		KNN: &fakeKNN{hits: hits}, Store: store, EventLog: &fakeEventLog{},
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
		Seekers: mapSeekers{err: errors.New("db down")}, Titles: titles,
	})
	require.NoError(t, err)
	require.Len(t, store.ms, len(hits))
}

// fixedTitlesBySeeker scores fan-out title pairs by the seeker-side title
// (fan-out passes the listing title as the single first argument).
type fixedTitlesBySeeker map[string]float64

func (f fixedTitlesBySeeker) TitleSimilarity(_ context.Context, _, titles []string) ([]float64, error) {
	out := make([]float64, len(titles))
	for i, t := range titles {
		out[i] = f[t]
	}
	return out, nil
}
