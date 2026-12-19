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

// variedOrder is the order context of one varied listing: when its first
// page was read. A page cursor carries it, so later pages deal the same
// listings: one that arrives in between joins after the rounds and moves no
// listing to another page.
type variedOrder struct {
	at time.Time
}

func newVariedOrder(now time.Time) variedOrder {
	return variedOrder{at: now.UTC().Truncate(time.Microsecond)}
}

// String is the cursor form, "varied|2026-12-19T15:04:05.123456Z".
func (o variedOrder) String() string {
	return variedPrefix + o.at.Format(time.RFC3339Nano)
}

// cursorVariedOrder is the varied order a cursor was cut from; false for a
// malformed cursor or one of another order.
func cursorVariedOrder(cursor string) (variedOrder, bool) {
	raw, ok := strings.CutPrefix(cursorOrder(cursor), variedPrefix)
	if !ok {
		return variedOrder{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || at.Year() < 2000 { // a forged date PostgreSQL may refuse
		return variedOrder{}, false
	}
	return newVariedOrder(at), true
}

// join deals the fresh listings that match where (the fragment after
// activePred(), whose arguments the page query already binds) into rounds.
// employer_turn counts an employer's listings worldwide; a listing's round is
// its place within its country, pushed back to its employer's turn. The
// bounds are formatted times, so they are safe as literals.
func (o variedOrder) join(where string) string {
	literal := func(t time.Time) string { return `'` + t.Format(time.RFC3339Nano) + `'::timestamptz` }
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
	                AND posted_at >= ` + literal(o.at.Add(-variedWindow)) + `
	                AND first_seen_at <= ` + literal(o.at) + `
	            ) fresh
	          ) dealt ON dealt.fresh_id = canonical_id`
}

// keys is the order: the round, then plain recency. Listings outside the
// window share one last round.
func (o variedOrder) keys() []sortKey {
	round := sortKey{expr: "COALESCE(dealt.round, " + strconv.Itoa(math.MaxInt32) + ")::int", typ: "int"}
	return append([]sortKey{round}, browseKeys("recent")...)
}
