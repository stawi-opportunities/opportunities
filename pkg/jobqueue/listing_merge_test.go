package jobqueue

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func cand(id, title, employer, country, city string) ListingCandidate {
	c := ListingCandidate{CanonicalID: id, Kind: "job", Title: title, IssuingEntity: &employer, Country: &country}
	if city != "" {
		c.City = &city
	}
	return c
}

func TestPlanListingMerges(t *testing.T) {
	cases := []struct {
		name string
		rows []ListingCandidate
		want []ListingMerge
	}{
		{"single listing", []ListingCandidate{cand("a", "Driver", "Coinbox", "NG", "")}, nil},
		{"town and country-only copies", []ListingCandidate{
			cand("a", "Medical Officer", "Southrift Hospital", "KE", ""),
			cand("b", "Medical Officer", "Southrift Hospital", "KE", "Nairobi"),
			cand("c", "Medical Officer at Southrift Hospital", "Southrift Hospital", "KE", ""),
		}, []ListingMerge{{"b", "a"}, {"c", "a"}}},
		{"two towns stay apart", []ListingCandidate{
			cand("a", "Security Guard", "G4S Kenya", "KE", "Nairobi"),
			cand("b", "Security Guard", "G4S Kenya", "KE", "Mombasa"),
		}, nil},
		{"country-only copy of two towns joins neither", []ListingCandidate{
			cand("a", "Security Guard", "G4S Kenya", "KE", "Nairobi"),
			cand("b", "Security Guard", "G4S Kenya", "KE", "Mombasa"),
			cand("c", "Security Guard", "G4S Kenya", "KE", ""),
		}, nil},
		{"country-only survivor takes the first town only", []ListingCandidate{
			cand("a", "Security Guard", "G4S Kenya", "KE", ""),
			cand("b", "Security Guard", "G4S Kenya", "KE", "Nairobi"),
			cand("c", "Security Guard", "G4S Kenya", "KE", "Mombasa"),
		}, []ListingMerge{{"b", "a"}}},
		{"employer prefix of one word is another employer", []ListingCandidate{
			cand("a", "Driver", "Kenya Power", "KE", ""),
			cand("b", "Driver", "Kenya", "KE", ""),
		}, nil},
		{"triplicate", []ListingCandidate{
			cand("a", "Senior Electrician", "NDC Personnel & Contractors CC", "ZA", "Cape Town"),
			cand("b", "Senior Electrician", "NDC Personnel & Contractors CC", "ZA", ""),
			cand("c", "Senior Electrician Ref: 4418", "NDC Personnel", "ZA", ""),
		}, []ListingMerge{{"b", "a"}, {"c", "a"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, PlanListingMerges(tc.rows))
		})
	}
}

func TestPickListingOwner(t *testing.T) {
	towns := []ListingCandidate{
		cand("a", "Security Guard", "G4S Kenya", "KE", "Nairobi"),
		cand("b", "Security Guard", "G4S Kenya", "KE", "Mombasa"),
	}
	cases := []struct {
		name    string
		posting ListingCandidate
		rows    []ListingCandidate
		want    string
	}{
		{"no candidates", cand("p", "Security Guard", "G4S Kenya", "KE", ""), nil, ""},
		{"same town", cand("p", "Security Guard", "G4S Kenya", "KE", "Mombasa"), towns, "b"},
		{"other town", cand("p", "Security Guard", "G4S Kenya", "KE", "Kisumu"), towns, ""},
		{"country only, two towns", cand("p", "Security Guard", "G4S Kenya", "KE", ""), towns, ""},
		{"country only, one town", cand("p", "Security Guard", "G4S Kenya", "KE", ""), towns[:1], "a"},
		{"other country", cand("p", "Security Guard", "G4S Kenya", "UG", ""), towns[:1], ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, pickListingOwner(tc.posting.facts(), tc.rows))
		})
	}
}

func TestListingKeyOf_SkipsSyntheticAndEmployerPosts(t *testing.T) {
	require.NotEmpty(t, ListingKeyOf("board", "job", "Driver", "Coinbox", "NG"))
	require.Empty(t, ListingKeyOf(SmokeTestSourceID, "job", "Driver", "Coinbox", "NG"))
	require.Empty(t, ListingKeyOf(EmployerSourceID, "job", "Driver", "Coinbox", "NG"))
}

func TestDuplicateOf_ReadsTheSurvivorOfAMergedDuplicate(t *testing.T) {
	cases := []struct {
		name, reason, want string
		ok                 bool
	}{
		{"merged duplicate", DuplicateHiddenReason("d4s1k2n0abc"), "d4s1k2n0abc", true},
		{"moderation reason", "flagged: spam", "", false},
		{"empty reason", "", "", false},
		{"prefix without an id", "duplicate of ", "", false},
		{"free text after the prefix", "duplicate of the other post", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DuplicateOf(tc.reason)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}
