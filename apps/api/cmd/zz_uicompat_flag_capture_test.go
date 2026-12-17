package main

// UI-compat capture (not for commit): raw POST /opportunities/{slug}/flag
// answers from the v8.3.0 handler chain (limiter + JWT auth + handler).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUICompatFlagCapture(t *testing.T) {
	out := os.Getenv("UICOMPAT_OUT")
	if out == "" {
		t.Skip("UICOMPAT_OUT not set")
	}
	live := &job{Slug: "live", Kind: "job", Visibility: visibilityLive}
	hidden := &job{Slug: "hidden", Kind: "job", Visibility: visibilityHidden}
	a := &flagsAdmin{repo: &fakeFlagRepo{}, jobs: fakeJobsLookup{"live": live, "hidden": hidden}}
	l, err := newFlagRateLimiter(3, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(context.Background()) })
	h := l.middleware(userFlagRoute(stubAuthenticator{subject: "profile-1"}, http.HandlerFunc(a.handleUserFlag)))
	post := func(name, slug, auth, ip string) {
		req := httptest.NewRequest(http.MethodPost, "/opportunities/"+slug+"/flag", strings.NewReader(`{"reason":"scam","description":"x"}`))
		req.SetPathValue("slug", slug)
		req.Header.Set("CF-Connecting-IP", ip)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		t.Logf("%s -> %d", name, rec.Code)
		_ = os.WriteFile(filepath.Join(out, name+".json"), rec.Body.Bytes(), 0o644)
		_ = os.WriteFile(filepath.Join(out, name+".meta"), []byte(http.StatusText(rec.Code)+"|"+rec.Header().Get("Content-Type")+"|"+rec.Header().Get("Retry-After")), 0o644)
	}
	post("flag_401", "live", "", "198.51.100.1")
	post("flag_201", "live", "Bearer token", "198.51.100.2")
	post("flag_409", "live", "Bearer token", "198.51.100.2")
	post("flag_404", "hidden", "Bearer token", "198.51.100.2")
	post("flag_429", "live", "Bearer token", "198.51.100.2")
}
