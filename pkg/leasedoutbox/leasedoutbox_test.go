package leasedoutbox

import (
	"testing"
	"time"
)

func TestBackoff_DoublesPerAttemptUpToTheCap(t *testing.T) {
	cases := []struct {
		attempts int
		want     time.Duration
	}{
		{0, 15 * time.Second},
		{1, 15 * time.Second},
		{2, 30 * time.Second},
		{3, time.Minute},
		{10, 30 * time.Minute},
		{1000, 30 * time.Minute},
	}
	for _, tc := range cases {
		if got := Backoff(15*time.Second, 30*time.Minute, tc.attempts); got != tc.want {
			t.Errorf("Backoff(attempts=%d) = %s, want %s", tc.attempts, got, tc.want)
		}
	}
}
