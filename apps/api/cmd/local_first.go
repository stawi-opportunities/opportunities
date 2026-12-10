package main

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/market"
)

// Local-first default listing. The unfiltered listing (no query, no filter
// but the listing kind, the default newest-first sort) puts listings in the
// visitor's country first, then the rest of Africa, then everywhere else,
// among listings posted in the last localFirstWindow. Older listings follow
// in plain recency order whatever their country, so a stale local listing
// never buries a fresh one for long. Any query, filter or other sort keeps
// its exact order.
//
// The visitor's country comes from the near URL parameter, never from a
// request header: Cloudflare keys its cache on the URL and ignores Vary, so
// a header-dependent public response would serve one visitor's order to
// everyone. The site's list Function sets near from CF-IPCountry, bucketed
// by nearBucket so the edge keeps one entry per African country plus one
// for everyone else.

// localFirstWindow is how far back the geographic tiers reach. A week keeps
// a visitor's first page local on any day with local postings, and lets
// nothing older than a week outrank a listing posted today.
const localFirstWindow = 7 * 24 * time.Hour

// africanSQLList is the SQL IN list of every African country code
// (market.AfricaCountries, the one list of African countries).
var africanSQLList = func() string {
	codes := market.AfricaCountries()
	quoted := make([]string, len(codes))
	for i, c := range codes {
		quoted[i] = "'" + c + "'"
	}
	return strings.Join(quoted, ",")
}()

// nearBucket is the visitor-country bucket of a raw ISO-3166 alpha-2 code
// (the CF-IPCountry value or the near parameter): the code itself for an
// African country, "" for anything else (another country, Cloudflare's XX
// unknown and T1 Tor, malformed input), which gets the generic Africa-first
// order.
func nearBucket(raw string) string {
	cc := strings.ToUpper(strings.TrimSpace(raw))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
		return ""
	}
	if !market.IsAfrica(cc) {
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

// String is the cursor form, "KE|2026-12-03" ("|2026-12-03" generic).
func (o localFirst) String() string {
	return o.near + "|" + o.since.Format(localFirstDate)
}

func parseLocalFirst(s string) (localFirst, bool) {
	near, day, ok := strings.Cut(s, "|")
	if !ok || (near != "" && nearBucket(near) != near) {
		return localFirst{}, false
	}
	since, err := time.Parse(localFirstDate, day)
	if err != nil {
		return localFirst{}, false
	}
	return localFirst{near: near, since: since.UTC()}, true
}

// cursorLocalFirst is the local-first order a cursor was cut from; false
// for a malformed cursor or one of another order.
func cursorLocalFirst(cursor string) (localFirst, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return localFirst{}, false
	}
	var c cursorWire
	if err := json.Unmarshal(raw, &c); err != nil || c.Order == "" {
		return localFirst{}, false
	}
	return parseLocalFirst(c.Order)
}

// keys is the order: the tier, then the plain recency order. The tier is
// 0 for the visitor's country, 1 for the rest of Africa, 2 elsewhere, for
// listings posted inside the window; 3 for everything older (and undated).
// near is a validated African code and since a formatted date, so they are
// safe as literals; literals put them in the order signature.
func (o localFirst) keys() []sortKey {
	geo := "CASE "
	if o.near != "" {
		geo += "WHEN country = '" + o.near + "' THEN 0 "
	}
	geo += "WHEN country IN (" + africanSQLList + ") THEN 1 ELSE 2 END"
	tier := sortKey{
		expr: "(CASE WHEN posted_at >= '" + o.since.Format(time.RFC3339) + "'::timestamptz THEN " + geo + " ELSE 3 END)",
		typ:  "int",
	}
	return append([]sortKey{tier}, browseKeys("recent")...)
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
