package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/freshness"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// fakeSourceRepo is an in-memory sourceAdminRepo for handler tests.
type fakeSourceRepo struct {
	rows    map[string]*domain.Source
	signals map[string]freshness.SourceSignals
}

func newFakeSourceRepo() *fakeSourceRepo { return &fakeSourceRepo{rows: map[string]*domain.Source{}} }

func (f *fakeSourceRepo) GetByID(_ context.Context, id string) (*domain.Source, error) {
	s, ok := f.rows[id]
	if !ok {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}

func (f *fakeSourceRepo) Create(_ context.Context, s *domain.Source) error {
	if s.ID == "" {
		s.ID = "id-" + strconvI(len(f.rows)+1)
	}
	f.rows[s.ID] = s
	return nil
}

func strconvI(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func (f *fakeSourceRepo) Update(_ context.Context, id string, fields map[string]any) error {
	s, ok := f.rows[id]
	if !ok {
		return nil
	}
	if v, ok := fields["name"].(string); ok {
		s.Name = v
	}
	if v, ok := fields["country"].(string); ok {
		s.Country = v
	}
	if v, ok := fields["language"].(string); ok {
		s.Language = v
	}
	if v, ok := fields["priority"].(domain.Priority); ok {
		s.Priority = v
	}
	if v, ok := fields["crawl_interval_sec"].(int); ok {
		s.CrawlIntervalSec = v
	}
	if v, ok := fields["kinds"].([]string); ok {
		s.Kinds = pq.StringArray(v)
	}
	if v, ok := fields["required_attributes_by_kind"].(map[string][]string); ok {
		s.RequiredAttributesByKind = v
	}
	if v, ok := fields["auto_approve"].(bool); ok {
		s.AutoApprove = v
	}
	if v, ok := fields["extraction_prompt_extension"].(string); ok {
		s.ExtractionPromptExtension = v
	}
	return nil
}

func (f *fakeSourceRepo) HardDelete(_ context.Context, id string) error {
	delete(f.rows, id)
	return nil
}

func (f *fakeSourceRepo) DisableSource(_ context.Context, id string) error {
	if s, ok := f.rows[id]; ok {
		s.Status = domain.SourceDisabled
	}
	return nil
}

func (f *fakeSourceRepo) PauseSource(_ context.Context, id string) error {
	if s, ok := f.rows[id]; ok {
		s.Status = domain.SourcePaused
	}
	return nil
}

func (f *fakeSourceRepo) EnableSource(_ context.Context, id string) error {
	if s, ok := f.rows[id]; ok {
		s.Status = domain.SourceActive
	}
	return nil
}

func (f *fakeSourceRepo) StopSource(_ context.Context, id, operator string, at time.Time) error {
	if s, ok := f.rows[id]; ok {
		s.Status = domain.SourceDisabled
		s.LastStoppedAt = &at
		s.LastStoppedBy = operator
	}
	return nil
}

func (f *fakeSourceRepo) StartSource(_ context.Context, id string) error {
	if s, ok := f.rows[id]; ok {
		s.Status = domain.SourceActive
		s.ConsecutiveFailures = 0
	}
	return nil
}

func (f *fakeSourceRepo) Approve(_ context.Context, id, operator string, at time.Time) error {
	if s, ok := f.rows[id]; ok {
		s.Status = domain.SourceActive
		s.ApprovedAt = &at
		s.ApprovedBy = operator
	}
	return nil
}

func (f *fakeSourceRepo) ApproveDiscovered(_ context.Context, id, operator string, at time.Time) (bool, error) {
	s, ok := f.rows[id]
	if !ok || s.Status != domain.SourcePaused || s.DiscoveryReview != domain.DiscoveryReviewPending {
		return false, nil
	}
	s.Status = domain.SourceActive
	s.DiscoveryReview = domain.DiscoveryReviewAccepted
	s.ApprovedAt = &at
	s.ApprovedBy = operator
	return true, nil
}

func (f *fakeSourceRepo) Reject(_ context.Context, id, reason string) error {
	if s, ok := f.rows[id]; ok {
		s.Status = domain.SourceRejected
		s.RejectionReason = reason
		if s.DiscoveryReview == domain.DiscoveryReviewPending {
			s.DiscoveryReview = domain.DiscoveryReviewDismissed
		}
	}
	return nil
}

func (f *fakeSourceRepo) ListDiscoveryQueue(ctx context.Context, statuses []domain.SourceStatus, limit int) ([]*domain.Source, error) {
	out, err := f.ListByStatuses(ctx, statuses, limit)
	if err != nil {
		return nil, err
	}
	for _, s := range f.rows {
		if s.DiscoveryReview == domain.DiscoveryReviewPending && !slices.Contains(statuses, s.Status) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeSourceRepo) ListWithFilters(_ context.Context, fl repository.ListFilter) ([]*domain.Source, int64, error) {
	out := []*domain.Source{}
	for _, s := range f.rows {
		if fl.Status != "" && s.Status != fl.Status {
			continue
		}
		if fl.Type != "" && s.Type != fl.Type {
			continue
		}
		if fl.Country != "" && s.Country != fl.Country {
			continue
		}
		if fl.Review != "" && s.DiscoveryReview != fl.Review {
			continue
		}
		if fl.Kind != "" {
			match := false
			for _, k := range s.Kinds {
				if k == fl.Kind {
					match = true
					break
				}
			}
			if !match {
				continue
			}
		}
		out = append(out, s)
	}
	return out, int64(len(out)), nil
}

// LoadSignals + UpdateScoreAndNextCrawl satisfy the AdaptiveScorer
// slice of sourceAdminRepo. Tests that exercise the rescore handler
// override these fields via the test helper; the defaults return
// "no signals" so unrelated tests aren't accidentally coupled.
func (f *fakeSourceRepo) LoadSignals(_ context.Context) (map[string]freshness.SourceSignals, error) {
	if f.signals != nil {
		return f.signals, nil
	}
	return map[string]freshness.SourceSignals{}, nil
}

func (f *fakeSourceRepo) UpdateScoreAndNextCrawl(_ context.Context, id string, score float64, nextCrawlAt time.Time) error {
	if s, ok := f.rows[id]; ok {
		s.Score = score
		s.NextCrawlAt = nextCrawlAt
	}
	return nil
}

func (f *fakeSourceRepo) ListByStatuses(_ context.Context, statuses []domain.SourceStatus, _ int) ([]*domain.Source, error) {
	want := map[domain.SourceStatus]bool{}
	for _, s := range statuses {
		want[s] = true
	}
	out := []*domain.Source{}
	for _, s := range f.rows {
		if want[s.Status] {
			out = append(out, s)
		}
	}
	return out, nil
}

// fakeDispatcher records VerifyAndPersist calls and returns a canned report.
type fakeDispatcher struct {
	calls       []string
	report      *domain.VerificationReport
	err         error
	persistFail bool
}

func (f *fakeDispatcher) Verify(_ context.Context, id string) (*domain.Source, *domain.VerificationReport, error) {
	f.calls = append(f.calls, id)
	rep := f.report
	if rep == nil {
		t := time.Now().UTC()
		rep = &domain.VerificationReport{
			StartedAt:      t,
			CompletedAt:    &t,
			URLValid:       true,
			BlocklistClean: true,
			KindsKnown:     true,
			Reachable:      true,
			OptOutClear:    true,
			OverallPass:    true,
		}
	}
	if f.err != nil && !f.persistFail {
		return nil, nil, f.err
	}
	return &domain.Source{BaseModel: domain.BaseModel{ID: id}}, rep, nil
}

func (f *fakeDispatcher) Persist(_ context.Context, _ *domain.Source, _ *domain.VerificationReport) error {
	if f.persistFail {
		return f.err
	}
	return nil
}

// adminTestHarness builds a sourcesAdmin with fakes and registers the
// handlers on a fresh ServeMux.
func adminTestHarness(t *testing.T) (*sourcesAdmin, *fakeSourceRepo, *fakeDispatcher, *http.ServeMux) {
	t.Helper()

	yaml := `
kind: job
display_name: Job
issuing_entity_label: Company
url_prefix: jobs
universal_required: [title]
kind_required: []
kind_optional: []
extraction_prompt: ""
`
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/job.yaml", []byte(yaml), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	reg, err := opportunity.LoadFromDir(dir)
	if err != nil {
		t.Fatalf("load registry: %v", err)
	}

	repo := newFakeSourceRepo()
	disp := &fakeDispatcher{}
	a := &sourcesAdmin{repo: repo, dispatcher: disp, registry: reg}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/sources/discovered", requireAdmin(a.handleListDiscovered))
	mux.HandleFunc("POST /admin/sources/{id}/verify", requireAdmin(a.handleVerify))
	mux.HandleFunc("POST /admin/sources/{id}/approve", requireAdmin(a.handleApprove))
	mux.HandleFunc("POST /admin/sources/{id}/reject", requireAdmin(a.handleReject))
	mux.HandleFunc("POST /admin/sources/{id}/pause", requireAdmin(a.handlePause))
	mux.HandleFunc("POST /admin/sources/{id}/resume", requireAdmin(a.handleResume))
	mux.HandleFunc("POST /admin/sources/{id}/stop", requireAdmin(a.handleStop))
	mux.HandleFunc("POST /admin/sources/{id}/start", requireAdmin(a.handleStart))
	mux.HandleFunc("GET /admin/sources/{id}", requireAdmin(a.handleGet))
	mux.HandleFunc("PUT /admin/sources/{id}", requireAdmin(a.handleUpdate))
	mux.HandleFunc("DELETE /admin/sources/{id}", requireAdmin(a.handleDelete))
	mux.HandleFunc("GET /admin/sources", requireAdmin(a.handleList))
	mux.HandleFunc("POST /admin/sources", requireAdmin(a.handleCreate))

	return a, repo, disp, mux
}

// setAdminAuth attaches an admin Bearer header AND admin-role claims
// to the request context, matching what Frame's security middleware
// would do upstream in production. Required by requireAdmin, which
// gates on both the header and the 'admin' role in claims.
func setAdminAuth(req *http.Request) {
	*req = *asVerified(req, operatorClaims("admin"))
}

func TestSourcesAdmin_RequireAdmin(t *testing.T) {
	_, _, _, mux := adminTestHarness(t)
	req := httptest.NewRequest("GET", "/admin/sources", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rr.Code)
	}
}

func TestSourcesAdmin_CreateAndGet(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)

	body := map[string]any{
		"type":     "api",
		"base_url": "https://remoteok.com",
		"kinds":    []string{"job"},
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/admin/sources", bytes.NewReader(raw))
	setAdminAuth(req)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: got %d body=%s", rr.Code, rr.Body.String())
	}

	var created domain.Source
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.Status != domain.SourcePending {
		t.Errorf("status=%q want pending", created.Status)
	}
	if created.AutoApprove {
		t.Errorf("AutoApprove=true; operator-created sources should default to false so they walk through verify→approve")
	}
	if _, ok := repo.rows[created.ID]; !ok {
		t.Errorf("created source not in repo")
	}

	// GET it back.
	getReq := httptest.NewRequest("GET", "/admin/sources/"+created.ID, nil)
	setAdminAuth(getReq)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, getReq)
	if rr2.Code != http.StatusOK {
		t.Fatalf("get: %d", rr2.Code)
	}
}

func TestSourcesAdmin_CreateRejectsUnknownKind(t *testing.T) {
	_, _, _, mux := adminTestHarness(t)

	body := map[string]any{
		"type":     "api",
		"base_url": "https://example.com",
		"kinds":    []string{"definitely-not-a-kind"},
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/admin/sources", bytes.NewReader(raw))
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("unknown_kind")) {
		t.Errorf("expected unknown_kind error, got %s", rr.Body.String())
	}
}

func TestSourcesAdmin_CreateRejectsBlockedURL(t *testing.T) {
	_, _, _, mux := adminTestHarness(t)
	body := map[string]any{
		"type":     "generic_html",
		"base_url": "https://www.google.com/about/careers",
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/admin/sources", bytes.NewReader(raw))
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rr.Code)
	}
}

// A site on the crawl opt-out list cannot be added as a source; a board
// whose terms once kept it out can.
func TestSourcesAdmin_CreateRejectsOptedOutSite(t *testing.T) {
	a, _, _, mux := adminTestHarness(t)
	a.optOuts = crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
		{Kind: crawlpolicy.OptOutBrand, Value: "jobberman"},
	}))
	for base, want := range map[string]int{
		"https://www.jobberman.com.gh":     http.StatusBadRequest,
		"https://www.brightermonday.co.ke": http.StatusCreated,
	} {
		raw, _ := json.Marshal(map[string]any{"type": "generic_html", "base_url": base, "kinds": []string{"job"}})
		req := httptest.NewRequest("POST", "/admin/sources", bytes.NewReader(raw))
		setAdminAuth(req)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != want {
			t.Fatalf("%s: got %d, want %d (%s)", base, rr.Code, want, rr.Body.String())
		}
	}
}

func TestSourcesAdmin_GetNotFound(t *testing.T) {
	_, _, _, mux := adminTestHarness(t)
	req := httptest.NewRequest("GET", "/admin/sources/nope", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rr.Code)
	}
}

func TestSourcesAdmin_Verify(t *testing.T) {
	_, repo, disp, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Type:      domain.SourceAPI,
		BaseURL:   "https://remoteok.com",
		Status:    domain.SourcePending,
		Kinds:     pq.StringArray{"job"},
	}
	req := httptest.NewRequest("POST", "/admin/sources/s1/verify", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("verify: %d body=%s", rr.Code, rr.Body.String())
	}
	if len(disp.calls) != 1 {
		t.Errorf("dispatcher not invoked: %v", disp.calls)
	}
}

func TestSourcesAdmin_VerifyErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
		want string
	}{
		{"missing source", fmt.Errorf("load: %w", sourceverify.ErrSourceNotFound), http.StatusNotFound, "not_found"},
		{"not configured", sourceverify.ErrNotConfigured, http.StatusServiceUnavailable, "not_configured"},
		{"other failure", errors.New("db down"), http.StatusInternalServerError, "verify_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, disp, mux := adminTestHarness(t)
			disp.err = tc.err
			req := httptest.NewRequest("POST", "/admin/sources/nope/verify", nil)
			setAdminAuth(req)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			if rr.Code != tc.code || !strings.Contains(rr.Body.String(), `"`+tc.want+`"`) {
				t.Fatalf("got %d %s, want %d %s", rr.Code, rr.Body.String(), tc.code, tc.want)
			}
		})
	}
}

func TestSourcesAdmin_ApproveRequiresVerified(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Status:    domain.SourcePending, // not verified yet
	}
	req := httptest.NewRequest("POST", "/admin/sources/s1/approve", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d", rr.Code)
	}
}

func TestSourcesAdmin_ApproveTransitionsToActive(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Status:    domain.SourceVerified,
	}
	req := httptest.NewRequest("POST", "/admin/sources/s1/approve", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	if repo.rows["s1"].Status != domain.SourceActive {
		t.Errorf("not active: %q", repo.rows["s1"].Status)
	}
}

func TestSourcesAdmin_Reject(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Status:    domain.SourceVerifying,
	}
	req := httptest.NewRequest("POST", "/admin/sources/s1/reject?reason=bad+robots", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if repo.rows["s1"].Status != domain.SourceRejected {
		t.Errorf("not rejected: %q", repo.rows["s1"].Status)
	}
	if repo.rows["s1"].RejectionReason != "bad robots" {
		t.Errorf("reason=%q", repo.rows["s1"].RejectionReason)
	}
}

func TestSourcesAdmin_PauseAndResume(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Status:    domain.SourceActive,
	}
	pause := httptest.NewRequest("POST", "/admin/sources/s1/pause", nil)
	setAdminAuth(pause)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, pause)
	if rr.Code != http.StatusOK {
		t.Fatalf("pause: %d", rr.Code)
	}
	if repo.rows["s1"].Status != domain.SourcePaused {
		t.Errorf("not paused: %q", repo.rows["s1"].Status)
	}

	resume := httptest.NewRequest("POST", "/admin/sources/s1/resume", nil)
	setAdminAuth(resume)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, resume)
	if rr2.Code != http.StatusOK {
		t.Fatalf("resume: %d", rr2.Code)
	}
	if repo.rows["s1"].Status != domain.SourceActive {
		t.Errorf("not active: %q", repo.rows["s1"].Status)
	}
}

func TestSourcesAdmin_StopAndStart(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Status:    domain.SourceActive,
	}

	stop := httptest.NewRequest("POST", "/admin/sources/s1/stop", nil)
	setAdminAuth(stop)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, stop)
	if rr.Code != http.StatusOK {
		t.Fatalf("stop: %d body=%s", rr.Code, rr.Body.String())
	}
	if repo.rows["s1"].Status != domain.SourceDisabled {
		t.Errorf("not disabled: %q", repo.rows["s1"].Status)
	}
	if repo.rows["s1"].LastStoppedAt == nil {
		t.Errorf("last_stopped_at was not set")
	}
	if repo.rows["s1"].LastStoppedBy == "" {
		t.Errorf("last_stopped_by was empty")
	}

	// Second stop should 409.
	stop2 := httptest.NewRequest("POST", "/admin/sources/s1/stop", nil)
	setAdminAuth(stop2)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, stop2)
	if rr2.Code != http.StatusConflict {
		t.Errorf("expected 409 on double-stop, got %d", rr2.Code)
	}

	start := httptest.NewRequest("POST", "/admin/sources/s1/start", nil)
	setAdminAuth(start)
	rr3 := httptest.NewRecorder()
	mux.ServeHTTP(rr3, start)
	if rr3.Code != http.StatusOK {
		t.Fatalf("start: %d body=%s", rr3.Code, rr3.Body.String())
	}
	if repo.rows["s1"].Status != domain.SourceActive {
		t.Errorf("not active: %q", repo.rows["s1"].Status)
	}
}

func TestSourcesAdmin_StartRequiresDisabled(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Status:    domain.SourceActive, // not stopped
	}
	req := httptest.NewRequest("POST", "/admin/sources/s1/start", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict {
		t.Errorf("expected 409, got %d", rr.Code)
	}
}

func TestSourcesAdmin_StopNotFound(t *testing.T) {
	_, _, _, mux := adminTestHarness(t)
	req := httptest.NewRequest("POST", "/admin/sources/missing/stop", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rr.Code)
	}
}

func TestSourcesAdmin_DeleteSoftAndHard(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{BaseModel: domain.BaseModel{ID: "s1"}, Status: domain.SourceActive}
	repo.rows["s2"] = &domain.Source{BaseModel: domain.BaseModel{ID: "s2"}, Status: domain.SourceActive}

	soft := httptest.NewRequest("DELETE", "/admin/sources/s1", nil)
	setAdminAuth(soft)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, soft)
	if rr.Code != http.StatusOK {
		t.Fatalf("soft delete: %d", rr.Code)
	}
	if repo.rows["s1"].Status != domain.SourceDisabled {
		t.Errorf("soft-deleted source must end in disabled state, got %q", repo.rows["s1"].Status)
	}

	hard := httptest.NewRequest("DELETE", "/admin/sources/s2?hard=true", nil)
	setAdminAuth(hard)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, hard)
	if rr2.Code != http.StatusOK {
		t.Fatalf("hard delete: %d", rr2.Code)
	}
	if _, ok := repo.rows["s2"]; ok {
		t.Errorf("hard delete left row in repo")
	}
}

func TestSourcesAdmin_ListWithFilters(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["a"] = &domain.Source{BaseModel: domain.BaseModel{ID: "a"}, Status: domain.SourceActive, Kinds: pq.StringArray{"job"}}
	repo.rows["b"] = &domain.Source{BaseModel: domain.BaseModel{ID: "b"}, Status: domain.SourcePending, Kinds: pq.StringArray{"job"}}

	req := httptest.NewRequest("GET", "/admin/sources?status=pending", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("list: %d", rr.Code)
	}
	var resp struct {
		Sources []*domain.Source `json:"sources"`
		Total   int64            `json:"total"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Total != 1 || len(resp.Sources) != 1 || resp.Sources[0].ID != "b" {
		t.Errorf("unexpected list result: %+v", resp)
	}
}

func TestSourcesAdmin_ListDiscovered(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["a"] = &domain.Source{BaseModel: domain.BaseModel{ID: "a"}, Status: domain.SourceActive}
	repo.rows["b"] = &domain.Source{BaseModel: domain.BaseModel{ID: "b"}, Status: domain.SourcePending}
	repo.rows["c"] = &domain.Source{BaseModel: domain.BaseModel{ID: "c"}, Status: domain.SourceVerified}

	req := httptest.NewRequest("GET", "/admin/sources/discovered", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("discovered: %d", rr.Code)
	}
	var resp struct {
		Sources []*domain.Source `json:"sources"`
		Count   int              `json:"count"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Count != 2 {
		t.Errorf("count=%d want 2", resp.Count)
	}
}

// The onboarding queue holds the paused sources automatic discovery
// proposed, beside the verify lifecycle; a decided discovery leaves it.
func TestSourcesAdmin_ListDiscoveredIncludesPausedPendingReview(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["proposed"] = &domain.Source{BaseModel: domain.BaseModel{ID: "proposed"}, Status: domain.SourcePaused,
		DiscoveredBy: "ats:workable", DiscoveryReview: domain.DiscoveryReviewPending}
	repo.rows["accepted"] = &domain.Source{BaseModel: domain.BaseModel{ID: "accepted"}, Status: domain.SourceActive,
		DiscoveredBy: "ats:workable", DiscoveryReview: domain.DiscoveryReviewAccepted}
	repo.rows["operator-paused"] = &domain.Source{BaseModel: domain.BaseModel{ID: "operator-paused"}, Status: domain.SourcePaused}
	repo.rows["pending"] = &domain.Source{BaseModel: domain.BaseModel{ID: "pending"}, Status: domain.SourcePending}

	req := httptest.NewRequest("GET", "/admin/sources/discovered", nil)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var resp struct {
		Sources []*domain.Source `json:"sources"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	var ids []string
	for _, s := range resp.Sources {
		ids = append(ids, s.ID)
	}
	require.ElementsMatch(t, []string{"proposed", "pending"}, ids)
}

func TestSourcesAdmin_ListFiltersOnReview(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["proposed"] = &domain.Source{BaseModel: domain.BaseModel{ID: "proposed"}, Status: domain.SourcePaused,
		DiscoveryReview: domain.DiscoveryReviewPending}
	repo.rows["plain"] = &domain.Source{BaseModel: domain.BaseModel{ID: "plain"}, Status: domain.SourcePaused}

	cases := []struct {
		name     string
		query    string
		wantCode int
		wantIDs  []string
	}{
		{"pending review only", "review=pending", http.StatusOK, []string{"proposed"}},
		{"no filter", "", http.StatusOK, []string{"proposed", "plain"}},
		{"unknown review", "review=maybe", http.StatusBadRequest, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/admin/sources?"+tc.query, nil)
			setAdminAuth(req)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			require.Equal(t, tc.wantCode, rr.Code, rr.Body.String())
			if tc.wantIDs == nil {
				return
			}
			var resp struct {
				Sources []*domain.Source `json:"sources"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
			var ids []string
			for _, s := range resp.Sources {
				ids = append(ids, s.ID)
			}
			require.ElementsMatch(t, tc.wantIDs, ids)
		})
	}
}

// Approve activates a discovered source pending review straight from
// paused, and still refuses an operator-paused source.
func TestSourcesAdmin_ApproveDiscovered(t *testing.T) {
	cases := []struct {
		name       string
		src        domain.Source
		wantCode   int
		wantStatus domain.SourceStatus
		wantReview domain.DiscoveryReview
	}{
		{"discovered pending review", domain.Source{Status: domain.SourcePaused, DiscoveryReview: domain.DiscoveryReviewPending},
			http.StatusOK, domain.SourceActive, domain.DiscoveryReviewAccepted},
		{"operator paused", domain.Source{Status: domain.SourcePaused},
			http.StatusConflict, domain.SourcePaused, domain.DiscoveryReviewNone},
		{"discovered but already dismissed", domain.Source{Status: domain.SourceDisabled, DiscoveryReview: domain.DiscoveryReviewDismissed},
			http.StatusConflict, domain.SourceDisabled, domain.DiscoveryReviewDismissed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, repo, _, mux := adminTestHarness(t)
			src := tc.src
			src.ID = "s1"
			repo.rows["s1"] = &src
			req := httptest.NewRequest("POST", "/admin/sources/s1/approve", nil)
			setAdminAuth(req)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			require.Equal(t, tc.wantCode, rr.Code, rr.Body.String())
			require.Equal(t, tc.wantStatus, repo.rows["s1"].Status)
			require.Equal(t, tc.wantReview, repo.rows["s1"].DiscoveryReview)
		})
	}
}

func TestSourcesAdmin_UpdateValidates(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["s1"] = &domain.Source{BaseModel: domain.BaseModel{ID: "s1"}, Status: domain.SourceActive}

	body := map[string]any{"crawl_interval_sec": 30} // below 60s minimum
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("PUT", "/admin/sources/s1", bytes.NewReader(raw))
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rr.Code)
	}
}

func TestSourcesAdmin_Update_ExtractionPromptExtension(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["src-prompt-1"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "src-prompt-1"},
		Type:      domain.SourceGenericHTML,
		BaseURL:   "https://x",
		Country:   "US",
		Status:    domain.SourceActive,
	}

	body := map[string]any{
		"extraction_prompt_extension": "Look for salary in data-salary attribute.",
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("PUT", "/admin/sources/src-prompt-1", bytes.NewReader(raw))
	setAdminAuth(req)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK && rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d; body=%s", rr.Code, rr.Body.String())
	}
	got := repo.rows["src-prompt-1"]
	if got.ExtractionPromptExtension != "Look for salary in data-salary attribute." {
		t.Fatalf("extension not persisted: %q", got.ExtractionPromptExtension)
	}
}

func TestSourcesAdmin_Update_ExtensionTooLong(t *testing.T) {
	_, repo, _, mux := adminTestHarness(t)
	repo.rows["src-prompt-2"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "src-prompt-2"},
		Type:      domain.SourceGenericHTML,
		BaseURL:   "https://x",
		Country:   "US",
		Status:    domain.SourceActive,
	}
	big := make([]byte, 4097)
	for i := range big {
		big[i] = 'x'
	}
	body := map[string]any{"extraction_prompt_extension": string(big)}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("PUT", "/admin/sources/src-prompt-2", bytes.NewReader(raw))
	setAdminAuth(req)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d; want 400 (>4KB extension)", rr.Code)
	}
}
