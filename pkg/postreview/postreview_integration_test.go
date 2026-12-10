//go:build integration

package postreview_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type captureNotify struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu   sync.Mutex
	fail bool
	got  []*notificationv1.Notification
}

func (c *captureNotify) Send(_ context.Context, req *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return connect.NewError(connect.CodeUnavailable, "notification down")
	}
	c.got = append(c.got, req.GetData()...)
	return nil
}

func (c *captureNotify) setFail(v bool) { c.mu.Lock(); c.fail = v; c.mu.Unlock() }

func (c *captureNotify) take() []*notificationv1.Notification {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.got
	c.got = nil
	return out
}

func newSender(t *testing.T) (*captureNotify, *postreview.Sender, *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&postreview.NoticeRecord{}))

	capture := &captureNotify{}
	srv := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(srv, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, hs.URL)))
	return capture, &postreview.Sender{
		DB:      func(context.Context, bool) *gorm.DB { return db },
		Notify:  cli,
		SiteURL: "https://stawicv.test",
	}, db
}

func TestSender_DeliversEachHeldNoticeOnce(t *testing.T) {
	capture, s, db := newSender(t)
	ctx := context.Background()
	held := postreview.Held{JobID: "job-1", Revision: 1, Slug: "house-help-1", Title: "House help", Reason: "held: new poster review"}
	require.NoError(t, postreview.EnqueueHeld(db, held, []string{"mod-a", "mod-b"}))
	// A retried enqueue of the same hold adds nothing.
	require.NoError(t, postreview.EnqueueHeld(db, held, []string{"mod-a", "mod-b"}))

	n, err := s.Drain(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	got := capture.take()
	require.Len(t, got, 2)
	contacts := map[string]string{}
	for _, m := range got {
		require.Equal(t, notify.DefaultTemplatePostReviewHeld, m.GetTemplate())
		require.NotEmpty(t, m.GetId(), "the row id keys the notification")
		contacts[m.GetRecipient().GetContactId()] = m.GetId()
		require.Equal(t, "House help", m.GetPayload().GetFields()["job_title"].GetStringValue())
	}
	require.Contains(t, contacts, "mod-a")
	require.Contains(t, contacts, "mod-b")

	n, err = s.Drain(ctx, 50)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, capture.take(), "a sent notice is not sent again")
}

func TestSender_RetriesAfterANotificationOutage(t *testing.T) {
	capture, s, db := newSender(t)
	ctx := context.Background()
	require.NoError(t, postreview.EnqueueHeld(db, postreview.Held{JobID: "job-2", Revision: 1, Title: "Cook"}, []string{"mod-a"}))

	capture.setFail(true)
	n, err := s.Drain(ctx, 50)
	require.NoError(t, err)
	require.Zero(t, n)
	var row postreview.NoticeRecord
	require.NoError(t, db.Where("job_id = ?", "job-2").First(&row).Error)
	require.Equal(t, "pending", row.Status, "a failed send waits for its retry")
	require.Equal(t, 1, row.Attempts)

	// Due again (skip the backoff) and the service is back.
	require.NoError(t, db.Exec(`UPDATE post_review_notices SET next_attempt_at = now() WHERE id = ?`, row.ID).Error)
	capture.setFail(false)
	n, err = s.Drain(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got := capture.take()
	require.Len(t, got, 1)
	require.Equal(t, row.ID, got[0].GetId(), "the retry reuses the id, so a send that did land is not delivered twice")
}

func TestSender_WithoutNotificationClientLeavesNoticesPending(t *testing.T) {
	_, s, db := newSender(t)
	s.Notify = nil
	require.NoError(t, postreview.EnqueueHeld(db, postreview.Held{JobID: "job-3", Revision: 1}, []string{"mod-a"}))
	_, err := s.Drain(context.Background(), 50)
	require.ErrorIs(t, err, postreview.ErrNotifyUnavailable)
	var row postreview.NoticeRecord
	require.NoError(t, db.Where("job_id = ?", "job-3").First(&row).Error)
	require.Equal(t, "pending", row.Status)
	require.Zero(t, row.Attempts)
}

func TestDrainHandler_SendsDueNoticesAndReportsTheCount(t *testing.T) {
	capture, s, db := newSender(t)
	require.NoError(t, postreview.EnqueueHeld(db, postreview.Held{JobID: "job-4", Revision: 1, Title: "Watchman"}, []string{"mod-a", "mod-b"}))

	rec := httptest.NewRecorder()
	postreview.DrainHandler(s).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/_admin/posts/review-notices/drain", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"sent":2}`, rec.Body.String())
	require.Len(t, capture.take(), 2)
}

func TestDrainHandler_UnconfiguredNotificationIsNotAFailure(t *testing.T) {
	_, s, _ := newSender(t)
	s.Notify = nil
	rec := httptest.NewRecorder()
	postreview.DrainHandler(s).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"sent":0,"skipped":"notification not configured"}`, rec.Body.String())
}

func TestSender_DeliversPosterDecisionsByProfile(t *testing.T) {
	capture, s, db := newSender(t)
	require.NoError(t, postreview.EnqueueDecision(db, postreview.Decision{
		Kind: postreview.KindReleased, JobID: "job-5", ProfileID: "poster-5", Slug: "cook-1", Title: "Cook",
	}))
	require.NoError(t, postreview.EnqueueDecision(db, postreview.Decision{
		Kind: postreview.KindRejected, JobID: "job-6", ProfileID: "poster-6", Title: "Guard", Reason: "rejected: asks for a fee",
	}))
	require.NoError(t, postreview.EnqueueDecision(db, postreview.Decision{Kind: postreview.KindReleased, JobID: "job-7"}),
		"a listing with no poster queues nothing")

	n, err := s.Drain(context.Background(), 50)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	byProfile := map[string]*notificationv1.Notification{}
	for _, m := range capture.take() {
		byProfile[m.GetRecipient().GetProfileId()] = m
	}
	require.Equal(t, notify.DefaultTemplatePostReviewReleased, byProfile["poster-5"].GetTemplate())
	require.Equal(t, "https://stawicv.test/jobs/cook-1/", byProfile["poster-5"].GetPayload().GetFields()["job_url"].GetStringValue())
	require.Equal(t, notify.DefaultTemplatePostReviewRejected, byProfile["poster-6"].GetTemplate())
	require.Equal(t, "asks for a fee", byProfile["poster-6"].GetPayload().GetFields()["reason"].GetStringValue())
}
