package domain

import "time"

// The one rule for when a listing's deadline closes it. A deadline with no
// time of day is stored as midnight UTC and means "through that day"; one
// with a time of day closes at that instant. The web app applies the same
// rule (isClosed, ui/app/src/utils/deadline.ts).

const day = 24 * time.Hour

// DeadlineOpenSQL is DeadlineOpen as a SQL condition on the deadline column
// col ("deadline", "o.deadline"), at the statement's now(). A NULL deadline
// is open. The column is compared bare, never wrapped in a function, so
// indexes on it still serve the query.
func DeadlineOpenSQL(col string) string { return deadlineOpenSQL(col, "now()") }

// A midnight deadline still open at now is either ahead of it or today's.
func deadlineOpenSQL(col, now string) string {
	return "(" + col + " IS NULL OR " + col + " > " + now +
		" OR " + col + " = date_trunc('day', " + now + ", 'UTC'))"
}

// DeadlineOpen reports whether a listing with this deadline (nil: none
// stated) still takes applications at now.
func DeadlineOpen(deadline *time.Time, now time.Time) bool {
	return deadline == nil || now.Before(DeadlineClosesAt(*deadline))
}

// DeadlineClosesAt is the instant a listing with this deadline closes.
func DeadlineClosesAt(deadline time.Time) time.Time {
	if isUTCMidnight(deadline) {
		return deadline.Add(day)
	}
	return deadline
}

// ExactDeadline is how to store a deadline that is an instant even when it
// falls on midnight UTC (the end of a paid post): one microsecond earlier,
// PostgreSQL's precision, so it is not read as a whole day.
func ExactDeadline(t time.Time) time.Time {
	if isUTCMidnight(t) {
		return t.Add(-time.Microsecond)
	}
	return t
}

func isUTCMidnight(t time.Time) bool { return t.Equal(t.Truncate(day)) }
