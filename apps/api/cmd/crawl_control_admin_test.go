package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/security/authorizer"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// crawlControlRoutes are the routes this change adds; every one is admin-only.
var crawlControlRoutes = []struct{ method, path string }{
	{"GET", "/admin/settings"},
	{"PUT", "/admin/settings/reconcile.mode"},
	{"DELETE", "/admin/settings/reconcile.mode?expected_version=1"},
	{"GET", "/admin/sources/health"},
	{"POST", "/admin/sources/dry-run"},
	{"POST", "/admin/sources/s1/dry-run"},
	{"PUT", "/admin/sources/s1/crawl-limits"},
	{"GET", "/admin/ops/catalog-commands"},
	{"POST", "/admin/ops/catalog-commands/c1/release"},
	{"GET", "/admin/ops/expiry/preview"},
	{"POST", "/admin/ops/expiry/s1/release"},
	{"GET", "/admin/ops/how-to-apply"},
	{"POST", "/admin/ops/how-to-apply/retry-given-up"},
	{"POST", "/admin/ops/refanout?dry_run=true"},
	{"GET", "/admin/audit"},
}

// crawlControlMux registers the real routes. Their dependencies are nil, so
// a request that got past the gate would panic; the 401/403 tests prove it
// never does. For the allow path, GET /admin/settings is swapped for a
// marker handler behind the same gate.
func crawlControlMux() (*http.ServeMux, *bool) {
	mux := http.NewServeMux()
	reached := false
	registerCrawlControlAdmin(mux, crawlControlDeps{})
	registerAuditAdmin(mux, nil)
	probe := http.NewServeMux()
	probe.HandleFunc("GET /admin/settings", requireAdmin(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusTeapot)
	}))
	probe.Handle("/", mux)
	return probe, &reached
}

func withClaims(req *http.Request, roles ...string) *http.Request {
	req.Header.Set("Authorization", "Bearer x.y.z")
	c := &security.AuthenticationClaims{Roles: roles, ProfileID: "p1", TenantID: "t1", PartitionID: "pt1"}
	return req.WithContext(c.ClaimsToContext(req.Context()))
}

func TestCrawlControlRoutes_NonAdminDenied(t *testing.T) {
	mux, reached := crawlControlMux()
	for _, rt := range crawlControlRoutes {
		for name, mk := range map[string]func() *http.Request{
			"no bearer": func() *http.Request { return httptest.NewRequest(rt.method, rt.path, nil) },
			"candidate": func() *http.Request {
				return withClaims(httptest.NewRequest(rt.method, rt.path, nil), "candidate")
			},
		} {
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, mk())
			want := http.StatusForbidden
			if name == "no bearer" {
				want = http.StatusUnauthorized
			}
			if rr.Code != want || *reached {
				t.Fatalf("%s %s (%s): status %d reached %v, want %d", rt.method, rt.path, name, rr.Code, *reached, want)
			}
		}
	}
}

type fakeChecker struct {
	err   error
	calls int
	perm  string
}

func (f *fakeChecker) Check(_ context.Context, permission string) error {
	f.calls++
	f.perm = permission
	return f.err
}

func TestAdminGate_KetoCheck(t *testing.T) {
	t.Cleanup(func() { adminGate = adminAuthz{} })
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"allowed", nil, http.StatusTeapot},
		{"denied", &authorizer.PermissionDeniedError{}, http.StatusForbidden},
		{"no tenancy", authorizer.ErrInvalidObject, http.StatusForbidden},
		{"keto down fails closed", errors.New("dial keto: connection refused"), http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		fc := &fakeChecker{err: c.err}
		adminGate = adminAuthz{checker: fc, permission: "partition_manage"}
		mux, reached := crawlControlMux()
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, withClaims(httptest.NewRequest("GET", "/admin/settings", nil), "admin"))
		if rr.Code != c.want {
			t.Fatalf("%s: status %d want %d", c.name, rr.Code, c.want)
		}
		if *reached != (c.want == http.StatusTeapot) {
			t.Fatalf("%s: reached=%v", c.name, *reached)
		}
		if fc.calls != 1 || fc.perm != "partition_manage" {
			t.Fatalf("%s: checker calls %d perm %q", c.name, fc.calls, fc.perm)
		}
	}
	// A non-admin role never reaches Keto.
	fc := &fakeChecker{}
	adminGate = adminAuthz{checker: fc, permission: "partition_manage"}
	mux, _ := crawlControlMux()
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, withClaims(httptest.NewRequest("GET", "/admin/settings", nil), "candidate"))
	if rr.Code != http.StatusForbidden || fc.calls != 0 {
		t.Fatalf("status %d calls %d", rr.Code, fc.calls)
	}
}

type authzCfg struct {
	mode string
	read bool
}

func (c authzCfg) GetAuthorizationMode() string      { return c.mode }
func (c authzCfg) AuthorizationServiceCanRead() bool { return c.read }

// With a Keto namespace configured the api refuses to start unless the check
// would be real: Frame's authorizer allows everything in disabled mode, and
// has nothing to ask without a read URI.
func TestConfigureAdminGate_RefusesAChecklessKeto(t *testing.T) {
	t.Cleanup(func() { adminGate = adminAuthz{} })
	ctx := context.Background()
	for name, c := range map[string]authzCfg{
		"disabled mode": {mode: "disabled", read: true},
		"no read uri":   {mode: "enforced", read: false},
	} {
		if err := configureAdminGate(ctx, nil, c, "service_tenancy", "partition_manage"); err == nil {
			t.Fatalf("%s: must refuse to start", name)
		}
	}
	if err := configureAdminGate(ctx, nil, authzCfg{mode: "enforced", read: true}, "service_tenancy", "partition_manage"); err == nil {
		t.Fatal("no authorizer: must refuse to start")
	}
	if err := configureAdminGate(ctx, nil, nil, "", ""); err != nil {
		t.Fatalf("no namespace: role check only, got %v", err)
	}
}

// A verified admin token without an operator profile cannot act (every
// change is audited against the profile).
func TestAdminGate_RequiresOperatorProfile(t *testing.T) {
	mux, reached := crawlControlMux()
	req := httptest.NewRequest("GET", "/admin/settings", nil)
	req.Header.Set("Authorization", "Bearer x.y.z")
	c := &security.AuthenticationClaims{Roles: []string{"admin"}}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req.WithContext(c.ClaimsToContext(req.Context())))
	if rr.Code != http.StatusForbidden || *reached {
		t.Fatalf("status %d reached %v", rr.Code, *reached)
	}
}

type fakeRecorder struct {
	mu      sync.Mutex
	changes []adminaudit.Change
}

func (f *fakeRecorder) Record(_ context.Context, c adminaudit.Change) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = append(f.changes, c)
	return nil
}

// Every source lifecycle change lands in the audit log with the operator
// from the verified claims and the status before and after.
func TestSourcesAdmin_AuditTrail(t *testing.T) {
	rec := &fakeRecorder{}
	prev := adminAudit
	adminAudit = rec
	t.Cleanup(func() { adminAudit = prev })
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{BaseModel: domain.BaseModel{ID: "s1"}, Type: domain.SourceGenericHTML,
		BaseURL: "https://jobs.example", Status: domain.SourceActive, Kinds: []string{"job"}}

	req := withClaims(httptest.NewRequest("POST", "/admin/sources/s1/pause", nil), "admin")
	req.Header.Set("X-Admin-Reason", "board is down")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", rr.Code, rr.Body)
	}
	body := `{"crawl_interval_sec": 7200, "country": "KE"}`
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, withClaims(httptest.NewRequest("PUT", "/admin/sources/s1", strings.NewReader(body)), "admin"))
	if rr.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rr.Code, rr.Body)
	}

	if len(rec.changes) != 2 {
		t.Fatalf("want 2 audit entries, got %+v", rec.changes)
	}
	pause := rec.changes[0]
	if pause.ActorID != "p1" || pause.Action != "source.pause" || pause.ResourceID != "s1" || pause.Reason != "board is down" {
		t.Fatalf("pause entry %+v", pause)
	}
	status := func(v any) domain.SourceStatus {
		b, _ := json.Marshal(v)
		var s sourceAuditView
		_ = json.Unmarshal(b, &s)
		return s.Status
	}
	if status(pause.Before) != domain.SourceActive || status(pause.After) != domain.SourcePaused {
		t.Fatalf("pause before %v after %v", pause.Before, pause.After)
	}
	upd := rec.changes[1]
	b, _ := json.Marshal(upd.Before)
	a, _ := json.Marshal(upd.After)
	if !strings.Contains(string(b), `"crawl_interval_sec":0`) || !strings.Contains(string(a), `"crawl_interval_sec":7200`) ||
		!strings.Contains(string(a), `"country":"KE"`) {
		t.Fatalf("update before %s after %s", b, a)
	}
}

func TestRefanoutProxy_ForwardsOperatorJWTAndAuditsApplyOnly(t *testing.T) {
	var gotAuth, gotQuery string
	matching := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotQuery = r.Header.Get("Authorization"), r.URL.RawQuery
		if r.URL.Path != "/_admin/matches/refanout" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"retire":true,"would_retire":7,"per_listing":[{"id":"x"}]}`))
	}))
	defer matching.Close()
	rec := &fakeRecorder{}
	prev := adminAudit
	adminAudit = rec
	t.Cleanup(func() { adminAudit = prev })

	a := &crawlControlAdmin{d: crawlControlDeps{Matching: newMatchingAdminProxy(context.Background(), matching.URL)}}
	call := func(q string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		a.handleRefanout(rr, withClaims(httptest.NewRequest("POST", "/admin/ops/refanout?"+q, nil), "admin"))
		return rr
	}

	rr := call("retire=true&dry_run=true&limit=20&admin_token=leak")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"would_retire":7`) {
		t.Fatalf("dry run: %d %s", rr.Code, rr.Body)
	}
	if gotAuth != "Bearer x.y.z" {
		t.Fatalf("operator JWT not forwarded: %q", gotAuth)
	}
	if strings.Contains(gotQuery, "admin_token") || !strings.Contains(gotQuery, "retire=true") {
		t.Fatalf("query not whitelisted: %q", gotQuery)
	}
	if len(rec.changes) != 0 {
		t.Fatal("a dry run is not a change")
	}

	gotAuth = ""
	rr = call("retire=true")
	if rr.Code != http.StatusPreconditionRequired || gotAuth != "" {
		t.Fatalf("apply without confirm reached matching: %d", rr.Code)
	}
	rr = call("retire=true&confirm=true")
	if rr.Code != http.StatusOK || strings.Contains(gotQuery, "confirm") {
		t.Fatalf("apply: %d query %q", rr.Code, gotQuery)
	}
	if len(rec.changes) != 1 || rec.changes[0].Action != "matches.retire" || rec.changes[0].ActorID != "p1" {
		t.Fatalf("audit %+v", rec.changes)
	}
	after, _ := rec.changes[0].After.(map[string]any)
	if after["would_retire"] != float64(7) || after["per_listing"] != nil {
		t.Fatalf("audit keeps a summary, not the per-listing detail: %v", after)
	}
}

type fakeAuthenticator struct{ roles []string }

func (f fakeAuthenticator) Authenticate(ctx context.Context, token string, _ ...security.AuthOption) (context.Context, error) {
	if token != "good.jwt.token" {
		return ctx, errors.New("signature invalid")
	}
	c := &security.AuthenticationClaims{Roles: f.roles, ProfileID: "p9", TenantID: "t", PartitionID: "p"}
	return c.ClaimsToContext(ctx), nil
}

// The api verifies the JWT itself (the edge does not): a forged or
// unverifiable token is 401 whatever roles it claims, a verified admin passes.
func TestAdminGate_VerifiesTheJWT(t *testing.T) {
	t.Cleanup(func() { adminGate = adminAuthz{} })
	run := func(token string, roles ...string) int {
		adminGate = adminAuthz{authenticator: fakeAuthenticator{roles: roles}}
		mux, _ := crawlControlMux()
		req := httptest.NewRequest("GET", "/admin/settings", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr.Code
	}
	if c := run("forged.jwt.token", "admin"); c != http.StatusUnauthorized {
		t.Fatalf("forged token: %d", c)
	}
	if c := run("good.jwt.token", "candidate"); c != http.StatusForbidden {
		t.Fatalf("verified non-admin: %d", c)
	}
	if c := run("good.jwt.token", "admin"); c != http.StatusTeapot {
		t.Fatalf("verified admin: %d", c)
	}
	adminGate = adminAuthz{}
	mux, _ := crawlControlMux()
	req := httptest.NewRequest("GET", "/admin/settings", nil)
	req.Header.Set("Authorization", "Bearer good.jwt.token")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("no authenticator must fail closed: %d", rr.Code)
	}
}

// The recipe test-run applies the configured pass threshold, not a constant.
func TestRecipesAdmin_PassThresholdFromSettings(t *testing.T) {
	a := &recipesAdmin{passThreshold: func(context.Context) float64 { return 0.95 }}
	if got := a.passThresh(context.Background()); got != 0.95 {
		t.Fatalf("threshold %v", got)
	}
	a.passThreshold = func(context.Context) float64 { return 0 }
	if got := a.passThresh(context.Background()); got != defaultPassThreshold {
		t.Fatalf("unreadable setting falls back to the default, got %v", got)
	}
	if got := (&recipesAdmin{}).passThresh(context.Background()); got != defaultPassThreshold {
		t.Fatalf("no settings: default, got %v", got)
	}
}
