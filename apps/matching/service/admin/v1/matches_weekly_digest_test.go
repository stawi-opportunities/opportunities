package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

type fakeActiveLister struct {
	members []DigestAudienceMember
	err     error
	pages   int
}

// ListActivePage pages members by ascending ID like the repository.
func (f *fakeActiveLister) ListActivePage(_ context.Context, after string, limit int) ([]DigestAudienceMember, error) {
	if f.err != nil {
		return nil, f.err
	}
	sorted := slices.Clone(f.members)
	slices.SortFunc(sorted, func(a, b DigestAudienceMember) int { return strings.Compare(a.ID, b.ID) })
	f.pages++
	out := []DigestAudienceMember{}
	for _, m := range sorted {
		if m.ID > after && len(out) < limit {
			out = append(out, m)
		}
	}
	return out, nil
}

type fakeIndexReader struct {
	byID map[string]*matching.CandidateIndex
}

func (f *fakeIndexReader) Get(_ context.Context, id string) (*matching.CandidateIndex, error) {
	if ci, ok := f.byID[id]; ok {
		return ci, nil
	}
	return nil, matching.ErrNotFound
}

type fakeUnseenSource struct {
	mu       sync.Mutex
	top      []matching.DigestMatch
	listErr  error
	receipts []matching.DigestMatch
	released []string
	candIDs  []string
}

func (f *fakeUnseenSource) ListTopUnseenMatchesForDigest(_ context.Context, candidateID, channel string, minScore float64, limit int) ([]matching.DigestMatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	_ = candidateID
	_ = channel
	if limit <= 0 {
		limit = matching.PaidAlertMaxMatches
	}
	out := []matching.DigestMatch{}
	for _, m := range f.top {
		if m.Score >= matching.AlertFloor(minScore) && len(out) < limit {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeUnseenSource) ClaimAlertMatches(_ context.Context, candidateID string, ids []string, _ float64, limit int) ([]matching.DigestMatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.candIDs = append(f.candIDs, candidateID)
	out := []matching.DigestMatch{}
	for _, id := range ids {
		for _, m := range f.top {
			if m.OpportunityID == id && len(out) < limit {
				f.receipts = append(f.receipts, m)
				out = append(out, m)
			}
		}
	}
	return out, nil
}

func (f *fakeUnseenSource) ReleaseAlertMatches(_ context.Context, _ string, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, ids...)
	return nil
}

type captureNotificationService struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu  sync.Mutex
	got []*notificationv1.Notification
}

func (c *captureNotificationService) Send(
	_ context.Context,
	req *notificationv1.SendRequest,
	_ notificationv1connect.NotificationServiceSendServerStream,
) error {
	c.mu.Lock()
	c.got = append(c.got, req.GetData()...)
	c.mu.Unlock()
	return nil
}

func newAdminSvc(t *testing.T) (context.Context, *frame.Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("matches-digest-test"),
		frametests.WithNoopDriver(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	return ctx, svc
}

func entitled(id string) DigestAudienceMember {
	return DigestAudienceMember{
		ID: id, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true,
	}
}

func embedIdx(id string) *matching.CandidateIndex {
	return &matching.CandidateIndex{CandidateID: id, Embedding: []float32{0.1, 0.2}}
}

// Candidates without an index row (no embedding yet) are skipped, not
// failed — MatchInvoke is never invoked so the nil KNN/Store is safe.
func TestMatchesWeeklyDigestSkipsCandidatesWithoutIndex(t *testing.T) {
	_, svc := newAdminSvc(t)
	// Force weekly cadence so preference filter doesn't skip first.
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:            svc,
		Active:         &fakeActiveLister{members: []DigestAudienceMember{entitled("cnd_1"), entitled("cnd_2")}},
		Index:          &fakeIndexReader{byID: map[string]*matching.CandidateIndex{}},
		DefaultCadence: "weekly",
		WeeklyWeekday:  time.Monday,
		Location:       time.UTC,
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Audience != 2 || resp.Skipped != 2 || resp.Matched != 0 || resp.Failed != 0 {
		t.Fatalf("resp=%+v, want audience=2 skipped=2 matched=0 failed=0", resp)
	}
}

// An index row with an empty embedding is also skipped.
func TestMatchesWeeklyDigestSkipsEmptyEmbedding(t *testing.T) {
	_, svc := newAdminSvc(t)
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:            svc,
		Active:         &fakeActiveLister{members: []DigestAudienceMember{entitled("cnd_1")}},
		Index:          &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"cnd_1": {CandidateID: "cnd_1", Embedding: nil}}},
		DefaultCadence: "weekly",
		WeeklyWeekday:  time.Monday,
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Skipped != 1 || resp.Matched != 0 {
		t.Fatalf("resp=%+v, want skipped=1 matched=0", resp)
	}
}

func TestMatchesDigestSkipsOffPreference(t *testing.T) {
	_, svc := newAdminSvc(t)
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc: svc,
		Active: &fakeActiveLister{members: []DigestAudienceMember{
			{ID: "off", EmailDigest: "off", WeeklySummary: true, CommEmail: true},
		}},
		Index: &fakeIndexReader{byID: map[string]*matching.CandidateIndex{
			"off": {CandidateID: "off", Embedding: []float32{0.1}},
		}},
		DefaultCadence: "auto",
		WeeklyWeekday:  time.Monday,
		Location:       time.UTC,
		Now:            func() time.Time { return time.Date(2026, 7, 13, 9, 0, 0, 0, time.UTC) }, // Monday
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Skipped != 1 {
		t.Fatalf("resp=%+v want skipped=1 for off preference", resp)
	}
}

func TestMatchesDigestSkipsTwiceDailyOutsideWindow(t *testing.T) {
	_, svc := newAdminSvc(t)
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc: svc,
		Active: &fakeActiveLister{members: []DigestAudienceMember{
			{ID: "td", EmailDigest: "twice_daily", WeeklySummary: true, CommEmail: true},
		}},
		Index:          &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"td": embedIdx("td")}},
		DefaultCadence: "auto",
		Location:       time.UTC,
		// Midday is outside [8,10) and [17,19).
		Now: func() time.Time { return time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC) },
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Skipped != 1 || resp.Matched != 0 {
		t.Fatalf("resp=%+v want skipped=1 for twice_daily outside window", resp)
	}
}

func TestMatchesWeeklyDigestListActiveError(t *testing.T) {
	_, svc := newAdminSvc(t)
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:    svc,
		Active: &fakeActiveLister{err: errors.New("db wedged")},
		Index:  &fakeIndexReader{},
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d, want 500", rec.Code)
	}
}

func TestMatchesWeeklyDigestRejectsNonPost(t *testing.T) {
	_, svc := newAdminSvc(t)
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:    svc,
		Active: &fakeActiveLister{},
		Index:  &fakeIndexReader{},
	})
	req := httptest.NewRequest(http.MethodGet, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status=%d, want 405", rec.Code)
	}
}

type fakePaidPager struct {
	rows  []*domain.CandidateProfile
	after []string
}

func (f *fakePaidPager) ListPaidActiveAfter(_ context.Context, after string, limit int) ([]*domain.CandidateProfile, error) {
	f.after = append(f.after, after)
	out := []*domain.CandidateProfile{}
	for _, c := range f.rows {
		if c.ID > after && len(out) < limit {
			out = append(out, c)
		}
	}
	return out, nil
}

// The adapter carries the match key (profile id), not the product id, into
// the sweep, plus last_digest_at for the send gate.
func TestRepoActiveCandidateLister_MapsMatchKeyAndLastDigest(t *testing.T) {
	last := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	a := &domain.CandidateProfile{ProfileID: "prof_a", EmailDigest: "daily", WeeklySummary: true, CommEmail: true, LastDigestAt: &last}
	a.ID = "xid_a"
	legacy := &domain.CandidateProfile{} // legacy row: id is the profile id
	legacy.ID = "xid_b"
	pager := &fakePaidPager{rows: []*domain.CandidateProfile{a, legacy}}
	got, err := NewRepoActiveCandidateLister(pager).ListActivePage(context.Background(), "", 10)
	if err != nil || len(got) != 2 {
		t.Fatalf("ListActivePage: got=%v err=%v", got, err)
	}
	if got[0].ID != "xid_a" || got[0].MatchKey != "prof_a" || got[0].LastDigestAt == nil || !got[0].LastDigestAt.Equal(last) {
		t.Fatalf("member a = %+v", got[0])
	}
	if got[0].EmailDigest != matching.DigestDaily {
		t.Fatalf("digest = %q", got[0].EmailDigest)
	}
	// Empty email_digest: product defaults (weekly, summary + email on).
	if got[1].MatchKey != "xid_b" || got[1].EmailDigest != matching.DigestWeekly || !got[1].WeeklySummary || !got[1].CommEmail {
		t.Fatalf("legacy member = %+v", got[1])
	}
}

// Skips send when there are no unseen matches (already receipted or empty).
func TestMatchesDigestSkipsWhenNoUnseen(t *testing.T) {
	_, svc := newAdminSvc(t)
	unseen := &fakeUnseenSource{top: nil}
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:            svc,
		Active:         &fakeActiveLister{members: []DigestAudienceMember{entitled("cnd_1")}},
		Index:          &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"cnd_1": embedIdx("cnd_1")}},
		Unseen:         unseen,
		DefaultCadence: "weekly",
		WeeklyWeekday:  time.Monday,
		Location:       time.UTC,
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Skipped != 1 || resp.Matched != 0 {
		t.Fatalf("resp=%+v want skipped=1 matched=0 when no unseen", resp)
	}
	if len(unseen.receipts) != 0 {
		t.Fatalf("receipts=%v want none", unseen.receipts)
	}
}

// Sends at most the best two at or above the alert floor (0.85 by default)
// and claims them before the send.
func TestMatchesDigestSendsBestTwoStrongAndClaimsThem(t *testing.T) {
	_, svc := newAdminSvc(t)
	// Five unseen fixtures; handler must cap to 2.
	unseen := &fakeUnseenSource{top: []matching.DigestMatch{
		{MatchID: "m1", OpportunityID: "o1", Score: 0.95, Title: "A"},
		{MatchID: "m2", OpportunityID: "o2", Score: 0.90, Title: "B"},
		{MatchID: "m3", OpportunityID: "o3", Score: 0.85, Title: "C"},
		{MatchID: "m4", OpportunityID: "o4", Score: 0.80, Title: "D"},
		{MatchID: "m5", OpportunityID: "o5", Score: 0.75, Title: "E"},
	}}
	cap := &captureNotificationService{}
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, cap)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:             svc,
		Active:          &fakeActiveLister{members: []DigestAudienceMember{entitled("cnd_1")}},
		Index:           &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"cnd_1": embedIdx("cnd_1")}},
		Unseen:          unseen,
		NotificationCli: cli,
		Templates:       notify.Templates{},
		DefaultCadence:  "weekly",
		WeeklyWeekday:   time.Monday,
		Location:        time.UTC,
		PublicSiteURL:   "https://example.com",
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Matched != 1 || resp.Skipped != 0 || resp.Failed != 0 {
		t.Fatalf("resp=%+v want matched=1", resp)
	}
	unseen.mu.Lock()
	defer unseen.mu.Unlock()
	if len(unseen.receipts) != 2 {
		t.Fatalf("receipts=%d want 2; items=%+v", len(unseen.receipts), unseen.receipts)
	}
	if unseen.receipts[0].MatchID != "m1" || unseen.receipts[1].MatchID != "m2" {
		t.Fatalf("receipt match ids=%+v", unseen.receipts)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if len(cap.got) != 1 {
		t.Fatalf("notifications=%d want 1", len(cap.got))
	}
	payload := cap.got[0].GetPayload().AsMap()
	matches, ok := payload["matches"].([]any)
	if !ok {
		t.Fatalf("payload matches type %T", payload["matches"])
	}
	if len(matches) != 2 {
		t.Fatalf("payload matches len=%d want 2", len(matches))
	}
	if payload["count"] != float64(2) {
		t.Fatalf("count=%v want 2", payload["count"])
	}
	first := matches[0].(map[string]any)
	if first["fit_pct"] != float64(95) || first["job_url"] != "https://example.com/jobs/" {
		t.Fatalf("first match vars=%v", first)
	}
	// Every variable the digest template reads is sent.
	for _, def := range notify.Catalog(notify.Templates{}) {
		if def.Name != notify.DefaultTemplateMatchesDigest {
			continue
		}
		for part, body := range def.Data {
			tpl := template.Must(template.New(part).Option("missingkey=error").Parse(body))
			if err := tpl.Execute(io.Discard, payload); err != nil {
				t.Fatalf("render %s: %v", part, err)
			}
		}
	}
}

// Only weak matches (below the alert floor): no digest, and the send gate is
// left for the next run.
func TestMatchesDigestSendsNothingWhenNoneQualify(t *testing.T) {
	_, svc := newAdminSvc(t)
	unseen := &fakeUnseenSource{top: []matching.DigestMatch{
		{MatchID: "m4", OpportunityID: "o4", Score: 0.80, Title: "D"},
		{MatchID: "m5", OpportunityID: "o5", Score: 0.75, Title: "E"},
	}}
	cap := &captureNotificationService{}
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, cap)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:             svc,
		Active:          &fakeActiveLister{members: []DigestAudienceMember{entitled("cnd_1")}},
		Index:           &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"cnd_1": embedIdx("cnd_1")}},
		Unseen:          unseen,
		NotificationCli: cli,
		DefaultCadence:  "weekly",
		WeeklyWeekday:   time.Monday,
		Location:        time.UTC,
		PublicSiteURL:   "https://example.com",
	})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil))
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Matched != 0 || resp.Skipped != 1 {
		t.Fatalf("resp=%+v want skipped=1", resp)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if len(cap.got) != 0 {
		t.Fatalf("notifications=%d want 0", len(cap.got))
	}
}

// Second-style run: after receipts, list returns empty → skip (no re-send).
func TestMatchesDigestDoesNotResendReceipted(t *testing.T) {
	_, svc := newAdminSvc(t)
	// Simulate store after first send: no unseen left.
	unseen := &fakeUnseenSource{top: nil}
	cap := &captureNotificationService{}
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, cap)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:             svc,
		Active:          &fakeActiveLister{members: []DigestAudienceMember{entitled("cnd_1")}},
		Index:           &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"cnd_1": embedIdx("cnd_1")}},
		Unseen:          unseen,
		NotificationCli: cli,
		DefaultCadence:  "weekly",
		WeeklyWeekday:   time.Monday,
		Location:        time.UTC,
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Skipped != 1 || resp.Matched != 0 {
		t.Fatalf("resp=%+v want skip when all receipted", resp)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if len(cap.got) != 0 {
		t.Fatalf("notifications=%d want 0", len(cap.got))
	}
}

// fakeClaimer mirrors CandidateRepository.ClaimDigest/ReleaseDigest.
type fakeClaimer struct {
	mu       sync.Mutex
	touched  map[string]time.Time
	released int
	err      error
}

func (f *fakeClaimer) ClaimDigest(_ context.Context, id string, at time.Time, gap time.Duration) (*time.Time, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, false, f.err
	}
	if f.touched == nil {
		f.touched = map[string]time.Time{}
	}
	var prev *time.Time
	if last, ok := f.touched[id]; ok {
		if at.Sub(last) < gap {
			return nil, false, nil
		}
		prev = &last
	}
	f.touched[id] = at
	return prev, true, nil
}

func (f *fakeClaimer) ReleaseDigest(_ context.Context, id string, at time.Time, prev *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released++
	if f.touched[id].Equal(at) {
		if prev == nil {
			delete(f.touched, id)
		} else {
			f.touched[id] = *prev
		}
	}
	return nil
}

// A paid candidate's index, matches and receipts are keyed by the profile
// id while the product id differs; the sweep must read them by MatchKey and
// stamp last_digest_at by the product id.
func TestMatchesDigest_UsesMatchKeyNotProductID(t *testing.T) {
	_, svc := newAdminSvc(t)
	unseen := &fakeUnseenSource{top: []matching.DigestMatch{{MatchID: "m1", OpportunityID: "o1", Score: 0.9, Title: "A"}}}
	touch := &fakeClaimer{}
	m := entitled("xid_product_1")
	m.MatchKey = "prof_1"
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:            svc,
		Active:         &fakeActiveLister{members: []DigestAudienceMember{m}},
		Index:          &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"prof_1": embedIdx("prof_1")}},
		Unseen:         unseen,
		Claimer:        touch,
		DefaultCadence: "weekly",
		WeeklyWeekday:  time.Monday,
		Location:       time.UTC,
	})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil))
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	// No notification client: nothing is sent, but the member is found
	// (not skipped as "no index") and stamped.
	if resp.Matched != 1 || resp.Skipped != 0 {
		t.Fatalf("resp=%+v want matched=1 (index found under the match key)", resp)
	}
	if _, ok := touch.touched["xid_product_1"]; !ok {
		t.Fatalf("last_digest_at claimed for %v, want the product id", touch.touched)
	}
}

// Hourly fires: once a daily subscriber was sent a digest, the next fires
// skip them until the gap has passed, so they are not emailed every hour.
func TestMatchesDigest_HourlyFiresSendDailyOnce(t *testing.T) {
	_, svc := newAdminSvc(t)
	cap := &captureNotificationService{}
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, cap)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

	touch := &fakeClaimer{}
	member := DigestAudienceMember{ID: "c1", MatchKey: "p1", EmailDigest: "daily", WeeklySummary: true, CommEmail: true}
	lister := &fakeActiveLister{}
	clock := time.Date(2026, 7, 14, 0, 30, 0, 0, time.UTC)
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:    svc,
		Active: lister,
		Index:  &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"p1": embedIdx("p1")}},
		// A fresh match each run, as the hourly MatchInvoke would find.
		Unseen:          &fakeUnseenSource{top: []matching.DigestMatch{{MatchID: "m", OpportunityID: "o", Score: 0.9, Title: "A"}}},
		Claimer:         touch,
		NotificationCli: cli,
		DefaultCadence:  "auto",
		WeeklyWeekday:   time.Monday,
		Location:        time.UTC,
		Now:             func() time.Time { return clock },
	})
	for hour := range 48 {
		clock = time.Date(2026, 7, 14, 0, 30, 0, 0, time.UTC).Add(time.Duration(hour) * time.Hour)
		// The repository returns last_digest_at as stamped by earlier runs.
		m := member
		if at, ok := touch.touched["c1"]; ok {
			m.LastDigestAt = &at
		}
		lister.members = []DigestAudienceMember{m}
		handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil))
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	// 48 hourly fires over two days: one digest per 20h+ gap, not 48.
	if len(cap.got) != 3 {
		t.Fatalf("digests sent over 48 hourly fires = %d, want 3 (hours 0, 20, 40)", len(cap.got))
	}
}

// The audience is read in keyset pages until an empty page; every member
// of every page is considered exactly once.
func TestMatchesDigest_PagesThroughWholeAudience(t *testing.T) {
	_, svc := newAdminSvc(t)
	n := 2*digestPageSize + 37
	members := make([]DigestAudienceMember, 0, n)
	for i := range n {
		members = append(members, entitled(fmt.Sprintf("c%05d", i)))
	}
	lister := &fakeActiveLister{members: members}
	handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
		Svc:            svc,
		Active:         lister,
		Index:          &fakeIndexReader{byID: map[string]*matching.CandidateIndex{}},
		DefaultCadence: "weekly",
		WeeklyWeekday:  time.Monday,
		Location:       time.UTC,
	})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil))
	var resp matchesWeeklyDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Audience != n || resp.Skipped != n {
		t.Fatalf("resp=%+v want audience=skipped=%d", resp, n)
	}
	if lister.pages != 4 {
		t.Fatalf("pages read = %d, want 4 (3 full/partial + the empty one)", lister.pages)
	}
}

// The gate is claimed before the send: a failed send releases it (the next
// run retries), and a run that finds it already claimed sends nothing even
// though its page still showed the old last_digest_at.
func TestMatchesDigest_ClaimBeforeSend(t *testing.T) {
	_, svc := newAdminSvc(t)
	failing := &captureNotificationService{}
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, failing)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

	claimer := &fakeClaimer{}
	clock := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)
	member := DigestAudienceMember{ID: "c1", MatchKey: "p1", EmailDigest: "daily", WeeklySummary: true, CommEmail: true}
	deps := MatchesWeeklyDigestDeps{
		Svc:             svc,
		Active:          &fakeActiveLister{members: []DigestAudienceMember{member}},
		Index:           &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"p1": embedIdx("p1")}},
		Unseen:          &fakeUnseenSource{top: []matching.DigestMatch{{MatchID: "m", OpportunityID: "o", Score: 0.9, Title: "A"}}},
		Claimer:         claimer,
		NotificationCli: cli,
		DefaultCadence:  "auto",
		Location:        time.UTC,
		Now:             func() time.Time { return clock },
	}
	run := func() matchesWeeklyDigestResponse {
		rec := httptest.NewRecorder()
		MatchesWeeklyDigestHandler(deps)(rec, httptest.NewRequest(http.MethodPost, "/", nil))
		var resp matchesWeeklyDigestResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp
	}

	// Two overlapping runs read the same page (no last_digest_at yet):
	// only the first sends.
	if r := run(); r.Matched != 1 {
		t.Fatalf("first run = %+v", r)
	}
	if r := run(); r.Matched != 0 || r.Skipped != 1 {
		t.Fatalf("second run = %+v, want skipped by the claim", r)
	}
	failing.mu.Lock()
	sent := len(failing.got)
	failing.mu.Unlock()
	if sent != 1 {
		t.Fatalf("sent %d digests, want 1", sent)
	}

	// A failed send releases the claim.
	srv.Close()
	clock = clock.Add(21 * time.Hour)
	if r := run(); r.Failed != 1 {
		t.Fatalf("run with notification down = %+v", r)
	}
	if claimer.released != 1 || !claimer.touched["c1"].Equal(time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("claim not released: released=%d touched=%v", claimer.released, claimer.touched)
	}
}
