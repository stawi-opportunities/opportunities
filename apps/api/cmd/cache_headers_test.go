package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPublicCacheHeaders(t *testing.T) {
	ok := func(w http.ResponseWriter, _ *http.Request) {
		// A handler's own Cache-Control is replaced by the policy.
		w.Header().Set("Cache-Control", "public, max-age=1")
		writeJSON(w, http.StatusOK, map[string]string{"ok": "1"})
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, code, map[string]string{}) }
	}
	degraded := func(w http.ResponseWriter, _ *http.Request) {
		markUncacheable(w)
		writeJSON(w, http.StatusOK, map[string]string{"ok": "1"})
	}
	shared := listingCache.header(true)
	browserOnly := listingCache.header(false)
	require.Equal(t, "public, max-age=30, s-maxage=60, stale-while-revalidate=120", shared)
	require.Equal(t, "public, max-age=30", browserOnly)

	cases := []struct {
		name    string
		wrap    func(cachePolicy, http.HandlerFunc) http.HandlerFunc
		h       http.HandlerFunc
		target  string
		headers map[string]string
		want    string
		vary    []string
	}{
		{"anonymous search", publicCache, ok, "/api/search?q=nurse", nil, shared, []string{"Origin"}},
		{"bearer token", publicCache, ok, "/api/search", map[string]string{"Authorization": "Bearer x"}, cacheControlPrivate, []string{"Origin"}},
		{"analytics cookie does not bypass the edge", publicCache, ok, "/api/search", map[string]string{"Cookie": "_ga=1"}, shared, []string{"Origin"}},
		{"upstream failure", publicCache, status(http.StatusBadGateway), "/api/search", nil, cacheControlNoStore, []string{"Origin"}},
		{"rate limited", publicCache, status(http.StatusTooManyRequests), "/api/search", nil, cacheControlNoStore, []string{"Origin"}},
		{"gone listing is cached briefly", publicCache, status(http.StatusGone), "/api/opportunities/x", nil, negativeCache, []string{"Origin"}},
		{"missing listing is cached briefly", publicCache, status(http.StatusNotFound), "/api/opportunities/x", nil, negativeCache, []string{"Origin"}},
		{"bad request is cached briefly", publicCache, status(http.StatusBadRequest), "/api/search", nil, negativeCache, []string{"Origin"}},
		{"degraded answer is not stored", publicCache, degraded, "/api/opportunities/x/related", nil, cacheControlNoStore, []string{"Origin"}},
		{"feed 404 keyed on country stays private", countryKeyedCache, status(http.StatusNotFound), "/api/feed", map[string]string{"CF-IPCountry": "KE"}, "private, max-age=30", []string{"Origin", "CF-IPCountry"}},
		{"feed keyed on CF-IPCountry", countryKeyedCache, ok, "/api/feed", map[string]string{"CF-IPCountry": "KE"}, "private, max-age=30", []string{"Origin", "CF-IPCountry"}},
		{"feed with country in URL", countryKeyedCache, ok, "/api/feed?country=KE", map[string]string{"CF-IPCountry": "UG"}, shared, []string{"Origin", "CF-IPCountry"}},
		{"feed without a country", countryKeyedCache, ok, "/api/feed", nil, shared, []string{"Origin", "CF-IPCountry"}},
		{"feed with a token", countryKeyedCache, ok, "/api/feed?country=KE", map[string]string{"Authorization": "Bearer x"}, cacheControlPrivate, []string{"Origin", "CF-IPCountry"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			tc.wrap(listingCache, tc.h)(rec, req)
			require.Equal(t, tc.want, rec.Header().Get("Cache-Control"))
			require.Equal(t, tc.vary, rec.Header().Values("Vary"))
		})
	}
}

// TestNoCountryDependentResponseIsPublic: whatever the CF-IPCountry value
// and URL, a feed response that depends on the header is never "public".
func TestNoCountryDependentResponseIsPublic(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusBadRequest} {
		h := countryKeyedCache(listingCache, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Set-Cookie", "s=1")
			w.WriteHeader(status)
		})
		for _, cc := range []string{"KE", "UG", "xx"} {
			req := httptest.NewRequest(http.MethodGet, "/api/feed", nil)
			req.Header.Set("CF-IPCountry", cc)
			rec := httptest.NewRecorder()
			h(rec, req)
			require.NotContains(t, rec.Header().Get("Cache-Control"), "public", "status %d country %s", status, cc)
			require.NotContains(t, rec.Header().Get("Cache-Control"), "s-maxage")
			require.Empty(t, rec.Header().Get("Set-Cookie"), "a cached route never sets a cookie")
		}
	}
}

func TestCountCacheKeyNormalises(t *testing.T) {
	a := []map[string]any{
		{"equals": map[string]any{"country": "KE"}},
		{"equals": map[string]any{"kind": "job"}},
	}
	b := []map[string]any{
		{"equals": map[string]any{"kind": "job"}},
		{"equals": map[string]any{"country": "KE"}},
	}
	require.Equal(t, countCacheKey("tsvector", "Registered  Nurse", a), countCacheKey("tsvector", " registered nurse", b),
		"clause order, case and spacing do not change the count")
	require.NotEqual(t, countCacheKey("tsvector", "nurse", a), countCacheKey("plain", "nurse", a), "backend")
	require.NotEqual(t, countCacheKey("tsvector", "nurse", a), countCacheKey("tsvector", "nurses", a), "text")
	require.NotEqual(t, countCacheKey("tsvector", "nurse", a), countCacheKey("tsvector", "nurse", a[:1]), "filter")
}

// TestRegisterPublicReadsSetsCachePolicy checks every public read is mounted
// behind a cache policy: with no database each answers 502, which must be
// marked no-store so the edge never keeps the failure.
func TestRegisterPublicReadsSetsCachePolicy(t *testing.T) {
	mux := http.NewServeMux()
	registerPublicReads(mux, newJobsPostgres(func(context.Context, bool) *gorm.DB { return nil }), nil, nil)
	for _, target := range []string{
		"/api/search?q=nurse", "/api/opportunities/x", "/api/opportunities/x/related", "/api/opportunities/top",
		"/api/opportunities/latest", "/api/categories/stem/opportunities", "/api/jobs/x", "/api/jobs/x/related",
		"/api/jobs/top", "/api/jobs/latest", "/api/categories", "/api/categories/stem/jobs", "/api/stats",
		"/api/feed?country=KE", "/api/feed/tier?tier=global",
	} {
		t.Run(target, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.Equal(t, cacheControlNoStore, rec.Header().Get("Cache-Control"))
			require.Contains(t, rec.Header().Values("Vary"), "Origin")
		})
	}
}
