package pdfadverts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseClosingDate(t *testing.T) {
	loc, err := time.LoadLocation("Africa/Johannesburg")
	require.NoError(t, err)
	at := func(y int, m time.Month, d, h, mi int) time.Time { return time.Date(y, m, d, h, mi, 0, 0, loc) }
	cases := []struct {
		in   string
		want time.Time
		ok   bool
	}{
		{"Friday, 11 December 2026 at 23h59", at(2026, 12, 11, 23, 59), true},
		{"11 December 2026 at 16:00 (walk-in) and 23:59 (online)", at(2026, 12, 11, 16, 0), true},
		{"21 December 2026, 16:00. No late applications", at(2026, 12, 21, 16, 0), true},
		{"11 December 2026", at(2026, 12, 11, 23, 59), true},
		{"11 December 2026 at 12:00 pm (Midday)", at(2026, 12, 11, 12, 0), true},
		{"on or before 7th September, 2026 at 3:30pm", at(2026, 9, 7, 15, 30), true},
		{"29th May, 2026 at 3:30 p.m.", at(2026, 5, 29, 15, 30), true},
		{"not later than 16th November 2026.", at(2026, 11, 16, 23, 59), true},
		{"December 11, 2026", at(2026, 12, 11, 23, 59), true},
		{"Sept 3 2026", at(2026, 9, 3, 23, 59), true},
		{"closing 05/01/2027", at(2027, 1, 5, 23, 59), true},
		{"1st of May 2026 at 10.00 am", at(2026, 5, 1, 10, 0), true},
		{"12:00 am 1 May 2026", at(2026, 5, 1, 23, 59), true},
		{"31 June 2026", time.Time{}, false},
		{"13/13/2026", time.Time{}, false},
		{"as soon as possible", time.Time{}, false},
		{"1–3 years of relevant experience", time.Time{}, false},
		{"", time.Time{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := parseClosingDate(tc.in, loc)

			require.Equal(t, tc.ok, ok)
			require.True(t, tc.want.Equal(got), "got %v, want %v", got, tc.want)
		})
	}
}

// The earliest date in the text wins, whichever form it is written in.
func TestParseClosingDate_EarliestFormWins(t *testing.T) {
	got, ok := parseClosingDate("05/01/2027, extended from 20 December 2026", time.UTC)

	require.True(t, ok)
	require.Equal(t, time.Date(2027, 1, 5, 23, 59, 0, 0, time.UTC), got)
}
