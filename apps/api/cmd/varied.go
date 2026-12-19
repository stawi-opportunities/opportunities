package main

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Varied order of the feed's worldwide tier. Newest first alone shows one or
// two countries: whichever boards were crawled last fill the whole page. The
// varied order deals listings in rounds instead. A round holds at most one
// listing per country and one per employer, so the first page reads as many
// countries as were posted to this week, newest first. Listings older than
// variedWindow follow, newest first.
//
// It applies to the browse feed only: a query ranks by relevance and an
// explicit other sort keeps its exact order.

// variedWindow is how old a listing in the rounds may be, so variety never
// lifts a stale listing above a fresh one.
const variedWindow = 7 * 24 * time.Hour

const variedPrefix = "varied|"

// variedOrder is the order context of one varied listing: the start of its
// window, which a page cursor carries so later pages keep the same window.
type variedOrder struct {
	since time.Time
}

// newVariedOrder starts the window on a UTC day, so every request of a day
// shares one order.
func newVariedOrder(now time.Time) variedOrder {
	return variedOrder{since: now.UTC().Truncate(24 * time.Hour).Add(-variedWindow)}
}

// String is the cursor form, "varied|2026-12-12".
func (o variedOrder) String() string {
	return variedPrefix + o.since.Format(time.DateOnly)
}

// cursorVariedOrder is the varied order a cursor was cut from; false for a
// malformed cursor or one of another order.
func cursorVariedOrder(cursor string) (variedOrder, bool) {
	day, ok := strings.CutPrefix(cursorOrder(cursor), variedPrefix)
	if !ok {
		return variedOrder{}, false
	}
	since, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return variedOrder{}, false
	}
	return variedOrder{since: since}, true
}

// join deals the fresh listings that match where (the fragment after
// activePred(), whose arguments the page query already binds) into rounds.
// employer_turn counts an employer's listings worldwide; a listing's round is
// its place within its country, pushed back to its employer's turn. The
// window start is a formatted date, so it is safe as a literal.
func (o variedOrder) join(where string) string {
	return `
	          LEFT JOIN (
	            SELECT fresh_id, GREATEST(employer_turn, row_number() OVER (
	                     PARTITION BY fresh_country ORDER BY employer_turn, fresh_posted DESC, fresh_id)) AS round
	            FROM (
	              SELECT canonical_id AS fresh_id, country AS fresh_country, posted_at AS fresh_posted,
	                     row_number() OVER (PARTITION BY COALESCE(company_key, canonical_id)
	                                        ORDER BY posted_at DESC, canonical_id) AS employer_turn
	              FROM opportunities
	              WHERE ` + activePred() + where + `
	                AND posted_at >= '` + o.since.Format(time.RFC3339) + `'::timestamptz
	            ) fresh
	          ) dealt ON dealt.fresh_id = canonical_id`
}

// keys is the order: the round, then plain recency. Listings outside the
// window share one last round.
func (o variedOrder) keys() []sortKey {
	round := sortKey{expr: "COALESCE(dealt.round, " + strconv.Itoa(math.MaxInt32) + ")::int", typ: "int"}
	return append([]sortKey{round}, browseKeys("recent")...)
}
