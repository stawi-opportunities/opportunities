package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNearBucket_KeepsAnyCountry(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"Kenya", "KE", "KE"},
		{"lower case and spaces", " ng ", "NG"},
		{"South Africa", "ZA", "ZA"},
		{"United States", "US", "US"},
		{"Germany", "DE", "DE"},
		{"India", "in", "IN"},
		{"Brazil", "BR", "BR"},
		{"not a country", "ZZ", ""},
		{"a region, not a country", "EU", ""},
		{"empty", "", ""},
		{"Cloudflare unknown", "XX", ""},
		{"Cloudflare Tor", "T1", ""},
		{"one letter", "K", ""},
		{"three letters", "KEN", ""},
		{"digit", "K1", ""},
		{"non-ASCII", "KÉ", ""},
		{"SQL", "'; --", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, nearBucket(tc.in))
		})
	}
}

func TestIsDefaultBrowse_OnlyTheUnfilteredRecentListing(t *testing.T) {
	kind := map[string]any{"equals": map[string]any{"kind": "job"}}
	eq := func(col, v string) map[string]any { return map[string]any{"equals": map[string]any{col: v}} }
	cases := []struct {
		name   string
		q      string
		filter []map[string]any
		sort   string
		want   bool
	}{
		{"no filter, recent", "", nil, "recent", true},
		{"no filter, empty sort", "", nil, "", true},
		{"kind only (the /jobs/ page)", "", []map[string]any{kind}, "recent", true},
		{"query", "nurse", []map[string]any{kind}, "recent", false},
		{"country filter", "", []map[string]any{kind, eq("country", "KE")}, "recent", false},
		{"category filter", "", []map[string]any{kind, eq("categories", "data")}, "recent", false},
		{"employment type filter", "", []map[string]any{eq("employment_type", "full_time")}, "recent", false},
		{"salary range", "", []map[string]any{{"range": map[string]any{"amount_min": map[string]any{"gte": 10}}}}, "recent", false},
		{"other sort", "", []map[string]any{kind}, "closing_soon", false},
		{"quality sort", "", nil, "quality", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isDefaultBrowse(tc.q, tc.filter, tc.sort))
		})
	}
}

func TestNewLocalFirst_WindowStartsAtAUTCMidnight(t *testing.T) {
	now := time.Date(2026, 12, 10, 15, 4, 5, 0, time.FixedZone("EAT", 3*3600))
	o := newLocalFirst("KE", now)
	require.Equal(t, "KE", o.near)
	require.Equal(t, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), o.since,
		"7 days before the visitor's UTC day, so every request of a day shares one order")
	require.Equal(t, o.since, newLocalFirst("KE", now.Add(time.Hour)).since)
}

func TestLocalFirstKeys_TierThenRecency(t *testing.T) {
	o := newLocalFirst("KE", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	keys := o.keys()
	recent := browseKeys("recent")
	require.Len(t, keys, len(recent)+1, "one tier key in front of the recency order")
	require.Equal(t, recent, keys[1:], "within a tier the order is the plain recency order")
	tier := keys[0]
	require.Equal(t, "int", tier.typ)
	require.False(t, tier.desc, "tier 0 (visitor's country) first")
	require.Equal(t, "(CASE WHEN country = 'KE' AND posted_at >= '2026-12-03T00:00:00Z'::timestamptz THEN 0 ELSE 1 END)",
		tier.expr, "only the visitor's own country, inside the window, comes first")

	require.Contains(t, newLocalFirst("DE", time.Now()).keys()[0].expr, "country = 'DE'")
	unknown := newLocalFirst("", time.Now())
	require.Equal(t, recent, unknown.keys(), "no visitor country: newest first, no country preferred")
	require.Empty(t, unknown.String())
}

func TestLocalFirst_SignatureDiffersByBucketAndWindow(t *testing.T) {
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	sig := func(o localFirst) string { return orderSignature(o.keys(), "", "") }
	ke, ng, none := sig(newLocalFirst("KE", day)), sig(newLocalFirst("NG", day)), sig(newLocalFirst("", day))
	require.NotEqual(t, ke, ng)
	require.NotEqual(t, ke, none)
	require.NotEqual(t, ke, sig(newLocalFirst("KE", day.AddDate(0, 0, 1))))
	require.Equal(t, none, orderSignature(browseKeys("recent"), "", ""), "an unknown visitor pages the plain order")
}

func TestLocalFirst_CursorCarriesItsOrder(t *testing.T) {
	o := newLocalFirst("KE", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	keys := o.keys()
	sig := orderSignature(keys, "", "")
	ts := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	cur := encodeCursor(sig, o.String(), keys, []any{int64(0), ts, ts, "c-1"})

	got, ok := cursorLocalFirst(cur)
	require.True(t, ok)
	require.Equal(t, o, got)
	vals, err := decodeCursor(cur, orderSignature(got.keys(), "", ""), got.keys())
	require.NoError(t, err)
	require.Equal(t, int64(0), vals[0])

	_, ok = cursorLocalFirst(encodeCursor(sig, "", keys, []any{int64(0), ts, ts, "c-1"}))
	require.False(t, ok, "a cursor of another order carries none")
}

func TestCursorLocalFirst_RejectsATamperedOrder(t *testing.T) {
	craft := func(order string) string {
		raw, _ := json.Marshal(cursorWire{Sig: "x", Order: order, Values: []string{}})
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	for _, order := range []string{
		"ZZ|2026-12-03", "|2026-12-03", "KE|2026-13-03", "KE", "KE|2026-12-03|x", "'; DROP TABLE x; --|2026-12-03",
		"KE|2026-12-03'::timestamptz", "|", "",
	} {
		_, ok := cursorLocalFirst(craft(order))
		require.False(t, ok, "order %q", order)
	}
	_, ok := cursorLocalFirst("not base64 !!")
	require.False(t, ok)
	o, ok := cursorLocalFirst(craft("US|2026-12-03"))
	require.True(t, ok)
	require.Equal(t, "US", o.near)
	require.False(t, strings.ContainsAny(o.keys()[0].expr, ";\\"))
}

// A local-first cursor sent with a filter (an order it was not cut from)
// is refused like any other cursor of another order.
func TestDecodeCursor_LocalFirstCursorDoesNotResumeAFilteredOrder(t *testing.T) {
	o := newLocalFirst("KE", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	keys := o.keys()
	ts := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	cur := encodeCursor(orderSignature(keys, "", ""), o.String(), keys, []any{int64(0), ts, ts, "c-1"})
	plain := browseKeys("recent")
	_, err := decodeCursor(cur, orderSignature(plain, "", ""), plain)
	require.True(t, errors.Is(err, errBadCursor))
}

func TestOffsetPaged_NumericPagingIsExplicit(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		{"", false},
		{"kind=job&near=KE", false},
		{"cursor=eyJzIjoieCJ9", false},
		{"offset=0", true},
		{"offset=20", true},
		{"cursor=0", true},
		{"cursor=40", true},
		{"offset=", false},
		{"offset=abc", false},
		{"cursor=-1", false},
		// A keyset cursor wins over offset (pageParams): the order it carries.
		{"cursor=eyJzIjoieCJ9&offset=20", false},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			qs, err := url.ParseQuery(tc.query)
			require.NoError(t, err)
			require.Equal(t, tc.want, offsetPaged(qs))
		})
	}
}

// A tab open across the release that changed the order keeps paging.
func TestPlainCursor_ResumesCursorsOfEarlierOrders(t *testing.T) {
	recent := browseKeys("recent")
	posted := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	row := []any{posted, posted, "c-7"}
	want := encodeCursor(orderSignature(recent, "", ""), "", recent, row)

	earlier := append([]sortKey{{expr: "(CASE earlier tiers END)", typ: "int"}}, recent...)
	for _, order := range []string{"KE|2026-12-11", "|2026-12-11"} {
		got, ok := plainCursor(encodeCursor(orderSignature(earlier, "", ""), order, earlier, append([]any{int64(1)}, row...)))
		require.True(t, ok, order)
		require.Equal(t, want, got, order)
	}
	got, ok := plainCursor(want)
	require.True(t, ok, "the feed was plain recency before the varied order")
	require.Equal(t, want, got)

	lf, v := newLocalFirst("DE", posted), newVariedOrder(posted)
	for _, current := range []string{
		encodeCursor(orderSignature(lf.keys(), "", ""), lf.String(), lf.keys(), append([]any{int64(1)}, row...)),
		encodeCursor(orderSignature(v.keys(), "", ""), v.String(), v.keys(), append([]any{int64(1)}, row...)),
		"", "not a cursor", encodeCursor("other", "", recent, row),
	} {
		_, ok := plainCursor(current)
		require.False(t, ok, current)
	}
}
