package matching_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestFeedbackInput_Normalize(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", matching.FeedbackReasonTextMax+20)
	cases := []struct {
		name    string
		in      matching.FeedbackInput
		wantErr bool
		want    matching.FeedbackInput
	}{
		{name: "good", in: matching.FeedbackInput{CandidateID: " c ", OpportunityID: " o ", Vote: "good", Source: "shortlist"},
			want: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "good", Source: "shortlist"}},
		{name: "good with a reason", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "good", Reason: "pay"}, wantErr: true},
		{name: "not for me without reason", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me"},
			want: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me"}},
		{name: "every reason is accepted", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me", Reason: "wrong_location"},
			want: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me", Reason: "wrong_location"}},
		{name: "unknown reason", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me", Reason: "ugly"}, wantErr: true},
		{name: "text only with other", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me", Reason: "pay", ReasonText: "low"},
			want: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me", Reason: "pay"}},
		{name: "other text is squeezed and cut", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me", Reason: "other", ReasonText: long},
			want: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "not_for_me", Reason: "other", ReasonText: strings.Repeat("é", matching.FeedbackReasonTextMax)}},
		{name: "unknown source dropped", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "good", Source: "email"},
			want: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "good"}},
		{name: "bad vote", in: matching.FeedbackInput{CandidateID: "c", OpportunityID: "o", Vote: "bad"}, wantErr: true},
		{name: "no candidate", in: matching.FeedbackInput{OpportunityID: "o", Vote: "good"}, wantErr: true},
		{name: "no listing", in: matching.FeedbackInput{CandidateID: "c", Vote: "good"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := tc.in
			err := in.Normalize()
			if tc.wantErr {
				require.ErrorIs(t, err, matching.ErrFeedbackInvalid)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, in)
		})
	}
}

func TestOnsiteCountry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		j    matching.JobFacts
		want string
	}{
		{"country column", matching.JobFacts{Country: "Germany", LocationText: "Berlin"}, "DE"},
		{"location text", matching.JobFacts{LocationText: "Nairobi, Kenya"}, "KE"},
		{"title", matching.JobFacts{Title: "Accountant - London"}, "GB"},
		{"remote flag", matching.JobFacts{Country: "DE", Remote: true}, ""},
		{"remote type", matching.JobFacts{Country: "DE", RemoteType: "remote"}, ""},
		{"remote word", matching.JobFacts{LocationText: "Remote (UK)"}, ""},
		{"hybrid is on-site", matching.JobFacts{LocationText: "Hybrid - London", RemoteType: "hybrid"}, "GB"},
		{"several countries", matching.JobFacts{LocationText: "London or Berlin"}, ""},
		{"nowhere", matching.JobFacts{LocationText: "Head office"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, matching.OnsiteCountry(tc.j))
		})
	}
}

func TestLocationFit_AvoidCountries(t *testing.T) {
	t.Parallel()
	relocator := &matching.SeekerProfile{Titles: []string{"Accountant"}, HomeCountry: "KE", AcceptCountries: []string{"KE"},
		Relocate: true, AvoidCountries: []string{"DE"}}
	open := &matching.SeekerProfile{Titles: []string{"Accountant"}, AvoidCountries: []string{"DE"}}
	cases := []struct {
		name string
		p    *matching.SeekerProfile
		j    matching.JobFacts
		want string
	}{
		{"avoided on-site abroad is blocked even for a relocator", relocator, matching.JobFacts{Country: "DE", LocationText: "Berlin"}, matching.LocationBlocked},
		{"other countries are untouched", relocator, matching.JobFacts{Country: "FR", LocationText: "Paris"}, matching.LocationUnknown},
		{"home still matches", relocator, matching.JobFacts{Country: "KE", LocationText: "Nairobi"}, matching.LocationMatch},
		{"remote in an avoided country is untouched", relocator, matching.JobFacts{Country: "DE", Remote: true}, matching.LocationMatch},
		{"a listing also in an accepted country passes", relocator, matching.JobFacts{LocationText: "Nairobi or Berlin"}, matching.LocationMatch},
		{"seeker with no stated place", open, matching.JobFacts{Country: "DE", LocationText: "Berlin"}, matching.LocationBlocked},
		{"seeker with no stated place elsewhere", open, matching.JobFacts{Country: "FR", LocationText: "Paris"}, matching.LocationUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, matching.LocationFit(tc.p, tc.j))
		})
	}
}

func TestLabelFor(t *testing.T) {
	t.Parallel()
	require.Equal(t, matching.LabelRelevant, matching.LabelFor(matching.VoteGood, ""))
	require.Equal(t, matching.LabelRelevant, matching.LabelFor(matching.VoteNotForMe, matching.ReasonAlreadyApplied))
	for _, r := range []string{"", matching.ReasonWrongLevel, matching.ReasonWrongField, matching.ReasonWrongLocation, matching.ReasonPay, matching.ReasonOther} {
		require.Equal(t, matching.LabelNotRelevant, matching.LabelFor(matching.VoteNotForMe, r), r)
	}
}

func TestEvalFeatures_ScrubAndRoundTrip(t *testing.T) {
	t.Parallel()
	p := &matching.SeekerProfile{
		Titles: []string{"Accountant at Acme Holdings", "jane@example.com", "Auditor", "Call 0712 345 678"},
		Skills: []string{"IFRS", "Excel", "+254 712 345678"},
		Band:   matching.BandSenior, Years: 7, HomeCountry: "KE", AcceptCountries: []string{"KE", "UG"},
		RemoteOnly: true, Languages: []string{"en"}, AvoidCountries: []string{"DE"}, AcceptBelow: 1,
	}
	f := matching.EvalFeaturesOf(p)
	require.Equal(t, []string{"Accountant", "Auditor", "Call"}, f.Titles)
	require.Equal(t, []string{"IFRS", "Excel"}, f.Skills)
	back := f.Seeker()
	require.Equal(t, p.Band, back.Band)
	require.Equal(t, p.AcceptCountries, back.AcceptCountries)
	require.Equal(t, p.AvoidCountries, back.AvoidCountries)
	require.True(t, back.RemoteOnly)
	require.Equal(t, 1, back.AcceptBelow)
	require.Equal(t, matching.BandUnknown, matching.EvalFeaturesOf(nil).Band)
}

func TestNormalizeOccupation(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Senior Accountant":         "accountant",
		"Accountant (Audit)":        "accountant",
		"ICU Nurse - Nairobi":       "icu nurse",
		"Head of Finance":           "finance",
		"Sr. Software Engineer":     "software engineer",
		"Data Analyst at Safaricom": "data analyst",
		"Teacher, Mathematics":      "teacher",
		"":                          "(unknown)",
		"  ":                        "(unknown)",
	} {
		require.Equal(t, want, matching.NormalizeOccupation(in), in)
	}
}

func TestSuppressSmallGroups(t *testing.T) {
	t.Parallel()
	mk := func(id, title, cc string) matching.FeedbackEvalCase {
		return matching.FeedbackEvalCase{CaseID: id, Features: matching.EvalSeekerFeatures{Titles: []string{title}, HomeCountry: cc}}
	}
	var cases []matching.FeedbackEvalCase
	for i := 0; i < 5; i++ {
		cases = append(cases, mk("acc"+string(rune('a'+i)), []string{"Accountant", "Senior Accountant", "Accountant (Audit)"}[i%3], "KE"))
	}
	cases = append(cases, mk("nurse", "ICU Nurse", "KE"), mk("acc-ug", "Accountant", "UG"))
	kept, suppressed := matching.SuppressSmallGroups(cases, matching.MinGroupSize)
	require.Equal(t, 2, suppressed)
	require.Len(t, kept, 5)
	for _, c := range kept {
		require.Equal(t, "KE", c.Features.HomeCountry)
	}
	kept, suppressed = matching.SuppressSmallGroups(nil, 5)
	require.Empty(t, kept)
	require.Zero(t, suppressed)
}
