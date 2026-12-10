package jobqueue

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHeldNoticeDue_OnlyWhenAListingBecomesHeld(t *testing.T) {
	str := func(s string) *string { return &s }
	scam := HeldHiddenReason("asks for a fee")
	cases := []struct {
		name   string
		cur    *employerOpportunity
		hidden bool
		reason string
		want   bool
	}{
		{"new post held for review", nil, true, PostReviewHiddenReason, true},
		{"new post held as a scam", nil, true, scam, true},
		{"new post visible", nil, false, "", false},
		{"visible post becomes held", &employerOpportunity{}, true, scam, true},
		{"held post stays held", &employerOpportunity{Hidden: true, HiddenReason: str(PostReviewHiddenReason)}, true, PostReviewHiddenReason, false},
		{"held post switches hold reason", &employerOpportunity{Hidden: true, HiddenReason: str(PostReviewHiddenReason)}, true, scam, false},
		{"moderator-removed post stays removed", &employerOpportunity{Hidden: true, HiddenReason: str("rejected: fee")}, true, "rejected: fee", false},
		{"employer-unlisted post relisted into a hold", &employerOpportunity{Hidden: true, HiddenReason: str(HiddenEmployerUnlisted)}, true, PostReviewHiddenReason, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, heldNoticeDue(tc.cur, tc.hidden, tc.reason))
		})
	}
}

func TestPosterDecision_OnlyAModeratorsReleaseOrRejectionOfAHeldPost(t *testing.T) {
	scam := HeldHiddenReason("asks for a fee")
	cases := []struct {
		name string
		ch   VisibilityChange
		want string
	}{
		{"held post released", VisibilityChange{Changed: true, PriorHidden: true, PriorReason: PostReviewHiddenReason}, "released"},
		{"scam hold released", VisibilityChange{Changed: true, PriorHidden: true, PriorReason: scam}, "released"},
		{"held post rejected", VisibilityChange{Changed: true, PriorHidden: true, PriorReason: PostReviewHiddenReason, Hidden: true, Reason: "rejected: fee"}, "rejected"},
		{"concurrent or repeated request", VisibilityChange{Changed: false, PriorHidden: true, PriorReason: PostReviewHiddenReason}, ""},
		{"live post taken down", VisibilityChange{Changed: true, Hidden: true, Reason: "operator_removed"}, ""},
		{"removed post restored", VisibilityChange{Changed: true, PriorHidden: true, PriorReason: "operator_removed"}, ""},
		{"hold reason rewritten to another hold", VisibilityChange{Changed: true, PriorHidden: true, PriorReason: PostReviewHiddenReason, Hidden: true, Reason: scam}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, posterDecision(tc.ch))
		})
	}
}
