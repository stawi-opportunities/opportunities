package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/pitabwire/frame/v3/security"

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

// withClaims makes req a verified operator-tenancy request with roles. It
// also sets what the gate would establish (operator, reason), for tests
// that call a handler directly.
func withClaims(req *http.Request, roles ...string) *http.Request {
	req = asVerified(req, operatorClaims(roles...))
	ctx := context.WithValue(req.Context(), adminCtxKey{}, adminContext{actor: "p1"})
	return req.WithContext(ctx)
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
	err     error
	calls   int
	profile string
}

func (f *fakeChecker) Check(_ context.Context, profileID string) error {
	f.calls++
	f.profile = profileID
	return f.err
}

func TestAdminGate_KetoCheck(t *testing.T) {
	t.Cleanup(func() { adminGate = testGate() })
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"allowed", nil, http.StatusTeapot},
		{"denied", errOperatorDenied, http.StatusForbidden},
		{"keto down fails closed", errors.New("dial keto: connection refused"), http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		fc := &fakeChecker{err: c.err}
		adminGate = testGate()
		adminGate.checker = fc
		mux, reached := crawlControlMux()
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, asVerified(httptest.NewRequest("GET", "/admin/settings", nil), operatorClaims("admin")))
		if rr.Code != c.want {
			t.Fatalf("%s: status %d want %d", c.name, rr.Code, c.want)
		}
		if *reached != (c.want == http.StatusTeapot) {
			t.Fatalf("%s: reached=%v", c.name, *reached)
		}
		if fc.calls != 1 || fc.profile != "p1" {
			t.Fatalf("%s: checker calls %d profile %q", c.name, fc.calls, fc.profile)
		}
	}
	// A non-admin role never reaches Keto.
	fc := &fakeChecker{}
	adminGate = testGate()
	adminGate.checker = fc
	mux, _ := crawlControlMux()
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest("GET", "/admin/settings", nil), operatorClaims("candidate")))
	if rr.Code != http.StatusForbidden || fc.calls != 0 {
		t.Fatalf("status %d calls %d", rr.Code, fc.calls)
	}
}

// The Keto object is the configured operator tenancy, never one taken from
// the caller's claims.
func TestKetoOperatorCheck_FixedObject(t *testing.T) {
	az := &recordingAuthorizer{allow: true}
	k := ketoOperatorCheck{authz: az, namespace: "service_opportunities", object: "t-op/p-op", permission: "crawl_operate"}
	if err := k.Check(context.Background(), "p1"); err != nil {
		t.Fatal(err)
	}
	if az.req.Object.ID != "t-op/p-op" || az.req.Object.Namespace != "service_opportunities" ||
		az.req.Subject.ID != "p1" || az.req.Permission != "crawl_operate" {
		t.Fatalf("request %+v", az.req)
	}
	az.allow = false
	if err := k.Check(context.Background(), "p1"); !errors.Is(err, errOperatorDenied) {
		t.Fatalf("denial: %v", err)
	}
}

type recordingAuthorizer struct {
	security.Authorizer
	allow bool
	req   security.CheckRequest
}

func (r *recordingAuthorizer) Check(_ context.Context, req security.CheckRequest) (security.CheckResult, error) {
	r.req = req
	return security.CheckResult{Allowed: r.allow}, nil
}

// H1: only admins of the operator tenancy pass. An admin of any other
// partition (a Hire workspace's admin, say) holds a verified admin token
// too, and is refused.
func TestAdminGate_PinsTheOperatorTenancy(t *testing.T) {
	t.Cleanup(func() { adminGate = testGate() })
	cases := []struct {
		name              string
		tenant, partition string
		want              int
	}{
		{"operator", testOpTenant, testOpPartition, http.StatusTeapot},
		{"hire workspace admin", "t-hire", "p-workspace", http.StatusForbidden},
		{"operator tenant, other partition", testOpTenant, "p-other", http.StatusForbidden},
		{"no tenancy in token", "", "", http.StatusForbidden},
	}
	for _, c := range cases {
		mux, reached := crawlControlMux()
		claims := operatorClaims("admin")
		claims.TenantID, claims.PartitionID = c.tenant, c.partition
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, asVerified(httptest.NewRequest("GET", "/admin/settings", nil), claims))
		if rr.Code != c.want || *reached != (c.want == http.StatusTeapot) {
			t.Fatalf("%s: status %d reached %v", c.name, rr.Code, *reached)
		}
	}
	// No operator tenancy configured: every request is refused.
	adminGate = adminAuthz{}
	mux, reached := crawlControlMux()
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest("GET", "/admin/settings", nil), operatorClaims("admin")))
	if rr.Code != http.StatusForbidden || *reached {
		t.Fatalf("unconfigured gate: %d", rr.Code)
	}
}

// Claims that did not come from a verified token (e.g. rebuilt from
// headers) never pass, whatever they say.
func TestAdminGate_IgnoresUnverifiedClaims(t *testing.T) {
	mux, reached := crawlControlMux()
	req := httptest.NewRequest("GET", "/admin/settings", nil)
	req.Header.Set("Authorization", "Bearer x.y.z")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req.WithContext(operatorClaims("admin").ClaimsToContext(req.Context())))
	if rr.Code != http.StatusUnauthorized || *reached {
		t.Fatalf("status %d", rr.Code)
	}
}

type authzCfg struct {
	mode string
	read bool
}

func (c authzCfg) GetAuthorizationMode() string      { return c.mode }
func (c authzCfg) AuthorizationServiceCanRead() bool { return c.read }

// With the admin surface on, the api refuses to start without an operator
// tenancy, or with a Keto namespace whose check would not be real (Frame's
// authorizer allows everything in disabled mode; nothing to ask without a
// read URI).
func TestConfigureAdminGate_RefusesUnsafeConfig(t *testing.T) {
	t.Cleanup(func() { adminGate = testGate() })
	ctx := context.Background()
	ok := authzCfg{mode: "enforced", read: true}
	full := func() adminGateOptions {
		return adminGateOptions{Enabled: true, TenantID: "t", PartitionID: "p",
			KetoNamespace: "service_opportunities", KetoPermission: "crawl_operate"}
	}
	cases := map[string]struct {
		cfg authorizationConfig
		o   func(adminGateOptions) adminGateOptions
	}{
		"no tenancy":           {ok, func(o adminGateOptions) adminGateOptions { o.TenantID = ""; return o }},
		"no keto (H-B)":        {ok, func(o adminGateOptions) adminGateOptions { o.KetoNamespace = ""; return o }},
		"stale keto object":    {ok, func(o adminGateOptions) adminGateOptions { o.KetoObject = "crawl"; return o }},
		"other tenancy object": {ok, func(o adminGateOptions) adminGateOptions { o.KetoObject = "t/other"; return o }},
		"no permission":        {ok, func(o adminGateOptions) adminGateOptions { o.KetoPermission = ""; return o }},
		"disabled mode":        {authzCfg{mode: "disabled", read: true}, func(o adminGateOptions) adminGateOptions { return o }},
		"no read uri":          {authzCfg{mode: "enforced"}, func(o adminGateOptions) adminGateOptions { return o }},
		"no authorizer":        {ok, func(o adminGateOptions) adminGateOptions { return o }},
	}
	for name, c := range cases {
		err := configureAdminGate(ctx, nil, c.cfg, c.o(full()))
		if err == nil {
			t.Fatalf("%s: must refuse to start", name)
		}
		if strings.HasSuffix(name, "object") && !strings.Contains(err.Error(), "ADMIN_KETO_OBJECT") {
			t.Fatalf("%s: refused for the wrong reason: %v", name, err)
		}
	}
	if err := configureAdminGate(ctx, nil, nil, adminGateOptions{}); err != nil {
		t.Fatalf("admin surface off: %v", err)
	}
	// Off, the gate still refuses everything (no checker).
	mux, reached := crawlControlMux()
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest("GET", "/admin/settings", nil), operatorClaims("admin")))
	if rr.Code != http.StatusForbidden || *reached {
		t.Fatalf("unconfigured gate: %d", rr.Code)
	}
}

// The configured gate checks service_opportunities:<tenant>/<partition>
// #crawl_operate, which tenancy maps to the partition's owner and admin
// roles. Owners and admins pass; members and profiles with no access do
// not (whatever role a token claims, Keto decides); removing the admin role
// takes access away on the next request.
func TestAdminGate_FollowsOperatorPartitionRoles(t *testing.T) {
	t.Cleanup(func() { adminGate = testGate() })
	const path = testOpTenant + "/" + testOpPartition
	keto := newRoleMappedKeto()
	keto.assign(path, "p-owner", "owner")
	keto.assign(path, "p-admin", "admin")
	keto.assign(path, "p-member", "member")
	keto.assign("t-op/p-other", "p-elsewhere", "admin")
	adminGate = testGate()
	adminGate.checker = ketoOperatorCheck{authz: keto, namespace: "service_opportunities", object: path, permission: "crawl_operate"}

	request := func(profileID string, roles ...string) int {
		mux, _ := crawlControlMux()
		c := operatorClaims(roles...)
		c.ProfileID = profileID
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, asVerified(httptest.NewRequest("GET", "/admin/settings", nil), c))
		return rr.Code
	}
	cases := []struct {
		name    string
		profile string
		roles   []string
		want    int
	}{
		{"owner", "p-owner", []string{"owner"}, http.StatusTeapot},
		{"admin", "p-admin", []string{"admin"}, http.StatusTeapot},
		{"member token", "p-member", []string{"member"}, http.StatusForbidden},
		{"member whose token claims admin", "p-member", []string{"admin"}, http.StatusForbidden},
		{"no access to the partition", "p-stranger", []string{"admin"}, http.StatusForbidden},
		{"admin of another partition", "p-elsewhere", []string{"admin"}, http.StatusForbidden},
	}
	for _, c := range cases {
		if got := request(c.profile, c.roles...); got != c.want {
			t.Fatalf("%s: status %d want %d", c.name, got, c.want)
		}
	}

	keto.revoke(path, "p-admin", "admin")
	if got := request("p-admin", "admin"); got != http.StatusForbidden {
		t.Fatalf("after the admin role is removed: status %d want 403", got)
	}
	if got := request("p-owner", "owner"); got != http.StatusTeapot {
		t.Fatalf("owner after another admin's removal: status %d", got)
	}
}

// roleMappedKeto is a Keto stand-in for the service_opportunities OPL: it
// holds role tuples per object and permits crawl_operate to owner and admin.
type roleMappedKeto struct {
	security.Authorizer
	mu    sync.Mutex
	roles map[string]map[string]string // object -> profile -> role
}

func newRoleMappedKeto() *roleMappedKeto {
	return &roleMappedKeto{roles: map[string]map[string]string{}}
}

func (k *roleMappedKeto) assign(object, profileID, role string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.roles[object] == nil {
		k.roles[object] = map[string]string{}
	}
	k.roles[object][profileID] = role
}

func (k *roleMappedKeto) revoke(object, profileID, role string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.roles[object][profileID] == role {
		delete(k.roles[object], profileID)
	}
}

func (k *roleMappedKeto) Check(_ context.Context, req security.CheckRequest) (security.CheckResult, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if req.Object.Namespace != "service_opportunities" || req.Permission != "crawl_operate" ||
		req.Subject.Namespace != "profile_user" {
		return security.CheckResult{}, nil
	}
	role := k.roles[req.Object.ID][req.Subject.ID]
	return security.CheckResult{Allowed: role == "owner" || role == "admin"}, nil
}

// A verified admin token without an operator profile cannot act (every
// change is audited against the profile).
func TestAdminGate_RequiresOperatorProfile(t *testing.T) {
	mux, reached := crawlControlMux()
	req := httptest.NewRequest("GET", "/admin/settings", nil)
	req.Header.Set("Authorization", "Bearer x.y.z")
	c := operatorClaims("admin")
	c.ProfileID, c.Subject = "", ""
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(req, c))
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

	req := asVerified(httptest.NewRequest("POST", "/admin/sources/s1/pause", strings.NewReader(`{"reason":"board is down"}`)), operatorClaims("admin"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", rr.Code, rr.Body)
	}
	// The reason rides in the JSON body; the handler's strict decoder never
	// sees it.
	body := `{"crawl_interval_sec": 7200, "country": "KE", "reason": "new cadence"}`
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest("PUT", "/admin/sources/s1", strings.NewReader(body)), operatorClaims("admin")))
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
		var s adminaudit.SourceView
		_ = json.Unmarshal(b, &s)
		return s.Status
	}
	if status(pause.Before) != domain.SourceActive || status(pause.After) != domain.SourcePaused {
		t.Fatalf("pause before %v after %v", pause.Before, pause.After)
	}
	upd := rec.changes[1]
	if upd.Reason != "new cadence" {
		t.Fatalf("update reason %q", upd.Reason)
	}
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
	// Cross-store change: an intent row before matching is called, then the
	// outcome.
	if len(rec.changes) != 2 || rec.changes[0].Phase != "intent" || rec.changes[1].Phase != "outcome" ||
		rec.changes[0].Action != "matches.retire" || rec.changes[0].ActorID != "p1" {
		t.Fatalf("audit %+v", rec.changes)
	}
	after, _ := rec.changes[1].After.(map[string]any)
	if after["would_retire"] != float64(7) || after["per_listing"] != nil {
		t.Fatalf("audit keeps a summary, not the per-listing detail: %v", after)
	}
}

type fakeAuthenticator struct{ roles []string }

func (f fakeAuthenticator) Authenticate(ctx context.Context, token string, _ ...security.AuthOption) (context.Context, error) {
	if token != "good.jwt.token" {
		return ctx, errors.New("signature invalid")
	}
	c := &security.AuthenticationClaims{Roles: f.roles, ProfileID: "p1", TenantID: testOpTenant, PartitionID: testOpPartition}
	return security.VerifiedTokenClaimsToContext(c.ClaimsToContext(ctx), c), nil
}

// The api verifies the JWT itself (the edge does not): a forged or
// unverifiable token is 401 whatever roles it claims, a verified admin passes.
func TestAdminGate_VerifiesTheJWT(t *testing.T) {
	t.Cleanup(func() { adminGate = testGate() })
	run := func(token string, roles ...string) int {
		adminGate = testGate()
		adminGate.authenticator = fakeAuthenticator{roles: roles}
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
	adminGate = testGate()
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

// A non-string reason is refused before the handler runs.
func TestAdminGate_ReasonMustBeAString(t *testing.T) {
	mux, reached := crawlControlMux()
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest("PUT", "/admin/settings/reconcile.mode", strings.NewReader(`{"reason": 5}`)), operatorClaims("admin")))
	if rr.Code != http.StatusBadRequest || *reached {
		t.Fatalf("status %d", rr.Code)
	}
}

type failingRecorder struct{}

func (failingRecorder) Record(context.Context, adminaudit.Change) error { return errors.New("db down") }

// M-C: a cross-store change whose intent cannot be recorded is not
// attempted.
func TestRefanoutProxy_RefusedWhenIntentNotRecorded(t *testing.T) {
	called := false
	matching := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true }))
	defer matching.Close()
	prev := adminAudit
	adminAudit = failingRecorder{}
	t.Cleanup(func() { adminAudit = prev })
	a := &crawlControlAdmin{d: crawlControlDeps{Matching: newMatchingAdminProxy(context.Background(), matching.URL)}}
	rr := httptest.NewRecorder()
	a.handleRefanout(rr, withClaims(httptest.NewRequest("POST", "/admin/ops/refanout?retire=true&confirm=true", nil), "admin"))
	if rr.Code != http.StatusServiceUnavailable || called {
		t.Fatalf("status %d, matching called %v", rr.Code, called)
	}
}

func TestClosedReleaseRefusals(t *testing.T) {
	for err, code := range map[error]string{
		jobqueue.ErrNotParked: "not_parked", jobqueue.ErrParkStale: "park_stale",
		jobqueue.ErrReleaseBusy: "release_busy", jobqueue.ErrReleaseTooLarge: "release_too_large",
	} {
		if got := closedReleaseRefusal(fmt.Errorf("wrapped: %w", err)); got != code || closedReleaseMessages[got] == "" {
			t.Fatalf("%v: %q", err, got)
		}
	}
	if closedReleaseRefusal(errors.New("db down")) != "" {
		t.Fatal("other errors are not refusals")
	}
}

// Without the audit log (admin setup failed), no admin route runs, reads
// included: nothing happens unaudited.
func TestAdminGate_FailsClosedWithoutAuditLog(t *testing.T) {
	prev := adminAudit
	adminAudit = nil
	t.Cleanup(func() { adminAudit = prev })
	mux, reached := crawlControlMux()
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest("GET", "/admin/settings", nil), operatorClaims("admin")))
	if rr.Code != http.StatusServiceUnavailable || *reached {
		t.Fatalf("status %d reached %v", rr.Code, *reached)
	}
	called := false
	h := requireAdmin(func(http.ResponseWriter, *http.Request) { called = true })
	rr = httptest.NewRecorder()
	h(rr, asVerified(httptest.NewRequest("POST", "/admin/flags/f1/resolve", strings.NewReader(`{"action":"hide"}`)), operatorClaims("admin")))
	if rr.Code != http.StatusServiceUnavailable || called {
		t.Fatalf("flag resolve without audit: %d %v", rr.Code, called)
	}
}
