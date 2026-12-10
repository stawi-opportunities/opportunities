package jobqueue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRetentionPolicy_Verdict(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	p := DefaultRetentionPolicy()

	cases := []struct {
		name       string
		posted     *time.Time
		firstSeen  time.Time
		lastSeen   time.Time
		deadline   *time.Time
		source     string
		wantReason string
	}{
		{name: "fresh posting stays live", posted: ago(10 * day), firstSeen: now.Add(-10 * day), lastSeen: now.Add(-20 * day)},
		{name: "old posting not seen lately expires", posted: ago(121 * day), firstSeen: now.Add(-121 * day), lastSeen: now.Add(-15 * day), wantReason: RetentionAged},
		{name: "exactly at max age stays live", posted: ago(120 * day), firstSeen: now.Add(-120 * day), lastSeen: now.Add(-30 * day)},
		{name: "old posting re-confirmed by a recent crawl stays live", posted: ago(200 * day), firstSeen: now.Add(-200 * day), lastSeen: now.Add(-1 * day)},
		{name: "re-confirmed at the window edge stays live", posted: ago(200 * day), firstSeen: now.Add(-200 * day), lastSeen: now.Add(-14 * day)},
		{name: "re-confirmation just outside the window expires", posted: ago(200 * day), firstSeen: now.Add(-200 * day), lastSeen: now.Add(-14*day - time.Second), wantReason: RetentionAged},
		{name: "a 2021 posting still on its board expires", posted: ago(1782 * day), firstSeen: now.Add(-3 * day), lastSeen: now, wantReason: RetentionCeiling},
		{name: "just past the ceiling expires though re-confirmed", posted: ago(365*day + time.Second), firstSeen: now.Add(-30 * day), lastSeen: now, wantReason: RetentionCeiling},
		{name: "at the ceiling stays live when re-confirmed", posted: ago(365 * day), firstSeen: now.Add(-30 * day), lastSeen: now},
		{name: "no posted date ages from first seen", firstSeen: now.Add(-130 * day), lastSeen: now.Add(-20 * day), wantReason: RetentionAged},
		{name: "no posted date, first seen lately, stays live", firstSeen: now.Add(-100 * day), lastSeen: now.Add(-20 * day)},
		{name: "no posted date, listed for over the ceiling, expires", firstSeen: now.Add(-400 * day), lastSeen: now, wantReason: RetentionCeiling},
		{name: "a deadline decides instead", posted: ago(1000 * day), firstSeen: now.Add(-1000 * day), lastSeen: now.Add(-200 * day), deadline: ago(-5 * day)},
		{name: "employer posts keep their own lifecycle", posted: ago(1000 * day), firstSeen: now.Add(-1000 * day), lastSeen: now.Add(-200 * day), source: EmployerSourceID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := p.Verdict(RetentionFacts{PostedAt: tc.posted, FirstSeenAt: tc.firstSeen, LastSeenAt: tc.lastSeen, Deadline: tc.deadline, SourceID: tc.source}, now)
			require.Equal(t, tc.wantReason, got)
		})
	}
}

func TestRetentionPolicy_Normalised(t *testing.T) {
	day := 24 * time.Hour
	cases := []struct {
		name string
		in   RetentionPolicy
		want RetentionPolicy
	}{
		{name: "zero max age disables", in: RetentionPolicy{}, want: RetentionPolicy{}},
		{name: "negative values clear", in: RetentionPolicy{MaxAge: 120 * day, ReconfirmWindow: -1, Ceiling: -1}, want: RetentionPolicy{MaxAge: 120 * day}},
		{name: "a ceiling below max age is raised to it", in: RetentionPolicy{MaxAge: 120 * day, Ceiling: 30 * day}, want: RetentionPolicy{MaxAge: 120 * day, Ceiling: 120 * day}},
		{name: "a window over max age is capped at it", in: RetentionPolicy{MaxAge: 120 * day, ReconfirmWindow: 200 * day}, want: RetentionPolicy{MaxAge: 120 * day, ReconfirmWindow: 120 * day}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.in.normalised())
		})
	}
}

func TestRetentionPolicy_DisabledExpiresNothing(t *testing.T) {
	now := time.Now()
	old := now.Add(-5000 * 24 * time.Hour)
	require.Empty(t, RetentionPolicy{}.Verdict(RetentionFacts{PostedAt: &old, FirstSeenAt: old, LastSeenAt: old}, now))
	sql, args := RetentionPolicy{}.ExpiredSQL("o", now)
	require.Equal(t, "false", sql)
	require.Empty(t, args)
}
