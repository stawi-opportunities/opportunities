package applications

import "testing"

func TestCanonicalSeekerStage(t *testing.T) {
	t.Parallel()
	cases := map[string]SeekerStage{
		"applied":      SeekerApplied,
		"in_review":    SeekerInReview,
		"responded":    SeekerInReview,
		"screen":       SeekerInReview,
		"interview":    SeekerInterview,
		"offer":        SeekerOffer,
		"hired":        SeekerHired,
		"not_selected": SeekerNotSelected,
		"rejected":     SeekerNotSelected,
		"withdrawn":    SeekerWithdrawn,
	}
	for raw, want := range cases {
		got, ok := CanonicalSeekerStage(raw)
		if !ok || got != want {
			t.Errorf("CanonicalSeekerStage(%q) = %q, %v; want %q, true", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "submitted", "promoted", "new"} {
		if _, ok := CanonicalSeekerStage(raw); ok {
			t.Errorf("CanonicalSeekerStage(%q) unexpectedly valid", raw)
		}
	}
}

func TestCanonicalTrackerStage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		seeker string
		status Status
		want   SeekerStage
	}{
		{"offer", StatusRejected, SeekerOffer},
		{"", StatusSubmitted, SeekerApplied},
		{"", StatusScreening, SeekerInReview},
		{"", StatusInterview, SeekerInterview},
		{"", StatusOffer, SeekerOffer},
		{"", StatusAccepted, SeekerHired},
		{"", StatusRejected, SeekerNotSelected},
		{"", StatusWithdrawn, SeekerWithdrawn},
		{"responded", StatusNew, SeekerInReview},
	}
	for _, tc := range cases {
		if got := CanonicalTrackerStage(tc.seeker, tc.status); got != tc.want {
			t.Errorf("CanonicalTrackerStage(%q, %q) = %q, want %q", tc.seeker, tc.status, got, tc.want)
		}
	}
}

func TestHireStageToStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		stage, status string
		wantStatus    Status
		wantStage     string
	}{
		{"applied", "active", StatusSubmitted, "applied"},
		{"screen", "active", StatusScreening, "screen"},
		{"interview", "active", StatusInterview, "interview"},
		{"offer", "active", StatusOffer, "offer"},
		{"offer", "hired", StatusAccepted, "hired"},
		{"hired", "hired", StatusAccepted, "hired"},
		{"rejected", "rejected", StatusRejected, "rejected"},
		{"withdrawn", "withdrawn", StatusWithdrawn, "withdrawn"},
		{"unknown", "active", StatusSubmitted, "applied"},
	}
	for _, tc := range cases {
		gotStatus, gotStage := HireStageToStatus(tc.stage, tc.status)
		if gotStatus != tc.wantStatus || gotStage != tc.wantStage {
			t.Errorf("HireStageToStatus(%q,%q) = %q,%q want %q,%q", tc.stage, tc.status, gotStatus, gotStage, tc.wantStatus, tc.wantStage)
		}
	}
}
