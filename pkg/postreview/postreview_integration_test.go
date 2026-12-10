//go:build integration

package postreview_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	texttemplate "text/template"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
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

// hold queues a hold notice for jobID, as the catalog worker does.
func hold(t *testing.T, db *gorm.DB, jobID, title string) {
	t.Helper()
	at := time.Now()
	require.NoError(t, postreview.EnqueueHeld(db, postreview.Held{
		JobID: jobID, HeldAt: &at, Revision: 1, Slug: jobID + "-slug", Title: title, Reason: "held: new poster review",
	}))
}

func notices(t *testing.T, db *gorm.DB, jobID string) []postreview.NoticeRecord {
	t.Helper()
	var rows []postreview.NoticeRecord
	require.NoError(t, db.Where("job_id = ?", jobID).Order("contact_id").Find(&rows).Error)
	return rows
}

// drain runs one Drain and requires it to succeed.
func drain(t *testing.T, ctx context.Context, s *postreview.Sender) postreview.DrainResult {
	t.Helper()
	res, err := s.Drain(ctx, 50)
	require.NoError(t, err)
	return res
}

func TestSender_DeliversEachHeldNoticeOnce(t *testing.T) {
	capture, s, db := newSender(t)
	s.Moderators = []string{"mod-a", " mod-b", "mod-a"}
	ctx := context.Background()
	held := postreview.Held{JobID: "job-1", Revision: 1, Slug: "house-help-1", Title: "House help", Reason: "held: new poster review"}
	require.NoError(t, postreview.EnqueueHeld(db, held))
	// A retried enqueue of the same hold adds nothing.
	require.NoError(t, postreview.EnqueueHeld(db, held))
	require.Len(t, notices(t, db, "job-1"), 1)

	res := drain(t, ctx, s)
	require.Equal(t, postreview.DrainResult{Claimed: 1, FannedOut: 2}, res, "the hold becomes one notice per moderator")
	res = drain(t, ctx, s)
	require.Equal(t, 2, res.Sent)
	got := capture.take()
	require.Len(t, got, 2)
	contacts := map[string]string{}
	for _, m := range got {
		require.Equal(t, notify.DefaultTemplatePostReviewHeld, m.GetTemplate())
		require.Equal(t, notify.ChannelSMS, m.GetType(), "never routed as free-form WhatsApp")
		require.NotEmpty(t, m.GetId(), "the row id keys the notification")
		contacts[m.GetRecipient().GetContactId()] = m.GetId()
		require.Equal(t, "House help", m.GetPayload().GetFields()["job_title"].GetStringValue())
	}
	require.Contains(t, contacts, "mod-a")
	require.Contains(t, contacts, "mod-b")

	require.Zero(t, drain(t, ctx, s).Claimed)
	require.Empty(t, capture.take(), "a sent notice is not sent again")
}

// No moderator configured: the hold waits (no attempt used, so it never
// fails for it); once moderators are configured it reaches each of them
// once, and a repeat of the fan-out creates nothing more.
func TestSender_HoldWaitsForModeratorsThenFansOutOnce(t *testing.T) {
	capture, s, db := newSender(t)
	ctx := context.Background()
	hold(t, db, "job-5", "Cook")

	for range 3 {
		res := drain(t, ctx, s)
		require.Equal(t, postreview.DrainResult{Claimed: 1}, res)
		rows := notices(t, db, "job-5")
		require.Len(t, rows, 1, "no moderator: nothing to fan out")
		require.Equal(t, "pending", rows[0].Status, "the hold waits")
		require.Zero(t, rows[0].Attempts, "waiting uses no attempt")
		require.NotNil(t, rows[0].NextAttemptAt)
		require.True(t, rows[0].NextAttemptAt.After(time.Now()), "and is pushed out")
		require.Zero(t, drain(t, ctx, s).Claimed, "not due again at once")
		require.NoError(t, db.Exec(`UPDATE post_review_notices SET next_attempt_at = now() WHERE job_id = ?`, "job-5").Error)
	}
	st, err := postreview.ReadStats(ctx, db)
	require.NoError(t, err)
	require.Equal(t, int64(1), st.Pending, "the waiting hold shows on the pending gauge")

	s.Moderators = []string{"mod-a", "mod-b"}
	require.Equal(t, 2, drain(t, ctx, s).FannedOut)
	rows := notices(t, db, "job-5")
	require.Len(t, rows, 3)
	parent := rows[0]
	require.Empty(t, parent.ContactID)
	require.Equal(t, "sent", parent.Status)
	for i, c := range []string{"mod-a", "mod-b"} {
		child := rows[i+1]
		require.Equal(t, c, child.ContactID)
		require.Equal(t, postreview.ModeratorDedupeKey(parent.DedupeKey, c), child.DedupeKey)
		require.NotEqual(t, parent.ID, child.ID)
		require.Equal(t, "pending", child.Status)
		require.Equal(t, "Cook", child.Title)
	}
	require.Equal(t, 2, drain(t, ctx, s).Sent)
	require.Len(t, capture.take(), 2)

	require.Zero(t, drain(t, ctx, s).Claimed)
	require.Len(t, notices(t, db, "job-5"), 3, "a second drain creates nothing more")

	// The hold drained again (a lost acknowledgement): no second notice.
	require.NoError(t, db.Exec(`UPDATE post_review_notices SET status = 'pending', next_attempt_at = NULL WHERE id = ?`, parent.ID).Error)
	res := drain(t, ctx, s)
	require.Equal(t, postreview.DrainResult{Claimed: 1}, res)
	require.Len(t, notices(t, db, "job-5"), 3)
	require.Empty(t, capture.take())
}

// Notices queued before the fan-out (one row per moderator, contact set)
// are sent as they were.
func TestSender_SendsNoticesQueuedWithAContact(t *testing.T) {
	capture, s, db := newSender(t)
	require.NoError(t, db.Create(&postreview.NoticeRecord{
		ID: "legacy-1", Kind: postreview.KindHeld, JobID: "job-6", DedupeKey: "held|job-6|1|mod-x",
		ContactID: "mod-x", Title: "Watchman", Status: "pending",
	}).Error)
	require.Equal(t, 1, drain(t, context.Background(), s).Sent, "no moderator list needed")
	got := capture.take()
	require.Len(t, got, 1)
	require.Equal(t, "legacy-1", got[0].GetId())
	require.Equal(t, "mod-x", got[0].GetRecipient().GetContactId())
}

func TestSender_RetriesAfterANotificationOutage(t *testing.T) {
	capture, s, db := newSender(t)
	s.Moderators = []string{"mod-a"}
	ctx := context.Background()
	hold(t, db, "job-2", "Cook")
	drain(t, ctx, s)

	capture.setFail(true)
	require.Zero(t, drain(t, ctx, s).Sent)
	var row postreview.NoticeRecord
	require.NoError(t, db.Where("job_id = ? AND contact_id = ?", "job-2", "mod-a").First(&row).Error)
	require.Equal(t, "pending", row.Status, "a failed send waits for its retry")
	require.Equal(t, 1, row.Attempts)

	// Due again (skip the backoff) and the service is back.
	require.NoError(t, db.Exec(`UPDATE post_review_notices SET next_attempt_at = now() WHERE id = ?`, row.ID).Error)
	capture.setFail(false)
	require.Equal(t, 1, drain(t, ctx, s).Sent)
	got := capture.take()
	require.Len(t, got, 1)
	require.Equal(t, row.ID, got[0].GetId(), "the retry reuses the id, so a send that did land is not delivered twice")
}

// hookNotify is a notification client that records the ids it is sent and
// runs onSend after each.
type hookNotify struct {
	notificationv1connect.NotificationServiceClient
	mu     sync.Mutex
	ids    []string
	onSend func(n *notificationv1.Notification)
}

func (h *hookNotify) Send(_ context.Context, req *notificationv1.SendRequest) (notificationv1connect.NotificationServiceSendClientStream, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range req.GetData() {
		h.ids = append(h.ids, n.GetId())
		if h.onSend != nil {
			h.onSend(n)
		}
	}
	return notificationv1connect.NotificationServiceSendClientStream{}, nil
}

func (h *hookNotify) sent() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.ids...)
}

// A send that landed but could not be marked sent (the lease was lost) is
// sent again under the same notification id, which service-notification
// drops as a duplicate.
func TestSender_ResendAfterMarkSentFailsReusesTheNotificationID(t *testing.T) {
	_, s, db := newSender(t)
	s.Moderators = []string{"mod-a"}
	ctx := context.Background()
	hold(t, db, "job-7", "Driver")
	drain(t, ctx, s)

	steal := true
	stub := &hookNotify{}
	stub.onSend = func(n *notificationv1.Notification) {
		if steal {
			require.NoError(t, db.Exec(`UPDATE post_review_notices SET claim_token = 'another-drain' WHERE id = ?`, n.GetId()).Error)
		}
	}
	s.Notify = stub
	require.Zero(t, drain(t, ctx, s).Sent, "not marked sent")
	first := stub.sent()
	require.Len(t, first, 1)

	// The lease runs out and the notice is drained again.
	steal = false
	require.NoError(t, db.Exec(`UPDATE post_review_notices SET lease_until = now() - interval '1 second' WHERE id = ?`, first[0]).Error)
	require.Equal(t, 1, drain(t, ctx, s).Sent)
	require.Equal(t, []string{first[0], first[0]}, stub.sent(), "the resend carries the same notification id")
}

// A drain cancelled mid-batch sends nothing more; the notices it did not
// settle are delivered by a later drain once their lease runs out, under
// their own ids.
func TestSender_CancelledMidBatchStopsAndLeavesTheRestDeliverable(t *testing.T) {
	_, s, db := newSender(t)
	s.Moderators = []string{"mod-a", "mod-b", "mod-c"}
	hold(t, db, "job-8", "Gardener")
	drain(t, context.Background(), s)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stub := &hookNotify{onSend: func(*notificationv1.Notification) { cancel() }}
	s.Notify = stub
	_, err := s.Drain(ctx, 50)
	require.ErrorIs(t, err, context.Canceled)
	require.Len(t, stub.sent(), 1, "nothing is sent after the cancel")

	var children []postreview.NoticeRecord
	require.NoError(t, db.Where("job_id = ? AND contact_id <> ''", "job-8").Find(&children).Error)
	require.Len(t, children, 3)
	for _, c := range children {
		require.NotEqual(t, "failed", c.Status)
		require.Less(t, c.Attempts, 2)
	}

	// Their lease runs out: the next drain delivers every notice.
	require.NoError(t, db.Exec(`UPDATE post_review_notices SET lease_until = now() - interval '1 second' WHERE status = 'sending'`).Error)
	stub.onSend = nil
	require.Equal(t, 3, drain(t, context.Background(), s).Sent)
	sent := stub.sent()
	require.Len(t, sent, 4)
	times := map[string]int{}
	for _, id := range sent {
		times[id]++
	}
	want := map[string]int{}
	for _, c := range children {
		want[c.ID] = 1
	}
	want[sent[0]] = 2 // sent before the cancel, not marked sent: resent under its id
	require.Equal(t, want, times, "every send carries its notice's own id")
}

// A job title is text: escaped in the email body, as written in the SMS.
func TestMessage_TitleRendersEscapedInEmailAndPlainInSMS(t *testing.T) {
	title := `<b>&"x"`
	msg, ok := postreview.Message(postreview.NoticeRecord{
		ID: "n1", Kind: postreview.KindHeld, ContactID: "mod-a", Title: title, Reason: "held: new poster review",
	}, "https://stawicv.test")
	require.True(t, ok)
	var def *notify.Definition
	for _, d := range notify.SyncCatalog(notify.Templates{}) {
		if d.Name == notify.DefaultTemplatePostReviewHeld {
			def = &d
		}
	}
	require.NotNil(t, def)
	render := func(part string) string {
		var out strings.Builder
		require.NoError(t, texttemplate.Must(texttemplate.New(part).Parse(def.Data[part])).Execute(&out, msg.Variables), part)
		return out.String()
	}
	html := render("html")
	require.Contains(t, html, "<strong>&lt;b&gt;&amp;&#34;x&#34;</strong>")
	require.NotContains(t, html, title)
	require.Contains(t, render("sms"), `"`+title+`"`)
	require.Contains(t, render("text"), title)
}

func TestSender_WithoutNotificationClientLeavesNoticesPending(t *testing.T) {
	_, s, db := newSender(t)
	s.Notify = nil
	s.Moderators = []string{"mod-a"}
	hold(t, db, "job-3", "")
	_, err := s.Drain(context.Background(), 50)
	require.ErrorIs(t, err, postreview.ErrNotifyUnavailable)
	rows := notices(t, db, "job-3")
	require.Len(t, rows, 1)
	require.Equal(t, "pending", rows[0].Status)
	require.Zero(t, rows[0].Attempts)
}

func TestSweep_KeepsFailedNoticesLongerAndDeletesInBatches(t *testing.T) {
	_, s, db := newSender(t)
	ctx := context.Background()
	add := func(prefix, status string, age time.Duration, n int) {
		rows := make([]postreview.NoticeRecord, 0, n)
		for i := range n {
			id := fmt.Sprintf("%s%05d", prefix, i)
			rows = append(rows, postreview.NoticeRecord{ID: id, Kind: postreview.KindHeld, JobID: "j", DedupeKey: id, Status: status})
		}
		require.NoError(t, db.CreateInBatches(&rows, 500).Error)
		require.NoError(t, db.Exec(`UPDATE post_review_notices SET modified_at = ? WHERE id LIKE ?`,
			time.Now().Add(-age), prefix+"%").Error)
	}
	day := 24 * time.Hour
	add("sentold", "sent", 31*day, 1200) // more than one batch
	add("sentnew", "sent", 29*day, 3)
	add("failmid", "failed", 31*day, 3)
	add("failold", "failed", 181*day, 3)
	add("pendold", "pending", 400*day, 2)

	require.NoError(t, s.Sweep(ctx))
	left := map[string]int64{}
	for _, p := range []string{"sentold", "sentnew", "failmid", "failold", "pendold"} {
		var n int64
		require.NoError(t, db.Model(&postreview.NoticeRecord{}).Where("id LIKE ?", p+"%").Count(&n).Error)
		left[p] = n
	}
	require.Equal(t, map[string]int64{"sentold": 0, "sentnew": 3, "failmid": 3, "failold": 0, "pendold": 2}, left)
}

func TestReadStats_CountsPendingFailedAndOldestPending(t *testing.T) {
	_, _, db := newSender(t)
	ctx := context.Background()
	st, err := postreview.ReadStats(ctx, db)
	require.NoError(t, err)
	require.Equal(t, postreview.Stats{}, st, "an empty outbox")

	oldest := time.Now().Add(-2 * time.Hour).UTC()
	for i, r := range []struct {
		status  string
		created time.Time
	}{
		{"pending", oldest}, {"sending", time.Now()}, {"failed", oldest.Add(-time.Hour)}, {"sent", oldest.Add(-time.Hour)},
	} {
		id := fmt.Sprintf("s%d", i)
		require.NoError(t, db.Create(&postreview.NoticeRecord{
			ID: id, Kind: postreview.KindHeld, JobID: "j", DedupeKey: id, Status: r.status, CreatedAt: r.created,
		}).Error)
	}
	st, err = postreview.ReadStats(ctx, db)
	require.NoError(t, err)
	require.Equal(t, int64(2), st.Pending, "pending and sending are not yet delivered")
	require.Equal(t, int64(1), st.Failed)
	require.WithinDuration(t, oldest, st.OldestPending, time.Millisecond)
}

func TestDrainHandler_SendsDueNoticesAndReportsTheCount(t *testing.T) {
	capture, s, db := newSender(t)
	s.Moderators = []string{"mod-a", "mod-b"}
	hold(t, db, "job-4", "Watchman")

	rec := httptest.NewRecorder()
	postreview.DrainHandler(s).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/_admin/posts/review-notices/drain", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"sent":2}`, rec.Body.String(), "the moderator notices created by the pass are sent in it")
	require.Len(t, capture.take(), 2)
}

// Unconfigured notification fails the run, so Trustage records it.
func TestDrainHandler_UnconfiguredNotificationFailsTheRun(t *testing.T) {
	_, s, _ := newSender(t)
	s.Notify = nil
	rec := httptest.NewRecorder()
	postreview.DrainHandler(s).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

// tokenAuthenticator stands in for Frame's JWT verifier: a known token puts
// its claims on the context, as a verified token would.
type tokenAuthenticator map[string]*security.AuthenticationClaims

func (a tokenAuthenticator) Authenticate(ctx context.Context, token string, _ ...security.AuthOption) (context.Context, error) {
	c, ok := a[token]
	if !ok {
		return ctx, errors.New("invalid token")
	}
	cp := *c
	return cp.ClaimsToContext(ctx), nil
}

// The drain route is mounted behind httpmw.RequireAdmin (apps/matching):
// the Trustage fire (auth mode "service") is admitted with the claims the
// matching deploy expects, and other callers are refused.
func TestDrainHandler_BehindRequireAdminAdmitsTheTrustageServiceCaller(t *testing.T) {
	const audience = "https://api.stawi.test/matching"
	claims := func(service string, aud []string, roles ...string) *security.AuthenticationClaims {
		c := &security.AuthenticationClaims{
			RegisteredClaims: jwt.RegisteredClaims{Subject: "sa-" + service, Audience: aud},
			ServiceName:      service,
		}
		c.Roles = roles
		return c
	}
	auth := tokenAuthenticator{
		"trustage":       claims("service_trustage", []string{audience}, "internal"),
		"trustage-other": claims("service_trustage", []string{"https://api.stawi.test/files"}, "internal"),
		"files":          claims("service_files", []string{audience}, "internal"),
		"seeker":         claims("", []string{audience}, "user"),
	}
	cases := []struct {
		name  string
		token string
		want  int
	}{
		{"trustage service caller", "trustage", http.StatusOK},
		{"trustage token for another app", "trustage-other", http.StatusForbidden},
		{"another internal service", "files", http.StatusForbidden},
		{"a signed-in seeker", "seeker", http.StatusForbidden},
		{"an unverifiable token", "forged", http.StatusForbidden},
		{"no token", "", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capture, s, db := newSender(t)
			s.Moderators = []string{"mod-a"}
			hold(t, db, "job-9", "Nanny")
			h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{
				Authenticator:   auth,
				ServiceCallers:  httpmw.ParseServiceCallers("service_trustage"), // ADMIN_SERVICE_CALLERS default
				ServiceAudience: audience,
			}, postreview.DrainHandler(s))
			req := httptest.NewRequest(http.MethodPost, "/_admin/posts/review-notices/drain", nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			if tc.want == http.StatusOK {
				require.Len(t, capture.take(), 1)
				return
			}
			require.Empty(t, capture.take())
			require.Len(t, notices(t, db, "job-9"), 1, "a refused caller drains nothing")
		})
	}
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

	// With moderators configured, a poster row is still sent as is, never
	// fanned out like a hold.
	s.Moderators = []string{"mod-1", "mod-2"}
	res, err := s.Drain(context.Background(), 50)
	require.NoError(t, err)
	require.Equal(t, postreview.DrainResult{Claimed: 2, Sent: 2}, res)
	byProfile := map[string]*notificationv1.Notification{}
	for _, m := range capture.take() {
		byProfile[m.GetRecipient().GetProfileId()] = m
		require.Empty(t, m.GetRecipient().GetContactId())
		require.Empty(t, m.GetType(), "no channel is forced on a poster: their own choice applies")
	}
	require.Len(t, byProfile, 2)
	var rows []postreview.NoticeRecord
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 2, "no moderator rows were created from poster notices")
	require.Equal(t, notify.DefaultTemplatePostReviewReleased, byProfile["poster-5"].GetTemplate())
	require.Equal(t, "https://stawicv.test/jobs/cook-1/", byProfile["poster-5"].GetPayload().GetFields()["job_url"].GetStringValue())
	require.Equal(t, notify.DefaultTemplatePostReviewRejected, byProfile["poster-6"].GetTemplate())
	require.Equal(t, "asks for a fee", byProfile["poster-6"].GetPayload().GetFields()["reason"].GetStringValue())
}
