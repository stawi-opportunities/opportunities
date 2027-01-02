package applications

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestInterviewInviteDedupeKey(t *testing.T) {
	t.Parallel()
	at := time.Date(2027, 1, 5, 9, 30, 0, 0, time.UTC)
	atLater := at.Add(2 * time.Hour)

	byEventA := InterviewInviteDedupeKey("app-1", &at, "thread-1", "sig-1")
	require.Equal(t, byEventA, InterviewInviteDedupeKey("app-1", &at, "thread-2", "sig-2"),
		"same application and event time dedupes across duplicate detections and threads")
	require.NotEqual(t, byEventA, InterviewInviteDedupeKey("app-1", &atLater, "thread-1", "sig-1"),
		"a rescheduled event time is a new revision")
	require.NotEqual(t, byEventA, InterviewInviteDedupeKey("app-2", &at, "thread-1", "sig-1"),
		"different applications never share a notice key")

	byThreadA := InterviewInviteDedupeKey("app-1", nil, "thread-1", "sig-1")
	require.Equal(t, byThreadA, InterviewInviteDedupeKey("app-1", nil, "thread-1", "sig-2"),
		"without an event time, messages in the same thread dedupe")
	require.NotEqual(t, byThreadA, InterviewInviteDedupeKey("app-1", nil, "thread-2", "sig-1"))

	bySignal := InterviewInviteDedupeKey("app-1", nil, "", "sig-1")
	require.Equal(t, "interview_invite:app-1:signal:sig-1", bySignal)
	require.NotEqual(t, bySignal, InterviewInviteDedupeKey("app-1", nil, "", "sig-2"))
}

func TestIsTerminalTrackerApplication(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		stage  string
		status Status
		want   bool
	}{
		{"active submitted", "", StatusSubmitted, false},
		{"active interview stage", string(SeekerInterview), StatusInterview, false},
		{"rejected status", "", StatusRejected, true},
		{"withdrawn status", "", StatusWithdrawn, true},
		{"candidate rejected stage", string(SeekerNotSelected), StatusSubmitted, true},
		{"candidate hired stage", string(SeekerHired), StatusSubmitted, true},
		{"legacy rejected alias", "rejected", StatusSubmitted, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, IsTerminalTrackerApplication(tc.stage, tc.status))
		})
	}
}
