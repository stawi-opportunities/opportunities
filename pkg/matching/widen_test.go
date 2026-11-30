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
