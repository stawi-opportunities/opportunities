package main

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// Local-first default listing. The unfiltered listing (no query, no filter
// but the listing kind, the default newest-first sort) puts listings in the
// visitor's country first, whichever country that is, among listings posted
// in the last localFirstWindow. Everything else follows newest first,
// wherever it is, so a stale local listing never buries a fresh one for
// long. A visitor whose country is unknown gets the plain newest-first
// order. Any query, filter or other sort keeps its exact order.
//
// The visitor's country comes from the near URL parameter, never from a
// request header: Cloudflare keys its cache on the URL and ignores Vary, so
// a header-dependent public response would serve one visitor's order to
// everyone. The site's list Function sets near from CF-IPCountry. nearBucket
// accepts ISO country codes only, so one listing page has at most one entry
// per country (about 250) plus one for unknown visitors, and an edge
// location holds just the few countries it serves.

// localFirstWindow is how far back the geographic tiers reach. A week keeps
// a visitor's first page local on any day with local postings, and lets
// nothing older than a week outrank a listing posted today.
const localFirstWindow = 7 * 24 * time.Hour

// nearBucket is the visitor-country bucket of a raw ISO-3166 alpha-2 code
// (the CF-IPCountry value or the near parameter): the code itself for a
// country, "" for anything else (Cloudflare's XX unknown and T1 Tor,
// malformed input), which gets the plain newest-first order.
func nearBucket(raw string) string {
	cc := strings.ToUpper(strings.TrimSpace(raw))
	if len(cc) != 2 || locale.CountryCode(cc) != cc {
		return ""
	}
	return cc
}

// isDefaultBrowse reports whether a listing request gets the local-first
// order: no text query, no filter but the listing kind, newest-first sort.
func isDefaultBrowse(q string, filter []map[string]any, sort string) bool {
	if q != "" || (sort != "" && sort != "recent") {
		return false
	}
	for _, f := range filter {
		eq, ok := f["equals"].(map[string]any)
		if len(f) != 1 || !ok || len(eq) != 1 {
			return false
		}
		if _, isKind := eq["kind"]; !isKind {
			return false
		}
	}
	return true
}

// localFirst is the order context of one local-first listing: the visitor
// bucket and the start of the window. Both are part of the sort expression,
// so a page cursor carries them and resumes the order it was cut from.
type localFirst struct {
	near  string
	since time.Time
}

// newLocalFirst starts the window localFirstWindow before the UTC day of
// now, so every request of a day shares one order (and one cache entry).
func newLocalFirst(near string, now time.Time) localFirst {
	day := now.UTC().Truncate(24 * time.Hour)
	return localFirst{near: nearBucket(near), since: day.Add(-localFirstWindow)}
}

const localFirstDate = "2006-01-02"

// String is the cursor form, "KE|2026-12-03"; "" for the plain order.
func (o localFirst) String() string {
	if o.near == "" {
		return ""
	}
	return o.near + "|" + o.since.Format(localFirstDate)
}

func parseLocalFirst(s string) (localFirst, bool) {
	near, day, ok := strings.Cut(s, "|")
	if !ok || near == "" || nearBucket(near) != near {
		return localFirst{}, false
	}
	since, err := time.Parse(localFirstDate, day)
	if err != nil {
		return localFirst{}, false
	}
	return localFirst{near: near, since: since.UTC()}, true
}

// cursorOrder is the order context a cursor was cut from; "" for a plain
// order or a malformed cursor.
func cursorOrder(cursor string) string {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return ""
	}
	var c cursorWire
	if err := json.Unmarshal(raw, &c); err != nil {
		return ""
	}
	return c.Order
}

// cursorLocalFirst is the local-first order a cursor was cut from; false
// for a malformed cursor or one of another order.
func cursorLocalFirst(cursor string) (localFirst, bool) {
	return parseLocalFirst(cursorOrder(cursor))
}

// plainCursor is the plain recency cursor that resumes where cursor stopped,
// for a cursor not cut from an order the listings have today: a plain one, or
// one of an earlier release whose leading tier means something else now. False
// for a cursor of a current order and for a malformed one.
func plainCursor(cursor string) (string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", false
	}
	var c cursorWire
	if err := json.Unmarshal(raw, &c); err != nil {
		return "", false
	}
	recent := browseKeys("recent")
	sig := orderSignature(recent, "", "")
	if c.Sig == sig {
		return cursor, true
	}
	current := []sortKey(nil)
	if lf, ok := parseLocalFirst(c.Order); ok {
		current = lf.keys()
	} else if v, ok := cursorVariedOrder(cursor); ok {
		current = v.keys()
	}
	if c.Order == "" || len(c.Values) != len(recent)+1 || c.Sig == orderSignature(current, "", "") {
		return "", false
	}
	out, err := json.Marshal(cursorWire{Sig: sig, Values: c.Values[1:]})
	if err != nil {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(out), true
}

// keys is the order: the tier, then the plain recency order. The tier is
// 0 for listings in the visitor's country posted inside the window and 1
// for everything else. near is a validated country code and since a
// formatted date, so they are safe as literals; literals put them in the
// order signature.
func (o localFirst) keys() []sortKey {
	recent := browseKeys("recent")
	if o.near == "" {
		return recent
	}
	tier := sortKey{
		expr: "(CASE WHEN country = '" + o.near + "' AND posted_at >= '" + o.since.Format(time.RFC3339) +
			"'::timestamptz THEN 0 ELSE 1 END)",
		typ: "int",
	}
	return append([]sortKey{tier}, recent...)
}

// offsetPaged reports whether a request pages by number (offset=N, or a
// decimal cursor from clients of the old API; see pageParams), even N = 0.
// Such requests keep plain recency: an offset carries neither the visitor
// bucket nor the window, which moves at UTC midnight, so local-first offset
// pages could skip or repeat rows.
func offsetPaged(qs url.Values) bool {
	if after, _ := pageParams(qs); after != "" {
		return false // a keyset cursor wins over offset (pageParams)
	}
	for _, key := range []string{"offset", "cursor"} {
		if n, err := strconv.Atoi(strings.TrimSpace(qs.Get(key))); err == nil && n >= 0 {
			return true
		}
	}
	return false
}
