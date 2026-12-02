package backoff

import (
	"testing"
	"time"
)

func TestExponential(t *testing.T) {
	cases := []struct {
		name        string
		base, limit time.Duration
		attempt     int
		want        time.Duration
	}{
		{"attempt zero is the first", 15 * time.Second, 30 * time.Minute, 0, 15 * time.Second},
		{"negative attempt is the first", 15 * time.Second, 30 * time.Minute, -3, 15 * time.Second},
		{"first", 15 * time.Second, 30 * time.Minute, 1, 15 * time.Second},
		{"doubles", 15 * time.Second, 30 * time.Minute, 2, 30 * time.Second},
		{"doubles again", 15 * time.Second, 30 * time.Minute, 3, time.Minute},
		{"capped", 15 * time.Second, 30 * time.Minute, 10, 30 * time.Minute},
		{"huge attempt stays capped", 15 * time.Second, 30 * time.Minute, 1_000_000, 30 * time.Minute},
		{"huge cap does not overflow", time.Second, time.Duration(1 << 62), 200, time.Duration(1 << 62)},
		{"zero limit means no delay", 15 * time.Second, 0, 3, 0},
		{"negative limit means no delay", 15 * time.Second, -time.Minute, 3, 0},
		{"zero base", 0, time.Minute, 5, 0},
		{"base above limit", time.Hour, time.Minute, 1, time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Exponential(tc.base, tc.limit, tc.attempt); got != tc.want {
				t.Errorf("Exponential(%s, %s, %d) = %s, want %s", tc.base, tc.limit, tc.attempt, got, tc.want)
			}
		})
	}
}

func pinRand(t *testing.T, f func(n int64) int64) {
	t.Helper()
	orig := int64N
	int64N = f
	t.Cleanup(func() { int64N = orig })
}

func TestJitter_Bounds(t *testing.T) {
	cases := []struct {
		name string
		draw func(n int64) int64
		d    time.Duration
		want time.Duration
	}{
		{"lowest draw is half", func(int64) int64 { return 0 }, 10 * time.Second, 5 * time.Second},
		{"highest draw is the full delay", func(n int64) int64 { return n - 1 }, 10 * time.Second, 10 * time.Second},
		{"odd nanoseconds keep the ceiling", func(n int64) int64 { return n - 1 }, 11, 11},
		{"odd nanoseconds floor", func(int64) int64 { return 0 }, 11, 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pinRand(t, tc.draw)
			if got := Jitter(tc.d); got != tc.want {
				t.Errorf("Jitter(%d) = %d, want %d", tc.d, got, tc.want)
			}
		})
	}
}

func TestJitter_TinyAndZero(t *testing.T) {
	for _, d := range []time.Duration{-time.Second, 0, 1} {
		if got := Jitter(d); got != d {
			t.Errorf("Jitter(%d) = %d, want unchanged", d, got)
		}
	}
}

func TestJitter_RealSourceStaysInRangeAndSpreads(t *testing.T) {
	const d = time.Minute
	seen := map[time.Duration]bool{}
	for range 2000 {
		got := Jitter(d)
		if got < d/2 || got > d {
			t.Fatalf("Jitter(%s) = %s, outside [%s, %s]", d, got, d/2, d)
		}
		seen[got] = true
	}
	if len(seen) < 100 {
		t.Fatalf("Jitter produced %d distinct delays in 2000 draws; retries would still align", len(seen))
	}
}

func TestJittered_NeverExceedsLimit(t *testing.T) {
	pinRand(t, func(n int64) int64 { return n - 1 })
	for attempt := 0; attempt < 100; attempt++ {
		if got := Jittered(time.Second, 15*time.Minute, attempt); got > 15*time.Minute {
			t.Fatalf("attempt %d: %s exceeds the limit", attempt, got)
		}
	}
}

func TestJittered_NonPositiveLimitIsImmediate(t *testing.T) {
	for _, limit := range []time.Duration{0, -time.Second} {
		for attempt := 0; attempt < 5; attempt++ {
			if got := Jittered(time.Second, limit, attempt); got != 0 {
				t.Errorf("Jittered(limit=%s, attempt=%d) = %s, want 0", limit, attempt, got)
			}
		}
	}
}
