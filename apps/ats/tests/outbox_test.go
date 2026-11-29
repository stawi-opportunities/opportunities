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
// accepted Send, fails with failCode while it is non-zero, and holds each
// call for latency so concurrent senders overlap.
type fakeNotification struct {
	notificationv1connect.UnimplementedNotificationServiceHandler

	latency  time.Duration
	mu       sync.Mutex
	got      []*notificationv1.Notification
	failCode connect.Code
}

func (f *fakeNotification) Send(
	_ context.Context,
	req *connect.Request[notificationv1.SendRequest],
	stream *connect.ServerStream[notificationv1.SendResponse],
) error {
	if f.latency > 0 {
		time.Sleep(f.latency)
	}
	f.mu.Lock()
	code := f.failCode
	if code == 0 {
		f.got = append(f.got, req.Msg.GetData()...)
	}
	f.mu.Unlock()
	if code != 0 {
		return connect.NewError(code, nil)
	}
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

// claimedRow claims until the interview's row is among the claimed ones.
func (s *OutboxSuite) claimedRow(ctx context.Context, deps *Deps, rowID string, lease time.Duration) *models.OutboxMessage {
	t := s.T()
	claimed, err := deps.Outbox.Claim(ctx, 200, lease)
	require.NoError(t, err)
	for _, m := range claimed {
		if m.ID == rowID {
			return m
		}
	}
	t.Fatalf("row %s was not claimed", rowID)
	return nil
}

// runWorkers runs n outbox workers until the test ends.
func runWorkers(t *testing.T, deps *Deps, cli notificationv1connect.NotificationServiceClient, n int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range n {
		w := &business.OutboxWorker{Outbox: deps.Outbox, Notify: cli, Interval: 5 * time.Millisecond}
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.Run(ctx)
		}()
	}
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
}

func (s *OutboxSuite) TestClaim_ConcurrentClaimersLeaseEachRowOnce() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	var ids []string
	for range 4 {
		ids = append(ids, s.outboxRow(ctx, deps, s.bookInterview(ctx, deps, util.IDString())).ID)
	}

	var mu sync.Mutex
	claimedBy := map[string]int{}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := deps.Outbox.Claim(context.Background(), 200, time.Minute)
			if err != nil {
				t.Errorf("Claim: %v", err)
				return
			}
			mu.Lock()
			for _, r := range rows {
				claimedBy[r.ID]++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	for _, id := range ids {
		require.Equal(t, 1, claimedBy[id], "row %s must be leased by exactly one claimer", id)
		var row models.OutboxMessage
		require.NoError(t, deps.Outbox.Pool().DB(ctx, false).Where("id = ?", id).Take(&row).Error)
		require.Equal(t, models.OutboxSending, row.Status)
		require.Equal(t, 1, row.Attempts, "the claim counts the attempt")
	}
}

func (s *OutboxSuite) TestMarks_OnlyTheLeaseHolderMovesAClaimedRow() {
	cases := []struct {
		name         string
		act          func(ctx context.Context, d *Deps, row *models.OutboxMessage) error
		wantErr      bool
		wantStatus   string
		wantAttempts int
	}{
		{
			name: "holder marks sent",
			act: func(ctx context.Context, d *Deps, r *models.OutboxMessage) error {
				return d.Outbox.MarkSent(ctx, r.ID, r.ClaimToken)
			},
			wantStatus:   models.OutboxSent,
			wantAttempts: 1,
		},
		{
			name: "holder marks failed: back to pending for a retry",
			act: func(ctx context.Context, d *Deps, r *models.OutboxMessage) error {
				return d.Outbox.MarkFailed(ctx, r.ID, r.ClaimToken)
			},
			wantStatus:   models.OutboxPending,
			wantAttempts: 1,
		},
		{
			name: "another token cannot mark sent",
			act: func(ctx context.Context, d *Deps, r *models.OutboxMessage) error {
				return d.Outbox.MarkSent(ctx, r.ID, "not-the-holder")
			},
			wantErr:      true,
			wantStatus:   models.OutboxSending,
			wantAttempts: 1,
		},
		{
			name: "MarkFailed after MarkSent does not revert a sent row",
			act: func(ctx context.Context, d *Deps, r *models.OutboxMessage) error {
				if err := d.Outbox.MarkSent(ctx, r.ID, r.ClaimToken); err != nil {
					return err
				}
				return d.Outbox.MarkFailed(ctx, r.ID, r.ClaimToken)
			},
			wantErr:      true,
			wantStatus:   models.OutboxSent,
			wantAttempts: 1,
		},
		{
			name: "unknown row is an error",
			act: func(ctx context.Context, d *Deps, r *models.OutboxMessage) error {
				return d.Outbox.MarkSent(ctx, "d0000000000000000000", r.ClaimToken)
			},
			wantErr:      true,
			wantStatus:   models.OutboxSending,
			wantAttempts: 1,
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			t := s.T()
			ctx, deps := s.CreateService(t)
			ivID := s.bookInterview(ctx, deps, util.IDString())
			// The drain runs on the process context: no request claims.
			row := s.claimedRow(context.Background(), deps, s.outboxRow(ctx, deps, ivID).ID, time.Minute)

			err := tc.act(context.Background(), deps, row)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			got := s.outboxRow(ctx, deps, ivID)
			require.Equal(t, tc.wantStatus, got.Status)
			require.Equal(t, tc.wantAttempts, got.Attempts)
		})
	}
}

func (s *OutboxSuite) TestMarkFailed_AtTheAttemptCeilingFailsTheRow() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	ivID := s.bookInterview(ctx, deps, util.IDString())
	id := s.outboxRow(ctx, deps, ivID).ID
	for i := 1; i <= 8; i++ {
		row := s.claimedRow(context.Background(), deps, id, time.Minute)
		require.Equal(t, i, row.Attempts)
		require.NoError(t, deps.Outbox.MarkFailed(context.Background(), row.ID, row.ClaimToken))
	}
	got := s.outboxRow(ctx, deps, ivID)
	require.Equal(t, models.OutboxFailed, got.Status)
	require.Equal(t, 8, got.Attempts)
}

func (s *OutboxSuite) TestClaim_ExpiredLeaseIsReclaimed() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	ivID := s.bookInterview(ctx, deps, util.IDString())
	id := s.outboxRow(ctx, deps, ivID).ID

	stale := s.claimedRow(context.Background(), deps, id, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	fresh := s.claimedRow(context.Background(), deps, id, time.Minute)
	require.NotEqual(t, stale.ClaimToken, fresh.ClaimToken)
	require.Equal(t, 2, fresh.Attempts)

	require.Error(t, deps.Outbox.MarkSent(context.Background(), id, stale.ClaimToken), "the expired holder no longer owns the row")
	require.NoError(t, deps.Outbox.MarkSent(context.Background(), id, fresh.ClaimToken))
	require.Equal(t, models.OutboxSent, s.outboxRow(ctx, deps, ivID).Status)
}

func (s *OutboxSuite) TestBookInterview_ImmediateSendDeliversOnceWithTheRowID() {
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
	require.Equal(t, row.ID, sent[0].GetId(), "the notification id is the outbox row id, so notification can drop a repeat")

	// A drain afterwards must not deliver a second email.
	runWorkers(t, deps, cli, 1)
	time.Sleep(150 * time.Millisecond)
	require.Len(t, fake.sentTo(cand), 1, "outbox drain re-sent an already delivered interview email")
}

// I1: the immediate send and the drain (another pod, during a rollout) must
// not both deliver a row.
func (s *OutboxSuite) TestImmediateSendAndConcurrentDrains_SendEachInterviewOnce() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	fake.latency = 30 * time.Millisecond
	ctx, deps := s.CreateServiceWithNotify(t, cli)
	runWorkers(t, deps, cli, 2)

	var cands []string
	for range 5 {
		cand := util.IDString()
		cands = append(cands, cand)
		s.bookInterview(ctx, deps, cand)
	}
	time.Sleep(300 * time.Millisecond)
	for _, cand := range cands {
		require.Len(t, fake.sentTo(cand), 1, "candidate %s must get exactly one interview email", cand)
	}
}

// I1: two drainers over the same pending rows deliver each row once.
func (s *OutboxSuite) TestTwoConcurrentDrains_SendEachRowOnce() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	fake.latency = 20 * time.Millisecond
	ctx, deps := s.CreateService(t) // no immediate send: rows stay pending

	var cands, ivs []string
	for range 5 {
		cand := util.IDString()
		cands = append(cands, cand)
		ivs = append(ivs, s.bookInterview(ctx, deps, cand))
	}
	runWorkers(t, deps, cli, 2)

	require.Eventually(t, func() bool {
		for _, iv := range ivs {
			if s.outboxRow(ctx, deps, iv).Status != models.OutboxSent {
				return false
			}
		}
		return true
	}, 10*time.Second, 20*time.Millisecond)
	for i, cand := range cands {
		sent := fake.sentTo(cand)
		require.Len(t, sent, 1, "candidate %s must get exactly one interview email", cand)
		require.Equal(t, s.outboxRow(ctx, deps, ivs[i]).ID, sent[0].GetId())
	}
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
	require.Equal(t, 1, row.Attempts, "the rejected immediate send is an attempt")
	require.Empty(t, fake.sentTo(cand))

	runWorkers(t, deps, cli, 1)
	require.Eventually(t, func() bool {
		return s.outboxRow(ctx, deps, ivID).Attempts >= 3
	}, 5*time.Second, 10*time.Millisecond, "the drain must record each rejected delivery attempt")

	fake.setFail(0)
	require.Eventually(t, func() bool {
		return s.outboxRow(ctx, deps, ivID).Status == models.OutboxSent
	}, 5*time.Second, 10*time.Millisecond, "the drain must deliver once notification accepts")
	sent := fake.sentTo(cand)
	require.Len(t, sent, 1)
	require.Equal(t, ivID, sent[0].GetPayload().AsMap()["interview_id"])
	require.Equal(t, "Platform engineer", sent[0].GetPayload().AsMap()["job_title"])
}
