package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// digestCollector mirrors the pattern in cv_stale_nudge_test.go: a
// Frame-bus subscriber that captures every envelope published on the
// weekly-jobs-digest topic. Lets us assert end-to-end that the
// handler publishes the right number of events without standing up a
// real NATS instance.
type digestCollector struct {
	mu  sync.Mutex
	got []json.RawMessage
}

func (c *digestCollector) Name() string                        { return eventsv1.TopicCandidateWeeklyJobsDigest }
func (c *digestCollector) PayloadType() any                    { var raw json.RawMessage; return &raw }
func (c *digestCollector) Validate(context.Context, any) error { return nil }
func (c *digestCollector) Execute(_ context.Context, payload any) error {
	raw := payload.(*json.RawMessage)
	c.mu.Lock()
	c.got = append(c.got, append(json.RawMessage(nil), *raw...))
	c.mu.Unlock()
	return nil
}
func (c *digestCollector) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.got) }

func waitForEmit(t *testing.T, col *digestCollector, want int) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second) // emission is async; a busy CI runner can take seconds
	for time.Now().Before(deadline) {
		if col.Len() >= want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func newDigestSvc(t *testing.T) (context.Context, *frame.Service, *digestCollector) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("digest-test"),
		frametests.WithNoopDriver(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	col := &digestCollector{}
	svc.EventsManager().Add(col)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCandidateWeeklyJobsDigest, 5*time.Second)
	return ctx, svc, col
}

type fakeUnpaidLister struct {
	rows []UnpaidCandidate
	err  error
}

func (f *fakeUnpaidLister) ListUnpaid(_ context.Context) ([]UnpaidCandidate, error) {
	return f.rows, f.err
}

// fakeNewJobsLister returns a per-country fixture. Used to assert
// that the handler filters by candidate country.
type fakeNewJobsLister struct {
	byCountry map[string][]eventsv1.DigestJob
	calls     []string
	failOn    string
}

func (f *fakeNewJobsLister) ListNewJobs(_ context.Context, _ time.Time, country string, _ []string, _ int) ([]eventsv1.DigestJob, error) {
	f.calls = append(f.calls, country)
	if country == f.failOn {
		return nil, errors.New("stats backend down")
	}
	return f.byCountry[country], nil
}

type fakeWeeklyStats struct {
	out eventsv1.DigestStats
	err error
}

func (f *fakeWeeklyStats) GlobalStats(_ context.Context, _ time.Time) (eventsv1.DigestStats, error) {
	return f.out, f.err
}

func TestWeeklyJobsDigestEmitsOneEnvelopePerCandidate(t *testing.T) {
	_, svc, col := newDigestSvc(t)

	lister := &fakeUnpaidLister{rows: []UnpaidCandidate{
		{ID: "cnd_1", Country: "KE", Locale: "en", Kinds: []string{"job"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
		{ID: "cnd_2", Country: "NG", Locale: "en", Kinds: []string{"job", "scholarship"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
	}}
	jobs := &fakeNewJobsLister{byCountry: map[string][]eventsv1.DigestJob{
		"KE": {{CanonicalID: "j1", Title: "Engineer KE", Country: "KE", Kind: "job", Slug: "engineer-ke"}},
		"NG": {{CanonicalID: "j2", Title: "Engineer NG", Country: "NG", Kind: "job", Slug: "engineer-ng"}},
	}}
	stats := &fakeWeeklyStats{out: eventsv1.DigestStats{TotalNewThisWeek: 42}}

	handler := WeeklyJobsDigestHandler(WeeklyJobsDigestDeps{
		Enabled:        true,
		Svc:            svc,
		Lister:         lister,
		Jobs:           jobs,
		Stats:          stats,
		DefaultCadence: "weekly",
		WeeklyWeekday:  time.Monday,
		PlansURL:       "https://example.test/pricing/",
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/candidates/weekly_jobs_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp weeklyJobsDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Emitted != 2 || resp.Failed != 0 || resp.Skipped != 0 {
		t.Fatalf("resp=%+v, want emitted=2 failed=0 skipped=0", resp)
	}
	if len(jobs.calls) != 2 {
		t.Fatalf("ListNewJobs called %d times, want 2", len(jobs.calls))
	}
	waitForEmit(t, col, 2)
	if col.Len() != 2 {
		t.Fatalf("subscriber saw %d envelopes, want 2", col.Len())
	}
}

func TestWeeklyJobsDigestSkipsCandidatesWithNoJobs(t *testing.T) {
	_, svc, _ := newDigestSvc(t)
	handler := WeeklyJobsDigestHandler(WeeklyJobsDigestDeps{
		Enabled: true,
		Svc:     svc,
		Lister: &fakeUnpaidLister{rows: []UnpaidCandidate{
			{ID: "cnd_1", Country: "ZW", Kinds: []string{"job"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
		}},
		Jobs:           &fakeNewJobsLister{byCountry: map[string][]eventsv1.DigestJob{}},
		Stats:          &fakeWeeklyStats{},
		DefaultCadence: "weekly",
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/candidates/weekly_jobs_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	var resp weeklyJobsDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Emitted != 0 || resp.Skipped != 1 {
		t.Fatalf("resp=%+v, want emitted=0 skipped=1 (skip on empty jobs list)", resp)
	}
}

func TestWeeklyJobsDigestPerCandidateFailureDoesNotAbortSweep(t *testing.T) {
	_, svc, _ := newDigestSvc(t)
	handler := WeeklyJobsDigestHandler(WeeklyJobsDigestDeps{
		Enabled: true,
		Svc:     svc,
		Lister: &fakeUnpaidLister{rows: []UnpaidCandidate{
			{ID: "cnd_a", Country: "KE", Kinds: []string{"job"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
			{ID: "cnd_b", Country: "NG", Kinds: []string{"job"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
		}},
		Jobs: &fakeNewJobsLister{
			byCountry: map[string][]eventsv1.DigestJob{
				"NG": {{CanonicalID: "j2", Title: "Engineer NG", Country: "NG", Kind: "job", Slug: "engineer-ng"}},
			},
			failOn: "KE",
		},
		Stats:          &fakeWeeklyStats{},
		DefaultCadence: "weekly",
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/candidates/weekly_jobs_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	var resp weeklyJobsDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Failed != 1 || resp.Emitted != 1 {
		t.Fatalf("resp=%+v, want failed=1 emitted=1 (KE fails, NG succeeds)", resp)
	}
}

func TestWeeklyJobsDigestEmitsEvenWhenStatsErrors(t *testing.T) {
	_, svc, _ := newDigestSvc(t)
	handler := WeeklyJobsDigestHandler(WeeklyJobsDigestDeps{
		Enabled: true,
		Svc:     svc,
		Lister: &fakeUnpaidLister{rows: []UnpaidCandidate{
			{ID: "cnd_x", Country: "KE", Kinds: []string{"job"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
		}},
		Jobs: &fakeNewJobsLister{byCountry: map[string][]eventsv1.DigestJob{
			"KE": {{CanonicalID: "j1", Title: "T", Country: "KE", Kind: "job", Slug: "t"}},
		}},
		Stats:          &fakeWeeklyStats{err: errors.New("weekly stats down")},
		DefaultCadence: "weekly",
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/candidates/weekly_jobs_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	var resp weeklyJobsDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Emitted != 1 {
		t.Fatalf("resp=%+v, want emitted=1 even when stats lister errors", resp)
	}
}

func TestWeeklyJobsDigestRejectsNonPost(t *testing.T) {
	_, svc, _ := newDigestSvc(t)
	handler := WeeklyJobsDigestHandler(WeeklyJobsDigestDeps{
		Enabled: true,
		Svc:     svc,
		Lister:  &fakeUnpaidLister{},
		Jobs:    &fakeNewJobsLister{byCountry: map[string][]eventsv1.DigestJob{}},
		Stats:   &fakeWeeklyStats{},
	})
	req := httptest.NewRequest(http.MethodGet, "/_admin/candidates/weekly_jobs_digest", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status=%d, want 405", rec.Code)
	}
}

// failingNotify rejects every Send.
type failingNotify struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
}

func (failingNotify) Send(context.Context, *notificationv1.SendRequest, notificationv1connect.NotificationServiceSendServerStream) error {
	return connect.NewError(connect.CodeUnavailable, "notification down")
}

func notifyClient(t *testing.T, h notificationv1connect.NotificationServiceHandler) notificationv1connect.NotificationServiceClient {
	t.Helper()
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, h)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)
	return notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))
}

// The unpaid digest uses the matches digest's gate: last_digest_at skips a
// recent recipient, the send is claimed first so a retried run sends once,
// and a failed send is counted and released instead of being ignored.
func TestWeeklyJobsDigest_GateClaimAndSendErrors(t *testing.T) {
	_, svc, _ := newDigestSvc(t)
	monday := time.Date(2026, 7, 13, 8, 0, 0, 0, time.UTC)
	recent := monday.Add(-24 * time.Hour)
	lister := &fakeUnpaidLister{rows: []UnpaidCandidate{
		{ID: "fresh", Country: "KE", EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
		{ID: "recent", Country: "KE", EmailDigest: "weekly", WeeklySummary: true, CommEmail: true, LastDigestAt: &recent},
	}}
	jobs := &fakeNewJobsLister{byCountry: map[string][]eventsv1.DigestJob{"KE": {{CanonicalID: "j1", Title: "E", Country: "KE"}}}}
	capture := &captureNotificationService{}
	claimer := &fakeClaimer{}
	deps := WeeklyJobsDigestDeps{
		Enabled: true,
		Svc:     svc, Lister: lister, Jobs: jobs, Stats: &fakeWeeklyStats{},
		DefaultCadence: "auto", WeeklyWeekday: time.Monday, Location: time.UTC,
		Now: func() time.Time { return monday }, NotificationCli: notifyClient(t, capture), Claimer: claimer,
	}
	run := func() weeklyJobsDigestResponse {
		rec := httptest.NewRecorder()
		WeeklyJobsDigestHandler(deps)(rec, httptest.NewRequest(http.MethodPost, "/", nil))
		var resp weeklyJobsDigestResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp
	}
	if r := run(); r.Emitted != 1 || r.Skipped != 1 {
		t.Fatalf("first run = %+v, want fresh sent, recent gated", r)
	}
	if r := run(); r.Emitted != 0 || r.Skipped != 2 {
		t.Fatalf("retried run = %+v, want nothing resent", r)
	}
	capture.mu.Lock()
	n := len(capture.got)
	payload := capture.got[0].GetPayload().AsMap()
	capture.mu.Unlock()
	if n != 1 {
		t.Fatalf("sent %d, want 1", n)
	}
	if payload[notify.WAKeyCount] != "1" || payload[notify.WAKeyCountry] != "Kenya" {
		t.Fatalf("WhatsApp parameters = %v, want count 1 and the country's name", payload)
	}

	deps.NotificationCli = notifyClient(t, failingNotify{})
	deps.Claimer = &fakeClaimer{}
	failClaimer := deps.Claimer.(*fakeClaimer)
	if r := run(); r.Failed != 1 || r.Emitted != 0 {
		t.Fatalf("run with notification down = %+v, want the failure counted", r)
	}
	if failClaimer.released != 1 || len(failClaimer.touched) != 0 {
		t.Fatalf("failed send not released: %+v", failClaimer)
	}
}

// Off by default: free seekers get no digest (their only automatic email is
// the delayed match teaser), so a run lists no one and sends nothing.
func TestWeeklyJobsDigestDisabledSendsNothing(t *testing.T) {
	_, svc, col := newDigestSvc(t)
	lister := &fakeUnpaidLister{rows: []UnpaidCandidate{
		{ID: "cnd_1", Country: "KE", Locale: "en", Kinds: []string{"job"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
	}}
	jobs := &fakeNewJobsLister{byCountry: map[string][]eventsv1.DigestJob{"KE": {{CanonicalID: "j1", Title: "Engineer KE", Country: "KE", Kind: "job"}}}}
	handler := WeeklyJobsDigestHandler(WeeklyJobsDigestDeps{Svc: svc, Lister: lister, Jobs: jobs, Stats: &fakeWeeklyStats{},
		DefaultCadence: "weekly", WeeklyWeekday: time.Monday})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/_admin/candidates/weekly_jobs_digest", nil))
	var resp weeklyJobsDigestResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || !resp.OK || !resp.Disabled || resp.Emitted != 0 {
		t.Fatalf("status=%d resp=%+v", rec.Code, resp)
	}
	if len(jobs.calls) != 0 || col.Len() != 0 {
		t.Fatalf("jobs listed %d times, %d envelopes emitted", len(jobs.calls), col.Len())
	}
}
