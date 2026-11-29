package matching_test

import (
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestShouldSendDigest(t *testing.T) {
	t.Parallel()
	// 2026-07-13 is a Monday.
	monday := time.Date(2026, 7, 13, 9, 0, 0, 0, time.UTC)
	tuesday := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)
	morning := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)   // [8,10)
	midday := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)   // outside windows
	evening := time.Date(2026, 7, 14, 17, 30, 0, 0, time.UTC) // [17,19)

	onWeekly := matching.DigestPrefs{EmailDigest: "weekly", WeeklySummary: true, CommEmail: true}
	onDaily := matching.DigestPrefs{EmailDigest: "daily", WeeklySummary: true, CommEmail: true}
	onTwice := matching.DigestPrefs{EmailDigest: "twice_daily", WeeklySummary: true, CommEmail: true}
	off := matching.DigestPrefs{EmailDigest: "off", WeeklySummary: true, CommEmail: true}
	noSummary := matching.DigestPrefs{EmailDigest: "weekly", WeeklySummary: false, CommEmail: true}
	noEmail := matching.DigestPrefs{EmailDigest: "weekly", WeeklySummary: true, CommEmail: false}

	cases := []struct {
		name    string
		prefs   matching.DigestPrefs
		cadence string
		now     time.Time
		want    bool
	}{
		{"weekly auto monday", onWeekly, "auto", monday, true},
		{"weekly auto tuesday", onWeekly, "auto", tuesday, false},
		{"daily auto any day", onDaily, "auto", tuesday, true},
		{"twice_daily auto morning", onTwice, "auto", morning, true},
		{"twice_daily auto midday", onTwice, "auto", midday, false},
		{"twice_daily auto evening", onTwice, "auto", evening, true},
		{"off never", off, "auto", monday, false},
		{"summary off never", noSummary, "auto", monday, false},
		{"comm email off never", noEmail, "auto", monday, false},
		{"force daily only daily", onDaily, "daily", tuesday, true},
		{"force daily skips weekly", onWeekly, "daily", monday, false},
		{"force twice_daily only twice", onTwice, "twice_daily", midday, true},
		{"force twice_daily skips daily", onDaily, "twice_daily", morning, false},
		{"force weekly only weekly", onWeekly, "weekly", tuesday, true},
		{"force weekly skips daily", onDaily, "weekly", monday, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := matching.ShouldSendDigest(tc.prefs, tc.cadence, tc.now, time.UTC, time.Monday)
			if got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestNormalizeAndWeekday(t *testing.T) {
	t.Parallel()
	if matching.NormalizeDigestCadence("") != matching.DigestWeekly {
		t.Fatal("empty → weekly")
	}
	if matching.NormalizeDigestCadence("twice_daily") != matching.DigestTwiceDaily {
		t.Fatal("twice_daily")
	}
	if matching.NormalizeDigestCadence("twice-daily") != matching.DigestTwiceDaily {
		t.Fatal("twice-daily → twice_daily")
	}
	if matching.NormalizeDigestCadence("bidaily") != matching.DigestTwiceDaily {
		t.Fatal("bidaily → twice_daily")
	}
	if matching.ParseWeekday("friday") != time.Friday {
		t.Fatal("friday")
	}
	if matching.LoadLocationOrUTC("Not/AZone") != time.UTC {
		t.Fatal("bad zone → UTC")
	}
}

// The digest cron fires hourly; last_digest_at keeps each cadence to its
// period and makes a retried run a no-op.
func TestShouldSendDigest_LastSentGate(t *testing.T) {
	t.Parallel()
	monday := time.Date(2026, 7, 13, 9, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { v := monday.Add(-d); return &v }
	with := func(digest string, last *time.Time) matching.DigestPrefs {
		return matching.DigestPrefs{EmailDigest: digest, WeeklySummary: true, CommEmail: true, LastSentAt: last}
	}
	cases := []struct {
		name    string
		prefs   matching.DigestPrefs
		cadence string
		want    bool
	}{
		{"daily never sent", with("daily", nil), "auto", true},
		{"daily sent an hour ago (next hourly fire)", with("daily", ago(time.Hour)), "auto", false},
		{"daily sent 19h59m ago", with("daily", ago(20*time.Hour-time.Minute)), "auto", false},
		{"daily sent 20h ago", with("daily", ago(20*time.Hour)), "auto", true},
		{"daily forced mode still gated", with("daily", ago(time.Hour)), "daily", false},
		{"weekly sent an hour ago on the weekday", with("weekly", ago(time.Hour)), "auto", false},
		{"weekly sent 6 days ago", with("weekly", ago(6*24*time.Hour)), "auto", false},
		{"weekly sent 6.5 days ago", with("weekly", ago(156*time.Hour)), "auto", true},
		{"weekly forced mode still gated", with("weekly", ago(24*time.Hour)), "weekly", false},
		{"twice_daily sent an hour ago in window", with("twice_daily", ago(time.Hour)), "twice_daily", false},
		{"twice_daily sent 6h ago", with("twice_daily", ago(6*time.Hour)), "twice_daily", true},
		{"retry minutes later", with("daily", ago(2*time.Minute)), "auto", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := matching.ShouldSendDigest(tc.prefs, tc.cadence, monday, time.UTC, time.Monday); got != tc.want {
				t.Fatalf("ShouldSendDigest = %v, want %v", got, tc.want)
			}
		})
	}
}
