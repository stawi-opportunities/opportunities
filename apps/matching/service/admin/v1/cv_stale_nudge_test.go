package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

type fakeStaleLister struct {
	stale []StaleCandidate
}

func (f *fakeStaleLister) ListStale(_ context.Context, _, _ time.Time) ([]StaleCandidate, error) {
	return f.stale, nil
}

// nudgeClaimer is an in-memory CVNudgeClaimer.
type nudgeClaimer struct {
	mu       sync.Mutex
	nudged   map[string]time.Time
	released int
}

func (c *nudgeClaimer) ClaimCVNudge(_ context.Context, id string, at time.Time, gap time.Duration) (*time.Time, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nudged == nil {
		c.nudged = map[string]time.Time{}
	}
	var prev *time.Time
	if last, ok := c.nudged[id]; ok {
		if at.Sub(last) < gap {
			return nil, false, nil
		}
		prev = &last
	}
	c.nudged[id] = at
	return prev, true, nil
}

func (c *nudgeClaimer) ReleaseCVNudge(_ context.Context, id string, at time.Time, prev *time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nudged[id].Equal(at) {
		c.released++
		if prev == nil {
			delete(c.nudged, id)
		} else {
			c.nudged[id] = *prev
		}
	}
	return nil
}

type nudgeCollector struct {
	mu  sync.Mutex
	got []json.RawMessage
}

func (c *nudgeCollector) Name() string                        { return eventsv1.TopicCandidateCVStaleNudge }
func (c *nudgeCollector) PayloadType() any                    { var raw json.RawMessage; return &raw }
func (c *nudgeCollector) Validate(context.Context, any) error { return nil }
func (c *nudgeCollector) Execute(_ context.Context, payload any) error {
	raw := payload.(*json.RawMessage)
	c.mu.Lock()
	c.got = append(c.got, append(json.RawMessage(nil), *raw...))
	c.mu.Unlock()
	return nil
}
func (c *nudgeCollector) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.got) }

func TestCVStaleNudgeHandlerEmitsOneEventPerStaleCandidate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("stale-test"),
		frametests.WithNoopDriver(),
	)
	defer svc.Stop(ctx)

	col := &nudgeCollector{}
	svc.EventsManager().Add(col)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCandidateCVStaleNudge, 5*time.Second)

	capture := &captureNotificationService{}
	handler := CVStaleNudgeHandler(CVStaleNudgeDeps{
		Svc:             svc,
		Claimer:         &nudgeClaimer{},
		NotificationCli: notifyClient(t, capture),
		Lister: &fakeStaleLister{stale: []StaleCandidate{
			{CandidateID: "cnd_a", LastUploadAt: time.Now().Add(-70 * 24 * time.Hour)},
			{CandidateID: "cnd_b", LastUploadAt: time.Now().Add(-90 * 24 * time.Hour)},
		}},
		StaleAfter: 60 * 24 * time.Hour,
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/cv/stale_nudge", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	frametest.WaitUntil(ctx, func() bool { return col.Len() == 2 })
	if col.Len() != 2 {
		t.Fatalf("emitted=%d, want 2", col.Len())
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	require.Len(t, capture.got, 2)
	require.Equal(t, "70", capture.got[0].GetPayload().AsMap()[notify.WAKeyDays], "the WhatsApp parameter is the whole days")
}

// A seeker gets at most one CV nudge every 30 days, however often the daily
// job runs; a failed send releases the claim so the next run retries it.
func TestCVStaleNudge_OncePerThirtyDays(t *testing.T) {
	stale := &fakeStaleLister{stale: []StaleCandidate{
		{CandidateID: "cnd_a", LastUploadAt: time.Now().Add(-70 * 24 * time.Hour)},
	}}
	claimer := &nudgeClaimer{}
	run := func(cli notificationv1connect.NotificationServiceClient) cvStaleNudgeResponse {
		rec := httptest.NewRecorder()
		CVStaleNudgeHandler(CVStaleNudgeDeps{Lister: stale, Claimer: claimer, NotificationCli: cli})(
			rec, httptest.NewRequest(http.MethodPost, "/_admin/cv/stale_nudge", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		var resp cvStaleNudgeResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp
	}

	r := run(notifyClient(t, failingNotify{}))
	require.Equal(t, cvStaleNudgeResponse{OK: true, Skipped: 1}, r, "a failed send is not counted as sent")
	require.Equal(t, 1, claimer.released, "the failed send released its claim")

	capture := &captureNotificationService{}
	cli := notifyClient(t, capture)
	require.Equal(t, cvStaleNudgeResponse{OK: true, Emitted: 1}, run(cli))
	require.Equal(t, cvStaleNudgeResponse{OK: true, Skipped: 1}, run(cli), "the next day's run sends nothing")
	capture.mu.Lock()
	require.Len(t, capture.got, 1)
	capture.mu.Unlock()

	// 31 days later the seeker can be nudged again.
	claimer.mu.Lock()
	claimer.nudged["cnd_a"] = claimer.nudged["cnd_a"].Add(-31 * 24 * time.Hour)
	claimer.mu.Unlock()
	require.Equal(t, cvStaleNudgeResponse{OK: true, Emitted: 1}, run(cli))
}
