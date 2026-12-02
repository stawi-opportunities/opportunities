package leasedoutbox

import (
	"testing"
	"time"
)

func TestBackoff_DoublesPerAttemptUpToTheCapWithJitter(t *testing.T) {
	cases := []struct {
		attempts int
		exp      time.Duration // the un-jittered exponential delay
	}{
		{0, 15 * time.Second},
		{1, 15 * time.Second},
		{2, 30 * time.Second},
		{3, time.Minute},
		{10, 30 * time.Minute},
		{1000, 30 * time.Minute},
	}
	for _, tc := range cases {
		for range 200 {
			got := Backoff(15*time.Second, 30*time.Minute, tc.attempts)
			if got < tc.exp/2 || got > tc.exp {
				t.Fatalf("Backoff(attempts=%d) = %s, want within [%s, %s]", tc.attempts, got, tc.exp/2, tc.exp)
			}
		}
	}
}

func TestBackoff_SpreadsRowsThatFailedTogether(t *testing.T) {
	seen := map[time.Duration]bool{}
	for range 200 {
		seen[Backoff(15*time.Second, 30*time.Minute, 4)] = true
	}
	if len(seen) < 20 {
		t.Fatalf("200 rows on the same attempt got %d distinct delays; they would retry in lockstep", len(seen))
	}
}

// A zero limit keeps its old meaning: retry at once, never an unbounded wait.
func TestBackoff_ZeroLimitRetriesImmediately(t *testing.T) {
	for _, attempts := range []int{0, 1, 5, 1000} {
		if got := Backoff(15*time.Second, 0, attempts); got != 0 {
			t.Fatalf("Backoff(limit=0, attempts=%d) = %s, want 0", attempts, got)
		}
	}
}
