package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Keyset paging. Every listing order ends with canonical_id, so it is a
// total order, and a page cursor carries the sort values of the last row
// returned. The next page is the rows strictly after that tuple: offset
// paging over orders that tie (posted_at is day-granular on most boards)
// repeated and skipped rows, and shifted under concurrent inserts.

// sortKey is one ORDER BY term. expr never yields NULL (NULLS LAST is
// folded into a COALESCE sentinel) so tuple comparisons are total.
type sortKey struct {
	expr string
	desc bool
	typ  string // timestamptz | float8 | int | text
}

// Sentinels that put NULLs last in either direction.
const (
	timeLow   = "'0001-01-01 00:00:00+00'::timestamptz"
	timeHigh  = "'9999-12-31 00:00:00+00'::timestamptz"
	floatLow  = "'-Infinity'::float8"
	floatHigh = "'Infinity'::float8"
)

func timeDescNullsLast(col string) sortKey {
	return sortKey{expr: "COALESCE(" + col + ", " + timeLow + ")", desc: true, typ: "timestamptz"}
}

func timeAscNullsLast(col string) sortKey {
	return sortKey{expr: "COALESCE(" + col + ", " + timeHigh + ")", typ: "timestamptz"}
}

func floatDescNullsLast(col string) sortKey {
	return sortKey{expr: "COALESCE(" + col + "::float8, " + floatLow + ")", desc: true, typ: "float8"}
}

// idKey is the unique final tiebreaker of every order.
var idKey = sortKey{expr: "canonical_id::text", typ: "text"}

// browseKeys is the order of a listing with no text query.
func browseKeys(sort string) []sortKey {
	posted, seen := timeDescNullsLast("posted_at"), timeDescNullsLast("last_seen_at")
	var keys []sortKey
	switch strings.TrimSpace(strings.ToLower(sort)) {
	case "closing_soon", "deadline_asc":
		keys = []sortKey{timeAscNullsLast("deadline"), posted, seen}
	case "deadline":
		keys = []sortKey{timeDescNullsLast("deadline"), posted, seen}
	case "salary_high", "amount_max":
		keys = []sortKey{floatDescNullsLast("amount_max"), posted, seen}
	case "amount_min":
		keys = []sortKey{floatDescNullsLast("amount_min"), posted, seen}
	case "last_seen_at":
		keys = []sortKey{seen}
	case "first_seen_at":
		keys = []sortKey{timeDescNullsLast("first_seen_at")}
	default: // recent / quality / relevance / posted_at / empty
		keys = []sortKey{posted, seen}
	}
	return append(keys, idKey)
}

// queryKeys is the order of a text query. titleMatch and score are SQL
// expressions; scoreDesc is false for BM25 distances (lower is better).
func queryKeys(sort, titleMatch, score string, scoreDesc bool) []sortKey {
	title := sortKey{expr: "(" + titleMatch + ")::int", desc: true, typ: "int"}
	rank := sortKey{expr: "(" + score + ")::float8", desc: scoreDesc, typ: "float8"}
	posted, seen := timeDescNullsLast("posted_at"), timeDescNullsLast("last_seen_at")
	var keys []sortKey
	switch sort {
	case "recent", "posted_at", "quality":
		keys = []sortKey{posted, rank, seen}
	case "closing_soon", "deadline_asc":
		keys = []sortKey{timeAscNullsLast("deadline"), rank, posted}
	case "salary_high", "amount_max":
		keys = []sortKey{floatDescNullsLast("amount_max"), posted}
	default: // relevance
		keys = []sortKey{title, rank, posted, seen}
	}
	return append(keys, idKey)
}

func orderBySQL(keys []sortKey) string {
	parts := make([]string, len(keys))
	for i, k := range keys {
		dir := " ASC"
		if k.desc {
			dir = " DESC"
		}
		parts[i] = k.expr + dir
	}
	return strings.Join(parts, ", ")
}

func selectKeysSQL(keys []sortKey) string {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k.expr + " AS sort_k" + strconv.Itoa(i)
	}
	return strings.Join(parts, ", ")
}

// afterSQL is the predicate "row sorts strictly after the cursor tuple":
// OR over i of (k0 = v0 AND … AND k(i-1) = v(i-1) AND ki beyond vi). The
// cursor values are bound from argument index first.
func afterSQL(keys []sortKey, first int) string {
	ph := func(i int) string { return "$" + intToStr(first+i) + "::" + keys[i].typ }
	ors := make([]string, len(keys))
	for i, k := range keys {
		ands := make([]string, 0, i+1)
		for j := 0; j < i; j++ {
			ands = append(ands, keys[j].expr+" = "+ph(j))
		}
		op := " > "
		if k.desc {
			op = " < "
		}
		ands = append(ands, k.expr+op+ph(i))
		ors[i] = "(" + strings.Join(ands, " AND ") + ")"
	}
	return "(" + strings.Join(ors, " OR ") + ")"
}

// orderSignature identifies an order, so a cursor is only replayed
// against the order (and query) it was cut from.
func orderSignature(keys []sortKey, q, titleQ string) string {
	h := sha256.New()
	for _, k := range keys {
		_, _ = fmt.Fprintf(h, "%s|%t|", k.expr, k.desc)
	}
	// titleQ binds the graded title key's values, so a cursor cut under one
	// titleQ does not resume another. NUL separates it from q.
	h.Write([]byte(q))
	h.Write([]byte{0})
	h.Write([]byte(titleQ))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

type cursorWire struct {
	Sig string `json:"s"`
	// Order is the order context the keys were built from, when the
	// request alone does not fix it (the local-first listing: localFirst).
	Order  string   `json:"o,omitempty"`
	Values []string `json:"v"`
}

// errBadCursor is a malformed cursor, or one cut from another order.
var errBadCursor = errors.New("invalid cursor")

// encodeCursor renders the sort values of a row as an opaque cursor; order
// is the order context, "" when the request fixes the order.
func encodeCursor(sig, order string, keys []sortKey, vals []any) string {
	out := cursorWire{Sig: sig, Order: order, Values: make([]string, len(vals))}
	for i, v := range vals {
		switch x := v.(type) {
		case time.Time:
			out.Values[i] = x.UTC().Format(time.RFC3339Nano)
		case float64:
			out.Values[i] = strconv.FormatFloat(x, 'g', -1, 64)
		case int64:
			out.Values[i] = strconv.FormatInt(x, 10)
		case string:
			out.Values[i] = x
		default:
			out.Values[i] = fmt.Sprint(x)
		}
	}
	raw, _ := json.Marshal(out)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor returns the cursor's sort values as bind arguments.
func decodeCursor(cursor, sig string, keys []sortKey) ([]any, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, errBadCursor
	}
	var c cursorWire
	if err := json.Unmarshal(raw, &c); err != nil || c.Sig != sig || len(c.Values) != len(keys) {
		return nil, errBadCursor
	}
	args := make([]any, len(keys))
	for i, k := range keys {
		v := c.Values[i]
		// PostgreSQL text cannot hold NUL or invalid UTF-8; refuse them
		// here rather than let the query fail.
		if strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			return nil, errBadCursor
		}
		switch k.typ {
		case "timestamptz":
			t, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				return nil, errBadCursor
			}
			args[i] = t
		case "float8":
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return nil, errBadCursor
			}
			args[i] = f
		case "int":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, errBadCursor
			}
			args[i] = n
		default:
			args[i] = v
		}
	}
	return args, nil
}

// sortValueHolders returns scan destinations for the selected sort keys.
func sortValueHolders(keys []sortKey) []any {
	out := make([]any, len(keys))
	for i, k := range keys {
		switch k.typ {
		case "timestamptz":
			out[i] = new(time.Time)
		case "float8":
			out[i] = new(float64)
		case "int":
			out[i] = new(int64)
		default:
			out[i] = new(string)
		}
	}
	return out
}

func derefSortValues(holders []any) []any {
	out := make([]any, len(holders))
	for i, h := range holders {
		switch x := h.(type) {
		case *time.Time:
			out[i] = *x
		case *float64:
			out[i] = *x
		case *int64:
			out[i] = *x
		case *string:
			out[i] = *x
		}
	}
	return out
}
