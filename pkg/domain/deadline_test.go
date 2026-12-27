package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

type deadlineCase struct {
	name     string
	deadline string // "" = none stated
	now      string
	open     bool
}

// Shared with the integration test, which runs the SQL form over them.
var deadlineCases = []deadlineCase{
	{"no deadline", "", "2026-12-27T12:00:00Z", true},
	{"date only, the day before", "2026-12-27T00:00:00Z", "2026-12-26T23:59:59Z", true},
	{"date only, first instant of its day", "2026-12-27T00:00:00Z", "2026-12-27T00:00:00Z", true},
	{"date only, midday", "2026-12-27T00:00:00Z", "2026-12-27T12:00:00Z", true},
	{"date only, last instant of its day", "2026-12-27T00:00:00Z", "2026-12-27T23:59:59.999999Z", true},
	{"date only, the next midnight", "2026-12-27T00:00:00Z", "2026-12-28T00:00:00Z", false},
	{"date only, long past", "2026-12-01T00:00:00Z", "2026-12-27T12:00:00Z", false},
	{"timed, one microsecond before", "2026-12-27T15:30:00Z", "2026-12-27T15:29:59.999999Z", true},
	{"timed, at the instant", "2026-12-27T15:30:00Z", "2026-12-27T15:30:00Z", false},
	{"timed, later that day", "2026-12-27T15:30:00Z", "2026-12-27T18:00:00Z", false},
	{"timed, just after midnight", "2026-12-27T00:00:01Z", "2026-12-27T00:00:01Z", false},
	{"midnight in Nairobi is a time of day", "2026-12-28T00:00:00+03:00", "2026-12-27T21:00:00Z", false},
	{"midnight UTC written with an offset", "2026-12-27T03:00:00+03:00", "2026-12-27T12:00:00Z", true},
}

func (c deadlineCase) times(t *testing.T) (*time.Time, time.Time) {
	t.Helper()
	now, err := time.Parse(time.RFC3339Nano, c.now)
	require.NoError(t, err)
	if c.deadline == "" {
		return nil, now
	}
	d, err := time.Parse(time.RFC3339Nano, c.deadline)
	require.NoError(t, err)
	return &d, now
}

func TestDeadlineOpen(t *testing.T) {
	for _, tc := range deadlineCases {
		t.Run(tc.name, func(t *testing.T) {
			d, now := tc.times(t)
			require.Equal(t, tc.open, domain.DeadlineOpen(d, now))
		})
	}
}

// A deadline that is an instant closes at it, even at midnight UTC.
func TestExactDeadline(t *testing.T) {
	midnight := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	d := domain.ExactDeadline(midnight)
	require.True(t, domain.DeadlineOpen(&d, midnight.Add(-time.Second)))
	require.False(t, domain.DeadlineOpen(&d, midnight))

	timed := midnight.Add(time.Second)
	require.Equal(t, timed, domain.ExactDeadline(timed), "other instants are stored as they are")
}
