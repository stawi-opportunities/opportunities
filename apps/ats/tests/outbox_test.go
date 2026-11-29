package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// fakeNotification is an in-process service-notification: it records every
// Send and fails with failCode while failCode is non-zero.
type fakeNotification struct {
	notificationv1connect.UnimplementedNotificationServiceHandler

	mu       sync.Mutex
	got      []*notificationv1.Notification
	failCode connect.Code
}

func (f *fakeNotification) Send(
	_ context.Context,
	req *connect.Request[notificationv1.SendRequest],
	stream *connect.ServerStream[notificationv1.SendResponse],
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failCode != 0 {
		return connect.NewError(f.failCode, nil)
	}
	f.got = append(f.got, req.Msg.GetData()...)
	return stream.Send(&notificationv1.SendResponse{})
}

func (f *fakeNotification) setFail(code connect.Code) {
	f.mu.Lock()
	f.failCode = code
	f.mu.Unlock()
}

// sentTo returns the notifications addressed to profileID. The test database
// is shared between suites, so a drain also sees other tests' pending rows.
func (f *fakeNotification) sentTo(profileID string) []*notificationv1.Notification {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*notificationv1.Notification
	for _, n := range f.got {
		if n.GetRecipient().GetProfileId() == profileID {
			out = append(out, n)
		}
	}
	return out
}

func newFakeNotification(t *testing.T) (*fakeNotification, notificationv1connect.NotificationServiceClient) {
	t.Helper()
	fake := &fakeNotification{}
	_, h := notificationv1connect.NewNotificationServiceHandler(fake)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return fake, notificationv1connect.NewNotificationServiceClient(http.DefaultClient, srv.URL)
}

type OutboxSuite struct {
	ATSBaseTestSuite
}

func TestOutboxSuite(t *testing.T) {
	suite.Run(t, new(OutboxSuite))
}

// bookInterview runs the recruiter flow up to a booked interview for a
// candidate profile and returns the interview id.
func (s *OutboxSuite) bookInterview(ctx context.Context, deps *Deps, candidateProfile string) string {
	t := s.T()
	rec := ClaimsContext(ctx, "t1", "p1", "rec-1")
	rules := make([]models.WeekRule, 0, 7)
	for d := time.Sunday; d <= time.Saturday; d++ {
		rules = append(rules, models.WeekRule{Weekday: int(d), Start: "00:00", End: "23:59"})
	}
	_, err := deps.Svc.SetAvailability(rec, business.SetAvailabilityInput{Timezone: "UTC", Rules: rules})
	require.NoError(t, err)
	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: "Platform engineer", Status: models.JobStatusOpen})
	require.NoError(t, err)
	a, err := deps.Svc.CreateApplication(rec, business.CreateApplicationInput{JobID: j.ID, ProfileID: candidateProfile})
	require.NoError(t, err)
	iv, err := deps.Svc.ProposeInterview(rec, business.ProposeInterviewInput{
		ApplicationID: a.ID, DurationMin: 30, Panel: []string{"rec-1"},
	})
	require.NoError(t, err)
	slots, err := deps.Svc.ListSlots(rec, iv.ID)
	require.NoError(t, err)
	require.NotEmpty(t, slots)
	_, err = deps.Svc.BookInterview(rec, business.BookInterviewInput{
		InterviewID: iv.ID, Start: slots[0].Start, End: slots[0].End,
	})
	require.NoError(t, err)
	return iv.ID
}

// outboxRow reads the interview's outbox row straight from the database, the
// way an operator (or the smoke test) sees it.
func (s *OutboxSuite) outboxRow(ctx context.Context, deps *Deps, interviewID string) models.OutboxMessage {
	t := s.T()
	var row models.OutboxMessage
	require.NoError(t, deps.Outbox.Pool().DB(ctx, false).
		Where("idempotency_key = ?", "interview.scheduled:"+interviewID).
		Take(&row).Error)
	return row
}

func (s *OutboxSuite) TestMarkSentAndMarkFailed_PersistToTheRow() {
	cases := []struct {
		name         string
		mark         func(ctx context.Context, deps *Deps, id string) error
		wantStatus   string
		wantAttempts int
	}{
		{
			name:         "MarkFailed records the attempt and keeps the row pending",
			mark:         func(ctx context.Context, d *Deps, id string) error { return d.Outbox.MarkFailed(ctx, id, 3) },
			wantStatus:   models.OutboxPending,
			wantAttempts: 3,
		},
		{
			name:         "MarkFailed at the attempt ceiling fails the row",
			mark:         func(ctx context.Context, d *Deps, id string) error { return d.Outbox.MarkFailed(ctx, id, 8) },
			wantStatus:   models.OutboxFailed,
			wantAttempts: 8,
		},
		{
			name:         "MarkSent marks the row sent",
			mark:         func(ctx context.Context, d *Deps, id string) error { return d.Outbox.MarkSent(ctx, id) },
			wantStatus:   models.OutboxSent,
			wantAttempts: 1,
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			t := s.T()
			ctx, deps := s.CreateService(t)
			ivID := s.bookInterview(ctx, deps, "cand-1")
			row := s.outboxRow(ctx, deps, ivID)
			require.Equal(t, models.OutboxPending, row.Status)

			// The drain runs on the process context: no request claims.
			require.NoError(t, tc.mark(context.Background(), deps, row.ID))

			got := s.outboxRow(ctx, deps, ivID)
			require.Equal(t, tc.wantStatus, got.Status, "status must persist")
			require.Equal(t, tc.wantAttempts, got.Attempts, "attempts must persist")
		})
	}
}

func (s *OutboxSuite) TestMarkSent_UnknownRowIsAnError() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	require.Error(t, deps.Outbox.MarkSent(ctx, "d0000000000000000000"))
	require.Error(t, deps.Outbox.MarkFailed(ctx, "d0000000000000000000", 1))
}

func (s *OutboxSuite) TestBookInterview_ImmediateSendDeliversAndClosesTheOutboxRow() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	ctx, deps := s.CreateServiceWithNotify(t, cli)

	cand := util.IDString()
	ivID := s.bookInterview(ctx, deps, cand)

	sent := fake.sentTo(cand)
	require.Len(t, sent, 1, "the booking must hand exactly one notification to service-notification")
	require.Equal(t, "template.opportunities.ats.interview.scheduled", sent[0].GetTemplate())
	require.Equal(t, "Platform engineer", sent[0].GetPayload().AsMap()["job_title"])
	require.Equal(t, ivID, sent[0].GetPayload().AsMap()["interview_id"])

	row := s.outboxRow(ctx, deps, ivID)
	require.Equal(t, models.OutboxSent, row.Status, "a delivered intent must not stay pending (the drain would send it again)")

	// A drain afterwards must not deliver a second email.
	w := &business.OutboxWorker{Outbox: deps.Outbox, Notify: cli, Interval: 20 * time.Millisecond}
	runCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	w.Run(runCtx)
	require.Len(t, fake.sentTo(cand), 1, "outbox drain re-sent an already delivered interview email")
}

func (s *OutboxSuite) TestOutboxWorker_RetriesRejectedSendThenDelivers() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	fake.setFail(connect.CodePermissionDenied)
	ctx, deps := s.CreateServiceWithNotify(t, cli)

	cand := util.IDString()
	ivID := s.bookInterview(ctx, deps, cand)
	row := s.outboxRow(ctx, deps, ivID)
	require.Equal(t, models.OutboxPending, row.Status, "a rejected immediate send must leave the intent pending")
	require.Empty(t, fake.sentTo(cand))

	w := &business.OutboxWorker{Outbox: deps.Outbox, Notify: cli, Interval: 20 * time.Millisecond}
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	require.Eventually(t, func() bool {
		return s.outboxRow(ctx, deps, ivID).Attempts >= 2
	}, 5*time.Second, 20*time.Millisecond, "the drain must record each rejected delivery attempt")
	require.Equal(t, models.OutboxPending, s.outboxRow(ctx, deps, ivID).Status)

	fake.setFail(0)
	require.Eventually(t, func() bool {
		return s.outboxRow(ctx, deps, ivID).Status == models.OutboxSent
	}, 5*time.Second, 20*time.Millisecond, "the drain must deliver once notification accepts")
	sent := fake.sentTo(cand)
	require.Len(t, sent, 1)
	require.Equal(t, ivID, sent[0].GetPayload().AsMap()["interview_id"])
	require.Equal(t, "Platform engineer", sent[0].GetPayload().AsMap()["job_title"])
}
