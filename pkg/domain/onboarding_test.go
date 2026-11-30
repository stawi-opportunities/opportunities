package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnboardingMissing(t *testing.T) {
	cases := []struct {
		name string
		cand *CandidateProfile
		want []string
	}{
		{name: "no job-seeker row", cand: nil, want: []string{OnboardingNeedJob, OnboardingNeedCountry}},
		{name: "fresh row", cand: &CandidateProfile{}, want: []string{OnboardingNeedJob, OnboardingNeedCountry}},
		{name: "empty json lists", cand: &CandidateProfile{PreferredRoles: "[]", PreferredCountries: "[]", PreferredRegions: "[]"},
			want: []string{OnboardingNeedJob, OnboardingNeedCountry}},
		{name: "whitespace title", cand: &CandidateProfile{TargetJobTitle: "  ", PreferredCountries: "KE"}, want: []string{OnboardingNeedJob}},
		{name: "title only (abandoned before country)", cand: &CandidateProfile{TargetJobTitle: "Cook"}, want: []string{OnboardingNeedCountry}},
		{name: "country only", cand: &CandidateProfile{PreferredCountries: "KE"}, want: []string{OnboardingNeedJob}},
		{name: "title and country, no CV", cand: &CandidateProfile{TargetJobTitle: "Watchman", PreferredCountries: "KE"}, want: []string{}},
		{name: "occupation pick instead of title", cand: &CandidateProfile{PreferredRoles: "House help, Cook", PreferredCountries: "UG"}, want: []string{}},
		{name: "legacy json occupation list", cand: &CandidateProfile{PreferredRoles: `["Farm worker"]`, PreferredCountries: `["TZ"]`}, want: []string{}},
		{name: "remote-only legacy profile", cand: &CandidateProfile{TargetJobTitle: "Developer", PreferredRegions: `["remote"]`}, want: []string{}},
		{name: "employment types only are not a job", cand: &CandidateProfile{TargetJobTitle: "Internship", PreferredRoles: "Full-time, part time", PreferredCountries: "KE"},
			want: []string{OnboardingNeedJob}},
		{name: "a job among employment types", cand: &CandidateProfile{PreferredRoles: "Full-time, Cook", PreferredCountries: "KE"}, want: []string{}},
		{name: "region that is not remote", cand: &CandidateProfile{TargetJobTitle: "Developer", PreferredRegions: "Africa"}, want: []string{OnboardingNeedCountry}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.cand.OnboardingMissing()
			require.Equal(t, tc.want, got)
			require.Equal(t, len(tc.want) == 0, tc.cand.OnboardingComplete())
		})
	}
}

func TestSplitList(t *testing.T) {
	cases := map[string][]string{
		"":                     nil,
		"[]":                   nil,
		"KE":                   {"KE"},
		"KE, UG ,,":            {"KE", "UG"},
		`["en","sw"]`:          {"en", "sw"},
		`[ "Cook" , "Driver"]`: {"Cook", "Driver"},
		`["broken`:             {"broken"},
	}
	for in, want := range cases {
		require.Equal(t, want, SplitList(in), "SplitList(%q)", in)
	}
	require.Equal(t, "Cook, House help", JoinList([]string{" Cook", "", "House help "}))
}

func TestMergeList(t *testing.T) {
	require.Equal(t, []string{"Cook", "Accountant"}, MergeList([]string{"Cook", " "}, []string{"cook", "Accountant"}))
	require.Empty(t, MergeList(nil, nil))
	require.True(t, IsEmploymentType(" Full-Time "))
	require.False(t, IsEmploymentType("Casual labourer"))
}
