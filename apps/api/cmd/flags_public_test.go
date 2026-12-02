package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// fakeFlagRepo is an in-memory flagAdminRepo.
type fakeFlagRepo struct {
	mu      sync.Mutex
	created []*domain.OpportunityFlag
	err     error
}

func (f *fakeFlagRepo) Create(_ context.Context, fl *domain.OpportunityFlag) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.created = append(f.created, fl)
	return nil
}
func (f *fakeFlagRepo) GetByID(context.Context, string) (*domain.OpportunityFlag, error) {
	return nil, nil
}
func (f *fakeFlagRepo) ExistsForUser(_ context.Context, slug, by string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.created {
		if c.OpportunitySlug == slug && c.SubmittedBy == by {
			return true, nil
		}
	}
	return false, f.err
}
func (f *fakeFlagRepo) ListByOpportunity(context.Context, string) ([]*domain.OpportunityFlag, error) {
	return nil, nil
}
func (f *fakeFlagRepo) ListUnresolved(context.Context, domain.FlagReason, string, int, int) ([]*domain.OpportunityFlag, error) {
	return nil, nil
}
func (f *fakeFlagRepo) CountUnresolvedByOpportunity(context.Context, string) (int, error) {
	return 0, nil
}
func (f *fakeFlagRepo) Resolve(context.Context, string, string, domain.FlagResolutionAction) error {
	return nil
}
func (f *fakeFlagRepo) ResolveAllForOpportunity(context.Context, string, string, domain.FlagResolutionAction) (int64, error) {
	return 0, nil
}
func (f *fakeFlagRepo) TopFlagged(context.Context, int) ([]repository.TopFlaggedRow, error) {
	return nil, nil
}

type fakeJobsLookup map[string]*job

func (f fakeJobsLookup) GetBySlug(_ context.Context, slug string) (*job, error) {
	if slug == "boom" {
		return nil, errors.New("pq: relation opportunities does not exist")
	}
	return f[slug], nil
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		remote  string
		want    string
	}{
		{"cloudflare header wins", map[string]string{"CF-Connecting-IP": "203.0.113.7", "X-Forwarded-For": "198.51.100.1"}, "10.0.0.1:5000", "203.0.113.7"},
		{"cloudflare ipv6 is canonicalised", map[string]string{"CF-Connecting-IP": " 2001:DB8:0::1 "}, "10.0.0.1:5000", "2001:db8::1"},
		{"mapped ipv4 is unmapped", map[string]string{"CF-Connecting-IP": "::ffff:203.0.113.7"}, "10.0.0.1:5000", "203.0.113.7"},
		{"x-forwarded-for is never trusted", map[string]string{"X-Forwarded-For": "198.51.100.1, 10.0.0.2"}, "10.0.0.1:5000", "10.0.0.1"},
		{"spoofed forwarded hop cannot dodge the limit", map[string]string{"X-Forwarded-For": "1.2.3.4"}, "192.0.2.4:5000", "192.0.2.4"},
		{"garbage cloudflare header falls back to the peer", map[string]string{"CF-Connecting-IP": "not-an-ip; DROP TABLE"}, "192.0.2.4:5000", "192.0.2.4"},
		{"oversized garbage cloudflare header falls back", map[string]string{"CF-Connecting-IP": strings.Repeat("a", 4096)}, "192.0.2.4:5000", "192.0.2.4"},
		{"cloudflare value with a port is not an ip", map[string]string{"CF-Connecting-IP": "203.0.113.7:443"}, "192.0.2.4:5000", "192.0.2.4"},
		{"cloudflare list is not an ip", map[string]string{"CF-Connecting-IP": "203.0.113.7, 198.51.100.1"}, "192.0.2.4:5000", "192.0.2.4"},
		{"peer without port", nil, "192.0.2.4:5000", "192.0.2.4"},
		{"bare peer address", nil, "192.0.2.4", "192.0.2.4"},
		{"ipv6 peer", nil, "[2001:db8::1]:443", "2001:db8::1"},
		{"a public peer cannot choose its key", map[string]string{"CF-Connecting-IP": "203.0.113.7"}, "8.8.8.8:5000", "8.8.8.8"},
		{"the edge inside the cluster is believed", map[string]string{"CF-Connecting-IP": "8.8.4.4"}, "127.0.0.1:5000", "8.8.4.4"},
		{"blank headers fall through", map[string]string{"CF-Connecting-IP": "  ", "X-Forwarded-For": ","}, "192.0.2.4:1", "192.0.2.4"},
		{"unparseable peer and header share one bucket", map[string]string{"CF-Connecting-IP": "junk"}, "pipe", unknownClient},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.RemoteAddr = c.remote
			for k, v := range c.headers {
				req.Header.Set(k, v)
			}
			if got := clientIP(req); got != c.want {
				t.Fatalf("clientIP = %q, want %q", got, c.want)
			}
		})
	}
}

func TestFlagRateLimiter_429AfterLimitPerIP(t *testing.T) {
	l, err := newFlagRateLimiter(3, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(context.Background()) })
	var reached int
	h := l.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached++
		w.WriteHeader(http.StatusCreated)
	}))
	post := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/opportunities/x/flag", nil)
		req.Header.Set("CF-Connecting-IP", ip)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for i := range 3 {
		if rec := post("203.0.113.1"); rec.Code != http.StatusCreated {
			t.Fatalf("request %d: %d", i+1, rec.Code)
		}
	}
	rec := post("203.0.113.1")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("4th request = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	if reached != 3 {
		t.Fatalf("handler reached %d times, want 3", reached)
	}
	// Another client is unaffected.
	if rec := post("203.0.113.2"); rec.Code != http.StatusCreated {
		t.Fatalf("other IP = %d", rec.Code)
	}
}

func TestFlagRateLimiter_DisabledPassesThrough(t *testing.T) {
	l, err := newFlagRateLimiter(0, time.Minute)
	if err != nil || l != nil {
		t.Fatalf("disabled limiter = %v, %v", l, err)
	}
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if got := l.middleware(next); got == nil {
		t.Fatal("nil limiter must pass through")
	}
	l.Close(context.Background()) // nil-safe
}

// The public flag route exists whether or not the source-admin surface is
// on; the triage routes only exist with it.
func TestRegisterFlagsAdmin_PublicRouteAlwaysRegistered(t *testing.T) {
	t.Setenv("OAUTH2_SERVICE_URI", "")
	noDB := func(context.Context, bool) *gorm.DB { return nil }
	for _, adminEnabled := range []bool{false, true} {
		mux := http.NewServeMux()
		registerFlagsAdmin(context.Background(), mux, nil, noDB, nil, nil, adminEnabled)

		req := httptest.NewRequest(http.MethodPost, "/opportunities/some-job/flag", strings.NewReader(`{}`))
		_, pattern := mux.Handler(req)
		if pattern != "POST /opportunities/{slug}/flag" {
			t.Fatalf("admin=%v: flag route pattern = %q", adminEnabled, pattern)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code == http.StatusCreated || rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
			t.Fatalf("admin=%v: unauthenticated flag answered %d", adminEnabled, rec.Code)
		}

		_, adminPattern := mux.Handler(httptest.NewRequest(http.MethodGet, "/admin/flags", nil))
		if adminEnabled && adminPattern != "GET /admin/flags" {
			t.Fatalf("admin enabled: /admin/flags pattern = %q", adminPattern)
		}
		if !adminEnabled && adminPattern != "" {
			t.Fatalf("admin disabled: /admin/flags is registered as %q", adminPattern)
		}
	}
}

func TestHandleUserFlag_ValidatesInput(t *testing.T) {
	live := &job{Slug: "live", Kind: "job", Visibility: visibilityLive}
	hidden := &job{Slug: "hidden", Kind: "job", Visibility: visibilityHidden}
	closed := &job{Slug: "closed", Kind: "tender", Visibility: visibilityClosed}
	cases := []struct {
		name     string
		slug     string
		body     string
		repoErr  error
		wantCode int
		wantErr  string
	}{
		{"live listing", "live", `{"reason":"scam","description":"fake"}`, nil, http.StatusCreated, ""},
		{"closed listing can still be reported", "closed", `{"reason":"expired"}`, nil, http.StatusCreated, ""},
		{"unknown slug", "nope", `{"reason":"scam"}`, nil, http.StatusNotFound, "not_found"},
		{"hidden slug looks unknown", "hidden", `{"reason":"scam"}`, nil, http.StatusNotFound, "not_found"},
		{"slug too long", strings.Repeat("a", 256), `{"reason":"scam"}`, nil, http.StatusBadRequest, "invalid_slug"},
		{"unknown reason", "live", `{"reason":"meh"}`, nil, http.StatusBadRequest, "invalid_reason"},
		{"unknown field", "live", `{"reason":"scam","extra":1}`, nil, http.StatusBadRequest, "bad_json"},
		{"not json", "live", `reason=scam`, nil, http.StatusBadRequest, "bad_json"},
		{"description too long", "live", `{"reason":"other","description":"` + strings.Repeat("x", domain.FlagDescriptionMaxLen+1) + `"}`, nil, http.StatusBadRequest, "description_too_long"},
		{"lookup failure is a generic 502", "boom", `{"reason":"scam"}`, nil, http.StatusBadGateway, ""},
		{"store failure does not leak the cause", "live", `{"reason":"scam"}`, errors.New("pq: secret detail"), http.StatusInternalServerError, "lookup_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := &fakeFlagRepo{err: c.repoErr}
			a := &flagsAdmin{repo: repo, jobs: fakeJobsLookup{"live": live, "hidden": hidden, "closed": closed}}
			h := userFlagRoute(stubAuthenticator{subject: "profile-1"}, http.HandlerFunc(a.handleUserFlag))
			req := httptest.NewRequest(http.MethodPost, "/opportunities/"+c.slug+"/flag", strings.NewReader(c.body))
			req.SetPathValue("slug", c.slug)
			req.Header.Set("Authorization", "Bearer token")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.wantCode {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, c.wantCode, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "pq:") {
				t.Fatalf("body leaks the cause: %s", rec.Body.String())
			}
			if c.wantErr != "" {
				var env errorEnvelope
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code != c.wantErr {
					t.Fatalf("error code = %q (%v), want %q", env.Error.Code, err, c.wantErr)
				}
			}
			if c.wantCode == http.StatusCreated {
				if len(repo.created) != 1 || repo.created[0].SubmittedBy != "profile-1" {
					t.Fatalf("created = %+v", repo.created)
				}
			} else if len(repo.created) != 0 {
				t.Fatalf("a rejected report was stored: %+v", repo.created)
			}
		})
	}
}

func TestHashIP_UsesValidatedClientIPWithoutPort(t *testing.T) {
	mk := func(remote string, hdr map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return r
	}
	a := hashIP(mk("192.0.2.4:1111", nil))
	b := hashIP(mk("192.0.2.4:2222", nil))
	if a == "" || a != b {
		t.Fatalf("same host on different ports must hash alike: %q vs %q", a, b)
	}
	if got := hashIP(mk("192.0.2.4:1", map[string]string{"X-Forwarded-For": "1.2.3.4"})); got != a {
		t.Fatalf("X-Forwarded-For must not change the hash: %q vs %q", got, a)
	}
	if got := hashIP(mk("10.0.0.1:1", map[string]string{"CF-Connecting-IP": "192.0.2.4"})); got != a {
		t.Fatalf("CF-Connecting-IP must drive the hash: %q vs %q", got, a)
	}
	if got := hashIP(mk("pipe", nil)); got != "" {
		t.Fatalf("unknown address must hash to empty, got %q", got)
	}
}

// Rotating X-Forwarded-For or garbage CF-Connecting-IP values must not give
// one peer a fresh limiter bucket per request.
func TestFlagRateLimiter_SpoofedHeadersShareThePeerBucket(t *testing.T) {
	l, err := newFlagRateLimiter(2, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(context.Background()) })
	h := l.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	var limited int
	for i := range 6 {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.RemoteAddr = "192.0.2.50:4000"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))
		req.Header.Set("CF-Connecting-IP", fmt.Sprintf("garbage-%d", i))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited != 4 {
		t.Fatalf("limited = %d, want 4 of 6 (limit 2)", limited)
	}
}

// A listing the public cannot see answers 404 even to a profile that
// flagged it earlier: the duplicate check must not reveal a hidden slug.
func TestHandleUserFlag_HiddenSlugIsNotFoundBeforeDuplicate(t *testing.T) {
	hidden := &job{Slug: "hidden", Kind: "job", Visibility: visibilityHidden}
	live := &job{Slug: "live", Kind: "job", Visibility: visibilityLive}
	for _, c := range []struct {
		slug string
		want int
	}{{"hidden", http.StatusNotFound}, {"live", http.StatusConflict}} {
		repo := &fakeFlagRepo{created: []*domain.OpportunityFlag{{OpportunitySlug: c.slug, SubmittedBy: "profile-1"}}}
		a := &flagsAdmin{repo: repo, jobs: fakeJobsLookup{"hidden": hidden, "live": live}}
		h := userFlagRoute(stubAuthenticator{subject: "profile-1"}, http.HandlerFunc(a.handleUserFlag))
		req := httptest.NewRequest(http.MethodPost, "/opportunities/"+c.slug+"/flag", strings.NewReader(`{"reason":"scam"}`))
		req.SetPathValue("slug", c.slug)
		req.Header.Set("Authorization", "Bearer token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Fatalf("%s: status = %d, want %d (%s)", c.slug, rec.Code, c.want, rec.Body.String())
		}
	}
}
