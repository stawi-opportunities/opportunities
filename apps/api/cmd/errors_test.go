package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/gorm"
)

// A cursor carrying a NUL byte is a malformed cursor,
// rejected before it reaches PostgreSQL, which would refuse it with an
// error the handler used to echo.
func TestDecodeCursor_RejectsBytesPostgresCannotStore(t *testing.T) {
	keys := browseKeys("recent")
	sig := orderSignature(keys, "", "")
	craft := func(id string) string {
		raw, _ := json.Marshal(cursorWire{Sig: sig, Values: []string{
			"2026-11-29T00:00:00Z", "2026-11-29T00:00:00Z", id,
		}})
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	if _, err := decodeCursor(craft("c-1"), sig, keys); err != nil {
		t.Fatalf("a well-formed cursor: %v", err)
	}
	for _, id := range []string{"c\x001", "a\x00", "\x00"} {
		if _, err := decodeCursor(craft(id), sig, keys); !errors.Is(err, errBadCursor) {
			t.Errorf("cursor id %q: err = %v, want errBadCursor", id, err)
		}
	}
}

// Backend failures answer 502 with a generic JSON message; the cause is
// logged, never sent to the client (it can carry SQL, hosts or input).
func TestHandlers_502sDoNotLeakTheCause(t *testing.T) {
	broken := newJobsPostgres(func(context.Context, bool) *gorm.DB { return nil })
	cases := []struct {
		name   string
		h      http.HandlerFunc
		target string
		path   map[string]string
	}{
		{"search", searchHandler(broken, nil, nil), "/api/search?q=nurse", nil},
		{"feed", feedHandler(broken), "/api/feed?country=KE", nil},
		{"fresh feed", feedHandler(broken), "/api/feed?country=KE&fresh=1", nil},
		{"feed tier", feedTierHandler(broken), "/api/feed/tier?tier=global", nil},
		{"categories", categoriesHandler(broken, nil), "/api/categories", nil},
		{"category listings", categoryJobsHandler(broken), "/api/categories/data/opportunities", map[string]string{"slug": "data"}},
		{"stats", jobStatsHandler(broken), "/api/stats", nil},
		{"detail", jobByIDHandler(broken), "/api/opportunities/x", map[string]string{"id": "x"}},
		{"related", relatedHandler(broken), "/api/opportunities/x/related", map[string]string{"id": "x"}},
		{"top", topHandler(broken), "/api/opportunities/top", nil},
		{"latest", latestHandler(broken), "/api/opportunities/latest", nil},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.target, nil)
		for k, v := range c.path {
			req.SetPathValue(k, v)
		}
		rec := httptest.NewRecorder()
		c.h(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Errorf("%s: status %d, want 502", c.name, rec.Code)
			continue
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Errorf("%s: body is not JSON: %q", c.name, rec.Body.String())
			continue
		}
		if body["error"] == "" || strings.Contains(rec.Body.String(), "pool") {
			t.Errorf("%s: body %q leaks the cause or has no message", c.name, rec.Body.String())
		}
	}
}

// Offset paging is capped: deep offsets make PostgreSQL walk and discard
// every earlier row. Past the cap, clients use cursors.
func TestHandlers_CapOffsetDepth(t *testing.T) {
	broken := newJobsPostgres(func(context.Context, bool) *gorm.DB { return nil })
	cases := []struct {
		name   string
		h      http.HandlerFunc
		target string
		path   map[string]string
	}{
		{"search offset", searchHandler(broken, nil, nil), "/api/search?offset=10001", nil},
		{"search decimal cursor", searchHandler(broken, nil, nil), "/api/search?cursor=50000", nil},
		{"feed tier", feedTierHandler(broken), "/api/feed/tier?tier=global&cursor=10001", nil},
		{"category listings", categoryJobsHandler(broken), "/api/categories/data/opportunities?offset=99999", map[string]string{"slug": "data"}},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.target, nil)
		for k, v := range c.path {
			req.SetPathValue(k, v)
		}
		rec := httptest.NewRecorder()
		c.h(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", c.name, rec.Code)
		}
	}
}
