package matching_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func widenHits() []matching.OppHit {
	now := time.Now()
	return []matching.OppHit{
		{OpportunityID: "kampala", Title: "Registered Nurse", IssuingEntity: "Mengo", LocationText: "Kampala, Uganda", Distance: 0.3, FirstSeenAt: now},
		{OpportunityID: "remote", Title: "Registered Nurse", IssuingEntity: "Tele", Remote: true, Distance: 0.3, FirstSeenAt: now},
		{OpportunityID: "below", Title: "Junior Nurse", IssuingEntity: "Aga Khan", LocationText: "Nairobi", Distance: 0.42, FirstSeenAt: now},
		{OpportunityID: "london", Title: "Registered Nurse", IssuingEntity: "NHS", LocationText: "London", Distance: 0.3, FirstSeenAt: now},
	}
}

var nurseTitles = fixedTitles{sims: map[string]float64{"Registered Nurse": 0.9, "Junior Nurse": 0.88}}

func kinds(ws []matching.Widening) map[string]matching.Widening {
	out := map[string]matching.Widening{}
	for _, w := range ws {
		out[w.Kind] = w
	}
	return out
}

func TestSuggestWidenings_OffersOnlyWhatAddsMatchesAboveTheFloor(t *testing.T) {
	p := &matching.SeekerProfile{Titles: []string{"Registered Nurse"}, Band: matching.BandMid, Years: 4,
		HomeCountry: "KE", AcceptCountries: []string{"KE"}, OnsiteOnly: true}
	got, err := matching.SuggestWidenings(context.Background(), matching.WidenInput{Seeker: p, Embedding: unitVec(1024, 0)},
		&fakeRevKNN{hits: widenHits()}, nurseTitles, matching.DefaultFitCalibration())
	require.NoError(t, err)
	k := kinds(got)
	require.Equal(t, 1, k[matching.WidenRemote].Count, "the remote nursing role")
	require.Equal(t, "Also show remote roles open to Kenya", k[matching.WidenRemote].Label)
	require.Equal(t, 1, k[matching.WidenNearby].Count, "the Kampala role")
	require.Equal(t, []string{"UG", "TZ", "RW"}, k[matching.WidenNearby].Countries)
	require.Equal(t, "Include roles in Uganda, Tanzania and Rwanda", k[matching.WidenNearby].Label)
	require.Equal(t, 1, k[matching.WidenLevelBelow].Count, "the junior role, one level below, lifted over the floor")
	_, above := k[matching.WidenLevelAbove]
	require.False(t, above, "nothing one level above exists, so it is not offered")
	_, onsite := k[matching.WidenOnsite]
	require.False(t, onsite, "only remote-only seekers are offered on-site roles")
	for _, w := range got {
		require.NotEqual(t, "london", w.Kind)
	}
}

func TestSuggestWidenings_RemoteOnlySeekerAndNoProfile(t *testing.T) {
	p := &matching.SeekerProfile{Titles: []string{"Registered Nurse"}, Band: matching.BandMid,
		HomeCountry: "UG", AcceptCountries: []string{"UG"}, RemoteOnly: true}
	got, err := matching.SuggestWidenings(context.Background(), matching.WidenInput{Seeker: p, Embedding: unitVec(1024, 0)},
		&fakeRevKNN{hits: widenHits()}, nurseTitles, matching.DefaultFitCalibration())
	require.NoError(t, err)
	k := kinds(got)
	require.Equal(t, 1, k[matching.WidenOnsite].Count, "on-site in Kampala")
	_, nearby := k[matching.WidenNearby]
	require.False(t, nearby, "a remote-only seeker is not offered on-site roles abroad")

	none, err := matching.SuggestWidenings(context.Background(), matching.WidenInput{Embedding: unitVec(1024, 0)},
		&fakeRevKNN{hits: widenHits()}, nurseTitles, matching.DefaultFitCalibration())
	require.NoError(t, err)
	require.Empty(t, none)
}

func TestSeniorityWidening_OneLevelExactly(t *testing.T) {
	cal := matching.DefaultFitCalibration()
	p := &matching.SeekerProfile{Titles: []string{"Nurse"}, Band: matching.BandMid, HomeCountry: "KE", AcceptCountries: []string{"KE"}}
	oneBelow := matching.FitInput{Job: matching.JobFacts{Title: "Junior Nurse", Country: "KE"}, Semantic: 0.55, Title: 0.85, HasTitle: true}
	before := matching.Fit(p, oneBelow, cal)
	require.Equal(t, -1, before.Gap)
	p.AcceptBelow = 1
	after := matching.Fit(p, oneBelow, cal)
	require.Zero(t, after.Gap, "one level below is a full fit once widened")
	require.Greater(t, after.Score, before.Score)

	senior := &matching.SeekerProfile{Titles: []string{"Nurse"}, Band: matching.BandSenior, AcceptBelow: 1, HomeCountry: "KE", AcceptCountries: []string{"KE"}}
	require.True(t, matching.Fit(senior, oneBelow, cal).Blocked, "two levels below stays blocked")

	onsite := &matching.SeekerProfile{Titles: []string{"Nurse"}, HomeCountry: "KE", OnsiteOnly: true}
	require.Equal(t, matching.LocationBlocked, matching.LocationFit(onsite, matching.JobFacts{Remote: true}))
}

func TestWidenProfile_CopiesAndKeepsStatedEligibilityForOptInKinds(t *testing.T) {
	p := &matching.SeekerProfile{
		Titles: []string{"Nurse"}, Band: matching.BandMid, HomeCountry: "KE",
		AcceptCountries: []string{"KE"}, OnsiteOnly: true, RemoteOnly: true,
	}
	nearby := matching.WidenProfile(p, matching.Widening{Kind: matching.WidenNearby, Countries: []string{"UG", "TZ"}})
	require.Equal(t, []string{"KE"}, p.AcceptCountries, "the stored profile is not mutated")
	require.Equal(t, []string{"KE", "UG", "TZ"}, nearby.AcceptCountries)
	require.True(t, nearby.OnsiteOnly)

	level := matching.WidenProfile(p, matching.Widening{Kind: matching.WidenLevelBelow}, matching.Widening{Kind: matching.WidenLevelAbove})
	require.Equal(t, 1, level.AcceptBelow)
	require.Equal(t, 1, level.AcceptAbove)
	require.Zero(t, p.AcceptBelow)

	require.False(t, matching.AutomaticWidening(matching.Widening{Kind: matching.WidenNearby}))
	require.False(t, matching.AutomaticWidening(matching.Widening{Kind: matching.WidenOnsite}))
	require.True(t, matching.AutomaticWidening(matching.Widening{Kind: matching.WidenRemote}))
	require.True(t, matching.AutomaticWidening(matching.Widening{Kind: matching.WidenLevelBelow}))
	require.True(t, matching.AutomaticWidening(matching.Widening{Kind: matching.WidenLevelAbove}))
	require.False(t, matching.AutomaticWidening(matching.Widening{Kind: ""}))
}

func TestGapFill_AutoWidenRecoversRemoteWithoutFalsePositives(t *testing.T) {
	now := time.Now()
	p := &matching.SeekerProfile{
		Titles: []string{"Nurse"}, Band: matching.BandMid, Years: 4,
		HomeCountry: "KE", AcceptCountries: []string{"KE"}, OnsiteOnly: true,
	}
	hits := []matching.OppHit{
		{OpportunityID: "remote", Title: "Nurse", IssuingEntity: "TeleHealth", Remote: true, Distance: 0.40, FirstSeenAt: now},
		{OpportunityID: "wrong-role", Title: "Accountant", IssuingEntity: "Bank", Remote: true, Distance: 0.10, FirstSeenAt: now},
		{OpportunityID: "below-floor", Title: "Nurse", IssuingEntity: "Clinic", Remote: true, Distance: 0.70, FirstSeenAt: now},
		{OpportunityID: "remote-us-only", Title: "Nurse", IssuingEntity: "US Clinic", Remote: true, LocationText: "US Only", Distance: 0.10, FirstSeenAt: now},
	}
	store := &fakeStore{}
	res, err := matching.GapFill(context.Background(), matching.GapFillInput{
		CandidateID: "u", Embedding: unitVec(1024, 0), Since: now.Add(-time.Hour),
		MinScore: 0.70, Seeker: p, WidenTarget: matching.CoverageShortlistTarget,
	}, matching.GapFillDeps{
		KNN: &fakeRevKNN{hits: hits}, Store: store, EventLog: &fakeEventLog{},
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
		Titles: fixedTitles{sims: map[string]float64{"Nurse": 0.85, "Accountant": 0.2}},
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.MatchesWritten)
	require.Len(t, res.Widened, 1)
	require.Equal(t, matching.WidenRemote, res.Widened[0].Kind)
	require.Equal(t, 1, res.WidenedMatches)
	require.Len(t, store.ms, 1)
	m := store.ms[0]
	require.Equal(t, "remote", m.OpportunityID, "wrong occupation, below-floor and location-incompatible roles stay out")
	require.True(t, p.OnsiteOnly, "the seeker's stored preference is unchanged")
	fit, ok := m.Metadata["fit"].(map[string]any)
	require.True(t, ok)
	require.NotEmpty(t, fit["why"], "widened match keeps why-you-matched")
	require.NotNil(t, fit["explanation"], "widened match keeps the structured explanation")
	w, ok := m.Metadata["widened"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []string{matching.WidenRemote}, w["kinds"])
}

func TestGapFill_AutoWidenDoesNotOverrideLocationOrRemoteOnly(t *testing.T) {
	now := time.Now()
	titles := fixedTitles{sims: map[string]float64{"Nurse": 0.86}}
	cases := []struct {
		name  string
		p     *matching.SeekerProfile
		hits  []matching.OppHit
		avoid string
	}{
		{
			name: "nearby country is opt-in",
			p: &matching.SeekerProfile{Titles: []string{"Nurse"}, Band: matching.BandMid, HomeCountry: "KE",
				AcceptCountries: []string{"KE"}},
			hits: []matching.OppHit{{OpportunityID: "kampala", Title: "Nurse", IssuingEntity: "Mengo",
				LocationText: "Kampala, Uganda", Country: "UG", Distance: 0.40, FirstSeenAt: now}},
			avoid: "on-site in a neighbouring country is not applied automatically",
		},
		{
			name: "on-site for remote-only seeker is opt-in",
			p: &matching.SeekerProfile{Titles: []string{"Nurse"}, Band: matching.BandMid, HomeCountry: "KE",
				AcceptCountries: []string{"KE"}, RemoteOnly: true},
			hits: []matching.OppHit{{OpportunityID: "nairobi", Title: "Nurse", IssuingEntity: "Hospital",
				LocationText: "Nairobi, Kenya", Country: "KE", Distance: 0.38, FirstSeenAt: now}},
			avoid: "remote-only stays remote-only until the seeker accepts the widening",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			res, err := matching.GapFill(context.Background(), matching.GapFillInput{
				CandidateID: "u", Embedding: unitVec(1024, 0), Since: now.Add(-time.Hour),
				MinScore: 0.70, Seeker: tc.p, WidenTarget: matching.CoverageShortlistTarget,
			}, matching.GapFillDeps{
				KNN: &fakeRevKNN{hits: tc.hits}, Store: store, EventLog: &fakeEventLog{},
				Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(), Titles: titles,
			})
			require.NoError(t, err)
			require.Zero(t, res.MatchesWritten, tc.avoid)
			require.Empty(t, res.Widened, tc.avoid)
		})
	}
}

type fixtureDailyCap struct{ used int }

func (f fixtureDailyCap) TodayCount(context.Context, string) (int, error) { return f.used, nil }

func TestGapFill_AutoWidenRespectsDailyCap(t *testing.T) {
	now := time.Now()
	p := &matching.SeekerProfile{
		Titles: []string{"Nurse"}, Band: matching.BandMid, HomeCountry: "KE",
		AcceptCountries: []string{"KE"}, OnsiteOnly: true,
	}
	hits := []matching.OppHit{
		{OpportunityID: "remote-1", Title: "Nurse", Remote: true, Distance: 0.38, FirstSeenAt: now},
		{OpportunityID: "remote-2", Title: "Nurse", Remote: true, Distance: 0.40, FirstSeenAt: now},
	}
	store := &fakeStore{}
	res, err := matching.GapFill(context.Background(), matching.GapFillInput{
		CandidateID: "u", Embedding: unitVec(1024, 0), Since: now.Add(-time.Hour),
		MinScore: 0.70, Seeker: p, WidenTarget: matching.CoverageShortlistTarget, DailyCap: 1,
	}, matching.GapFillDeps{
		KNN: &fakeRevKNN{hits: hits}, Store: store, EventLog: &fakeEventLog{},
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
		Titles: fixedTitles{sims: map[string]float64{"Nurse": 0.85}}, DailyCap: fixtureDailyCap{},
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.MatchesWritten, "only the non-overflow match is delivered")
	require.Equal(t, 1, res.WidenedMatches)
	require.Len(t, store.ms, 2)
	statuses := map[string]matching.MatchStatus{}
	for _, m := range store.ms {
		statuses[m.OpportunityID] = m.Status
	}
	require.Equal(t, matching.StatusNew, statuses["remote-1"])
	require.Equal(t, matching.StatusOverflow, statuses["remote-2"])
}

func TestMatchInvoke_ExplicitWidenIsNotAutoWidened(t *testing.T) {
	now := time.Now()
	p := &matching.SeekerProfile{
		Titles: []string{"Nurse"}, Band: matching.BandMid, HomeCountry: "KE",
		AcceptCountries: []string{"KE"}, OnsiteOnly: true,
	}
	hits := []matching.OppHit{{OpportunityID: "remote", Title: "Nurse", Remote: true, Distance: 0.40, FirstSeenAt: now}}
	store := &fakeStore{}
	res, err := matching.MatchInvoke(context.Background(), matching.InvokeInput{
		CandidateID: "u", Embedding: unitVec(1024, 0), Seeker: p,
		Since: now.Add(-time.Hour), MinScore: 0.70, Reason: matching.InvokeWiden,
	}, matching.InvokeDeps{GapFill: matching.GapFillDeps{
		KNN: &fakeRevKNN{hits: hits}, Store: store, EventLog: &fakeEventLog{},
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
		Titles: fixedTitles{sims: map[string]float64{"Nurse": 0.85}},
	}})
	require.NoError(t, err)
	require.Zero(t, res.MatchesWritten, "a seeker-chosen widening is not widened again automatically")
	require.Empty(t, res.Widened)
	require.Empty(t, store.ms)
}

func TestFit_WhyLine(t *testing.T) {
	cal := matching.DefaultFitCalibration()
	p := &matching.SeekerProfile{Titles: []string{"ICU Nurse", "Registered Nurse"}, Band: matching.BandSenior, Years: 9,
		HomeCountry: "KE", AcceptCountries: []string{"KE"}}
	cases := []struct {
		job  matching.JobFacts
		best string
		want string
	}{
		{matching.JobFacts{Title: "Critical Care Nurse", LocationText: "Nairobi, Nairobi, Kenya"}, "ICU Nurse",
			"Matches your 9 years as ICU Nurse · Nairobi, Kenya · Senior"},
		{matching.JobFacts{Title: "Lead Nurse", Remote: true}, "Registered Nurse",
			"Matches your 9 years as Registered Nurse · Remote, open to Kenya · Lead"},
		{matching.JobFacts{Title: "Nurse", Country: "KE"}, "",
			"Matches your 9 years as ICU Nurse · Kenya · Senior"},
	}
	for _, tc := range cases {
		r := matching.Fit(p, matching.FitInput{Job: tc.job, Semantic: 0.6, Title: 0.9, HasTitle: true, SeekerTitle: tc.best}, cal)
		require.False(t, r.Blocked)
		require.Equal(t, tc.want, r.Why)
	}
	one := &matching.SeekerProfile{Titles: []string{"Accountant"}, Years: 1, HomeCountry: "NG", AcceptCountries: []string{"NG"}, Band: matching.BandUnknown}
	r := matching.Fit(one, matching.FitInput{Job: matching.JobFacts{Title: "Accountant", LocationText: "Nigeria, NG"}, Semantic: 0.6}, cal)
	require.Equal(t, "Matches your 1 year as Accountant · Nigeria", r.Why)
}
