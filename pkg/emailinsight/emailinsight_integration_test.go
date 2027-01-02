//go:build integration

package emailinsight_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	mailboxv1 "github.com/antinvestor/service-mailbox/apps/default/gen/mailbox/v1"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	. "github.com/stawi-opportunities/opportunities/pkg/emailinsight"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

var testReadOnlyScopes = []string{
	"mailbox.connections.read",
	"mailbox.messages.read",
	"mailbox.events.consume",
}

type fakeMailbox struct {
	nextID        int
	connections   map[string]*mailboxv1.MailboxConnection
	grants        map[string]*mailboxv1.MailboxGrant
	events        map[string][]*mailboxv1.MailboxEvent
	messages      map[string]*mailboxv1.MailboxMessage
	connectReq    *mailboxv1.ConnectImapRequest
	updateReq     *mailboxv1.UpdateImapCredentialsRequest
	startReq      *mailboxv1.StartConnectionRequest
	getBodyCalls  int
	listEventCall int
	failList      error
	failUpdate    error
}

func newFakeMailbox() *fakeMailbox {
	return &fakeMailbox{
		connections: map[string]*mailboxv1.MailboxConnection{},
		grants:      map[string]*mailboxv1.MailboxGrant{},
		events:      map[string][]*mailboxv1.MailboxEvent{},
		messages:    map[string]*mailboxv1.MailboxMessage{},
	}
}

func (f *fakeMailbox) next(prefix string) string {
	f.nextID++
	return prefix + "-" + string(rune('0'+f.nextID))
}

func (f *fakeMailbox) StartConnection(_ context.Context, req *mailboxv1.StartConnectionRequest) (*mailboxv1.StartConnectionResponse, error) {
	f.startReq = req
	return &mailboxv1.StartConnectionResponse{AuthorizationUrl: "https://provider.test/authorize?state=s", State: "s", ExpiresAt: timestamppb.New(time.Now().Add(time.Minute))}, nil
}

func (f *fakeMailbox) ConnectImap(_ context.Context, req *mailboxv1.ConnectImapRequest) (*mailboxv1.ConnectImapResponse, error) {
	f.connectReq = req
	id := f.next("conn")
	conn := &mailboxv1.MailboxConnection{
		Id: id, ProfileId: req.GetProfileId(), Provider: mailboxv1.Provider_PROVIDER_IMAP,
		Address: req.GetEmailAddress(), Status: mailboxv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE,
		ProviderScopes: []string{"imap.read"}, BackfillWindowDays: req.GetBackfillWindowDays(),
		Verified: true, CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now(),
		Imap: &mailboxv1.ImapConnectionInfo{
			ImapHost: req.GetImapHost(), ImapPort: req.GetImapPort(), ImapTlsMode: req.GetImapTlsMode(),
			Username: req.GetUsername(),
		},
	}
	f.connections[id] = conn
	grant := &mailboxv1.MailboxGrant{
		Id: f.next("grant"), ConnectionId: id, Consumer: req.GetConsumer(), Purpose: req.GetPurpose(),
		Scopes: append([]string{}, req.GetScopes()...), Status: mailboxv1.GrantStatus_GRANT_STATUS_ACTIVE,
		CreatedAt: timestamppb.Now(),
	}
	f.grants[grant.Id] = grant
	return &mailboxv1.ConnectImapResponse{Connection: conn, Grant: grant}, nil
}

func (f *fakeMailbox) UpdateImapCredentials(_ context.Context, req *mailboxv1.UpdateImapCredentialsRequest) (*mailboxv1.UpdateImapCredentialsResponse, error) {
	f.updateReq = req
	conn := f.connections[req.GetConnectionId()]
	if conn == nil {
		return nil, connect.NewError(connect.CodeNotFound, "not found")
	}
	if f.failUpdate != nil {
		return nil, connect.NewError(connect.CodeUnavailable, "mail provider is unavailable")
	}
	if req.GetImapHost() != "" && conn.Imap != nil {
		conn.Imap.ImapHost = req.GetImapHost()
	}
	if req.GetImapPort() != 0 && conn.Imap != nil {
		conn.Imap.ImapPort = req.GetImapPort()
	}
	if req.GetEmailAddress() != "" {
		conn.Address = req.GetEmailAddress()
	}
	conn.Status = mailboxv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE
	conn.LastErrorCode = ""
	return &mailboxv1.UpdateImapCredentialsResponse{Connection: conn}, nil
}

func (f *fakeMailbox) ListConnections(_ context.Context, req *mailboxv1.ListConnectionsRequest) (*mailboxv1.ListConnectionsResponse, error) {
	out := make([]*mailboxv1.MailboxConnection, 0)
	for _, c := range f.connections {
		if c.GetProfileId() == req.GetProfileId() && (req.GetIncludeRevoked() || c.GetStatus() != mailboxv1.ConnectionStatus_CONNECTION_STATUS_REVOKED) {
			out = append(out, c)
		}
	}
	return &mailboxv1.ListConnectionsResponse{Connections: out}, nil
}

func (f *fakeMailbox) GetConnection(_ context.Context, req *mailboxv1.GetConnectionRequest) (*mailboxv1.GetConnectionResponse, error) {
	c := f.connections[req.GetConnectionId()]
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, "not found")
	}
	return &mailboxv1.GetConnectionResponse{Connection: c}, nil
}

func (f *fakeMailbox) PauseConnection(_ context.Context, req *mailboxv1.PauseConnectionRequest) (*mailboxv1.PauseConnectionResponse, error) {
	c := f.connections[req.GetConnectionId()]
	c.Status = mailboxv1.ConnectionStatus_CONNECTION_STATUS_PAUSED
	return &mailboxv1.PauseConnectionResponse{Connection: c}, nil
}

func (f *fakeMailbox) ResumeConnection(_ context.Context, req *mailboxv1.ResumeConnectionRequest) (*mailboxv1.ResumeConnectionResponse, error) {
	c := f.connections[req.GetConnectionId()]
	c.Status = mailboxv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE
	return &mailboxv1.ResumeConnectionResponse{Connection: c}, nil
}

func (f *fakeMailbox) DisconnectConnection(_ context.Context, req *mailboxv1.DisconnectConnectionRequest) (*mailboxv1.DisconnectConnectionResponse, error) {
	c := f.connections[req.GetConnectionId()]
	c.Status = mailboxv1.ConnectionStatus_CONNECTION_STATUS_REVOKED
	for _, g := range f.grants {
		if g.ConnectionId == c.Id {
			g.Status = mailboxv1.GrantStatus_GRANT_STATUS_REVOKED
		}
	}
	return &mailboxv1.DisconnectConnectionResponse{Connection: c}, nil
}

func (f *fakeMailbox) ListGrants(_ context.Context, req *mailboxv1.ListGrantsRequest) (*mailboxv1.ListGrantsResponse, error) {
	out := make([]*mailboxv1.MailboxGrant, 0)
	for _, g := range f.grants {
		c := f.connections[g.ConnectionId]
		if c != nil && (req.GetProfileId() == "" || c.ProfileId == req.GetProfileId()) &&
			(req.GetConnectionId() == "" || g.ConnectionId == req.GetConnectionId()) {
			out = append(out, g)
		}
	}
	return &mailboxv1.ListGrantsResponse{Grants: out}, nil
}

func (f *fakeMailbox) RevokeGrant(_ context.Context, req *mailboxv1.RevokeGrantRequest) (*mailboxv1.RevokeGrantResponse, error) {
	g := f.grants[req.GetGrantId()]
	if g == nil {
		return nil, connect.NewError(connect.CodeNotFound, "not found")
	}
	g.Status = mailboxv1.GrantStatus_GRANT_STATUS_REVOKED
	return &mailboxv1.RevokeGrantResponse{Grant: g}, nil
}

func (f *fakeMailbox) ListEvents(_ context.Context, req *mailboxv1.ListEventsRequest) (*mailboxv1.ListEventsResponse, error) {
	f.listEventCall++
	if f.failList != nil {
		return nil, f.failList
	}
	all := f.events[req.GetProfileId()]
	out := make([]*mailboxv1.MailboxEvent, 0)
	for _, ev := range all {
		if ev.ConnectionId != req.GetConnectionId() || ev.Sequence <= req.GetAfterSequence() {
			continue
		}
		out = append(out, ev)
		if int32(len(out)) >= req.GetLimit() {
			break
		}
	}
	return &mailboxv1.ListEventsResponse{Events: out}, nil
}

func (f *fakeMailbox) GetMessage(_ context.Context, req *mailboxv1.GetMessageRequest) (*mailboxv1.GetMessageResponse, error) {
	m := f.messages[req.GetMessageId()]
	if m == nil {
		return nil, connect.NewError(connect.CodeNotFound, "not found")
	}
	clone := &mailboxv1.MailboxMessage{
		Id: m.Id, ConnectionId: m.ConnectionId, ProfileId: m.ProfileId,
		ProviderMessageId: m.ProviderMessageId, ThreadId: m.ThreadId, Direction: m.Direction,
		FromAddress: m.FromAddress, ToAddresses: m.ToAddresses, CcAddresses: m.CcAddresses,
		Subject: m.Subject, Snippet: m.Snippet, Labels: m.Labels, AttachmentCount: m.AttachmentCount,
		ReceivedAt: m.ReceivedAt, UpdatedAt: m.UpdatedAt, Deleted: m.Deleted,
	}
	if req.GetIncludeBody() {
		f.getBodyCalls++
		clone.BodyText = m.BodyText
	}
	return &mailboxv1.GetMessageResponse{Message: clone}, nil
}

func (f *fakeMailbox) ExportProfileData(_ context.Context, req *mailboxv1.ExportProfileDataRequest) (*mailboxv1.ExportProfileDataResponse, error) {
	conns := make([]*mailboxv1.MailboxConnection, 0)
	grants := make([]*mailboxv1.MailboxGrant, 0)
	for _, c := range f.connections {
		if c.ProfileId == req.GetProfileId() {
			conns = append(conns, c)
		}
	}
	for _, g := range f.grants {
		if c := f.connections[g.ConnectionId]; c != nil && c.ProfileId == req.GetProfileId() {
			grants = append(grants, g)
		}
	}
	return &mailboxv1.ExportProfileDataResponse{ProfileId: req.GetProfileId(), Connections: conns, Grants: grants}, nil
}

func (f *fakeMailbox) DeleteProfileData(_ context.Context, req *mailboxv1.DeleteProfileDataRequest) (*mailboxv1.DeleteProfileDataResponse, error) {
	var count int32
	for id, c := range f.connections {
		if c.ProfileId == req.GetProfileId() {
			count++
			delete(f.connections, id)
		}
	}
	for id, g := range f.grants {
		if c := f.connections[g.ConnectionId]; c == nil {
			delete(f.grants, id)
		}
	}
	delete(f.events, req.GetProfileId())
	return &mailboxv1.DeleteProfileDataResponse{Connections: count}, nil
}

type fakeClassifier struct {
	calls   int
	outputs []*Classification
	errs    []error
}

func (f *fakeClassifier) Classify(_ context.Context, _ ClassifyInput) (*Classification, error) {
	f.calls++
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return nil, err
		}
	}
	if len(f.outputs) == 0 {
		return &Classification{Relevant: false, SignalKind: KindUnrelated}, nil
	}
	out := f.outputs[0]
	f.outputs = f.outputs[1:]
	return out, nil
}

type testEnv struct {
	ctx      context.Context
	db       *sql.DB
	store    *Store
	mailbox  *fakeMailbox
	apps     *applications.Store
	outcomes *applications.OutcomeStore
	outbox   *applications.OutboxStore
	svc      *Service
	worker   *Worker
	classify *fakeClassifier
	now      time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := NewStore(db)
	mailbox := newFakeMailbox()
	apps := applications.NewStore(db)
	outcomes := applications.NewOutcomeStore(db)
	outbox := applications.NewOutboxStore(db)
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	svc := &Service{
		Store: store, Mailbox: mailbox, Applications: apps, Outcomes: outcomes,
		OAuthProviders: []string{"gmail"}, PublicSiteURL: "https://opportunities.test",
		DefaultBackfillDays: 90,
	}
	classify := &fakeClassifier{}
	worker := &Worker{
		Store: store, Mailbox: mailbox, Classifier: classify, Applications: apps, Outcomes: outcomes, Outbox: outbox,
		Interval: time.Minute, Lease: time.Minute, EventsLimit: 50, Batch: 10, MaxPages: 3,
		AutoApplyThreshold: 0.90, MinConfidence: 0.45,
	}
	env := &testEnv{ctx: ctx, db: db, store: store, mailbox: mailbox, apps: apps, outcomes: outcomes, outbox: outbox, svc: svc, worker: worker, classify: classify, now: now}
	svc.Now = func() time.Time { return env.now }
	worker.Now = func() time.Time { return env.now }
	return env
}

func (e *testEnv) insertApplication(t *testing.T, candidateID, appID, oppID, title, employer string) {
	t.Helper()
	_, err := e.db.ExecContext(e.ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, issuing_entity, apply_url, status)
		VALUES ($1::varchar, $2::text, 'job', $3, $4, 'https://apply.test', 'active') ON CONFLICT DO NOTHING`, oppID, oppID, title, employer)
	require.NoError(t, err)
	appliedAt := e.now.Add(-24 * time.Hour)
	_, err = e.apps.Create(e.ctx, applications.Application{
		ApplicationID: appID, CandidateID: candidateID, OpportunityID: oppID, MatchID: "manual-" + appID,
		Status: applications.StatusSubmitted, SubmittedAt: &appliedAt,
	})
	require.NoError(t, err)
}

func (e *testEnv) addMessage(t *testing.T, profile, connectionID, messageID, from, subject, snippet, body string) {
	t.Helper()
	received := e.now.Add(-time.Minute)
	e.mailbox.messages[messageID] = &mailboxv1.MailboxMessage{
		Id: messageID, ConnectionId: connectionID, ProfileId: profile,
		ProviderMessageId: "provider-" + messageID, ThreadId: "thread-" + messageID,
		Direction:   mailboxv1.MessageDirection_MESSAGE_DIRECTION_INBOUND,
		FromAddress: from, ToAddresses: []string{profile}, Subject: subject, Snippet: snippet,
		ReceivedAt: timestamppb.New(received), UpdatedAt: timestamppb.New(received), BodyText: body,
	}
	e.mailbox.events[profile] = append(e.mailbox.events[profile], &mailboxv1.MailboxEvent{
		Id: "ev-" + messageID, Sequence: int64(len(e.mailbox.events[profile]) + 1),
		Type: mailboxv1.EventType_EVENT_TYPE_MESSAGE_RECEIVED, ConnectionId: connectionID,
		ProfileId: profile, MessageId: messageID, OccurredAt: timestamppb.New(received),
	})
}

func TestEmailInsightServiceConnectionLifecycleAndSecurity(t *testing.T) {
	e := newTestEnv(t)
	profileA := "profile-a"
	view, err := e.svc.ConnectImap(e.ctx, profileA, ConnectImapInput{
		IMAPHost: "imap.fastmail.com", IMAPPort: 993, IMAPTLSMode: "tls",
		Username: "a@example.com", Password: "app-password", EmailAddress: "a@example.com",
	})
	require.NoError(t, err)
	require.Equal(t, "imap", view.Provider)
	require.Equal(t, "a@example.com", view.Address)
	require.Equal(t, "active", view.Status)
	require.True(t, view.Verified)
	require.NotNil(t, view.IMAP)
	require.Equal(t, "imap.fastmail.com", view.IMAP.IMAPHost)
	require.NotNil(t, e.mailbox.connectReq)
	require.Equal(t, "stawi-cv", e.mailbox.connectReq.GetConsumer())
	require.Equal(t, testReadOnlyScopes, e.mailbox.connectReq.GetScopes(), "connected email must request read-only scopes only")
	require.Equal(t, 90, int(e.mailbox.connectReq.GetBackfillWindowDays()))
	require.NotContains(t, e.mailbox.connectReq.GetScopes(), "mailbox.drafts.write")

	// No password/token can leak through any JSON view.
	raw, err := json.Marshal(view)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "app-password")
	status, err := e.svc.Status(e.ctx, profileA)
	require.NoError(t, err)
	require.True(t, status.Configured)
	require.Len(t, status.Connections, 1)
	require.Len(t, status.Connections[0].Grants, 1)
	rawStatus, err := json.Marshal(status)
	require.NoError(t, err)
	require.NotContains(t, string(rawStatus), "app-password")
	require.NotContains(t, string(rawStatus), "password")

	// A second candidate cannot see or act on candidate A's connection.
	otherStatus, err := e.svc.Status(e.ctx, "profile-b")
	require.NoError(t, err)
	require.Empty(t, otherStatus.Connections)
	_, err = e.svc.Pause(e.ctx, "profile-b", view.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = e.svc.RotateImapCredentials(e.ctx, "profile-b", view.ID, UpdateImapInput{Password: "app-password"})
	require.ErrorIs(t, err, ErrNotFound)

	// Rotation verifies the new password through the Mailbox Service and
	// keeps the same connection id; a failed rotation leaves no bad state.
	e.mailbox.failUpdate = errors.New("provider down")
	_, err = e.svc.RotateImapCredentials(e.ctx, profileA, view.ID, UpdateImapInput{Password: "bad"})
	require.ErrorIs(t, err, ErrProvider)
	e.mailbox.failUpdate = nil
	rotated, err := e.svc.RotateImapCredentials(e.ctx, profileA, view.ID, UpdateImapInput{Password: "new-password", IMAPHost: "imap.fastmail.com"})
	require.NoError(t, err)
	require.Equal(t, view.ID, rotated.ID)
	require.Equal(t, "new-password", e.mailbox.updateReq.GetPassword())
	require.NotContains(t, mustJSON(t, rotated), "new-password")

	// Pause/resume/disconnect update both sides and the local worker watch.
	paused, err := e.svc.Pause(e.ctx, profileA, view.ID)
	require.NoError(t, err)
	require.Equal(t, "paused", paused.Status)
	watch, err := e.store.ClaimDueWatch(e.ctx, e.now.Add(time.Hour), time.Minute)
	require.NoError(t, err)
	require.Nil(t, watch, "paused connection must not be claimed by the worker")
	resumed, err := e.svc.Resume(e.ctx, profileA, view.ID)
	require.NoError(t, err)
	require.Equal(t, "active", resumed.Status)
	watch, err = e.store.ClaimDueWatch(e.ctx, e.now.Add(time.Hour), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, watch, "resumed connection becomes pollable")
	require.NoError(t, e.store.FinishWatch(e.ctx, watch.ID, 0, e.now, "", false, e.now))

	disconnected, err := e.svc.Disconnect(e.ctx, profileA, view.ID)
	require.NoError(t, err)
	require.Equal(t, "revoked", disconnected.Status)
	require.NotNil(t, e.mailbox.connections[view.ID])
	require.Equal(t, mailboxv1.ConnectionStatus_CONNECTION_STATUS_REVOKED, e.mailbox.connections[view.ID].GetStatus())

	// A reconnect gets a fresh active connection and grant; another candidate
	// cannot revoke it, the owner can; account export metadata is safe and
	// delete removes mailbox data.
	view2, err := e.svc.ConnectImap(e.ctx, profileA, ConnectImapInput{IMAPHost: "imap.fastmail.com", Username: "a@example.com", Password: "app-password", EmailAddress: "a@example.com"})
	require.NoError(t, err)
	require.Len(t, view2.Grants, 1)
	err = e.svc.RevokeGrant(e.ctx, "profile-b", view2.Grants[0].ID)
	require.ErrorIs(t, err, ErrNotFound)
	require.NoError(t, e.svc.RevokeGrant(e.ctx, profileA, view2.Grants[0].ID))
	require.Equal(t, mailboxv1.GrantStatus_GRANT_STATUS_REVOKED, e.mailbox.grants[view2.Grants[0].ID].GetStatus())
	export, err := e.svc.ExportForAccount(e.ctx, profileA)
	require.NoError(t, err)
	require.Len(t, export.Connections, 2)
	require.NotContains(t, mustJSON(t, export), "app-password")
	n, err := e.svc.DeleteProfileData(e.ctx, profileA)
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
	require.Empty(t, e.mailbox.connections)
}

func fakeConnectionID(e *testEnv) string {
	for id := range e.mailbox.connections {
		return id
	}
	return ""
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

func TestEmailInsightOAuthStartOnlyConfiguredProvidersReadOnly(t *testing.T) {
	e := newTestEnv(t)
	url, state, _, err := e.svc.StartOAuth(e.ctx, "profile-a", "gmail")
	require.NoError(t, err)
	require.Contains(t, url, "provider.test")
	require.Equal(t, "s", state)
	require.NotNil(t, e.mailbox.startReq)
	require.Equal(t, mailboxv1.Provider_PROVIDER_GMAIL, e.mailbox.startReq.GetProvider())
	require.Equal(t, testReadOnlyScopes, e.mailbox.startReq.GetScopes())
	require.Equal(t, "https://opportunities.test/?email=connected#settings", e.mailbox.startReq.GetReturnUrl())
	_, _, _, err = e.svc.StartOAuth(e.ctx, "profile-a", "microsoft")
	require.ErrorIs(t, err, ErrInvalid)
}

func signalIDForMessage(t *testing.T, e *testEnv, profile, messageID string) string {
	t.Helper()
	signals, err := e.store.ListSignals(e.ctx, profile, "", 50)
	require.NoError(t, err)
	for _, sig := range signals {
		if sig.MailboxMessageID == messageID {
			return sig.ID
		}
	}
	t.Fatalf("signal for message %q not found", messageID)
	return ""
}

func TestEmailInsightEmailSignalsWriteOutcomeLedgerIdempotently(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-outcome-ledger"
	e.insertApplication(t, profile, "app-interview", "opp-interview", "Backend Engineer", "Acme Ltd")
	e.insertApplication(t, profile, "app-offer", "opp-offer", "Data Analyst", "Beta Corp")
	e.insertApplication(t, profile, "app-reject", "opp-reject", "Ops Lead", "Gamma Co")
	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{IMAPHost: "imap.fastmail.com", Username: "candidate@example.com", Password: "pw", EmailAddress: "candidate@example.com"})
	require.NoError(t, err)
	connID := view.ID

	e.addMessage(t, profile, connID, "msg-interview", "Recruiter <jobs@acme.test>", "Interview invitation - Backend Engineer", "Let's schedule your interview", "SECRET_BODY_MARKER interview full body")
	e.addMessage(t, profile, connID, "msg-offer", "talent@beta.test", "Offer for Data Analyst", "We are pleased to make an offer", "SECRET_BODY_MARKER offer body")
	e.addMessage(t, profile, connID, "msg-reject", "no-reply@lever.co", "Update on your application", "We won't be moving forward", "SECRET_BODY_MARKER rejection body")
	e.addMessage(t, profile, connID, "msg-screen", "talent@acme.test", "Your application update", "We reviewed your application", "screening body")
	e.addMessage(t, profile, connID, "msg-unlinked", "jobs@myworkdayjobs.com", "Interview invitation", "Let's schedule an interview", "unlinked body")
	e.addMessage(t, profile, connID, "msg-cancel", "talent@acme.test", "Interview cancelled", "Your interview was cancelled", "cancel body")
	e.classify.outputs = []*Classification{
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.72, ApplicationID: "app-interview", Stage: "interview", Employer: "Acme Ltd", Role: "Backend Engineer", Excerpt: "SECRET_EXCERPT_MARKER invite"},
		{Relevant: true, SignalKind: KindOffer, Confidence: 0.72, ApplicationID: "app-offer", Stage: "offer", Employer: "Beta Corp", Role: "Data Analyst", Excerpt: "offer excerpt"},
		{Relevant: true, SignalKind: KindRejection, Confidence: 0.72, ApplicationID: "app-reject", Stage: "rejected", Employer: "Gamma Co", Role: "Ops Lead", Excerpt: "rejection excerpt"},
		{Relevant: true, SignalKind: KindScreening, Confidence: 0.72, ApplicationID: "app-interview", Stage: "responded", Employer: "Acme Ltd", Role: "Backend Engineer", Excerpt: "screening excerpt"},
		{Relevant: true, SignalKind: KindOffer, Confidence: 0.95, ApplicationID: "", Employer: "Unknown", Excerpt: "unlinked excerpt"},
		{Relevant: true, SignalKind: KindInterviewCancel, Confidence: 0.72, ApplicationID: "app-interview", Employer: "Acme Ltd", Role: "Backend Engineer", Excerpt: "cancel excerpt"},
	}

	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, sum.Errors)
	require.Equal(t, 6, sum.Signals)
	require.Equal(t, 0, sum.AutoApplied, "medium-confidence signals stay suggested")

	// Unconfirmed linked signals record email_detected with derived data only.
	for appID, wantCount := range map[string]int{
		"app-interview": 2, // detected interview plus its cancellation event
		"app-offer":     1,
		"app-reject":    1,
	} {
		state, stateErr := e.outcomes.GetState(e.ctx, appID)
		require.NoError(t, stateErr)
		require.Equal(t, applications.VerificationEmailDetected, state.Verification, appID)
		count, countErr := e.outcomes.CountEvents(e.ctx, appID)
		require.NoError(t, countErr)
		require.Equal(t, wantCount, count, "one detected event per linked actionable signal")
	}
	// Non-outcome kinds (screening) and unlinked signals do not write events;
	// an interview cancellation is recorded as its own event and removes the
	// cancelled interview from counted milestones.
	count, err := e.outcomes.CountEvents(e.ctx, "app-interview")
	require.NoError(t, err)
	require.Equal(t, 2, count, "screening adds nothing; interview_cancel writes its own event")
	metrics, err := e.outcomes.Metrics(e.ctx, e.now.Add(-time.Hour), e.now.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, int64(0), metrics.Funnel.Interview, "cancelled interview is not counted")
	events, err := e.outcomes.ListEventsByCandidate(e.ctx, profile, 50)
	require.NoError(t, err)
	require.Len(t, events, 4, "unlinked offer and non-outcome signals write no ledger event")
	for _, ev := range events {
		require.NotEmpty(t, ev.ApplicationID)
		raw := string(ev.Data)
		require.Contains(t, raw, `"kind"`)
		require.Contains(t, raw, `"confidence"`)
		require.Contains(t, raw, `"signal_id"`)
		require.Contains(t, raw, `"application_id"`)
		require.NotContains(t, raw, "SECRET_BODY_MARKER", "raw mailbox body never reaches the ledger")
		require.NotContains(t, raw, "SECRET_EXCERPT_MARKER", "signal excerpt never reaches the ledger")
		require.NotContains(t, raw, "jobs@acme.test", "sender address never reaches the ledger")
	}

	// Tracker stays unchanged for suggested signals.
	app, err := e.apps.GetByPair(e.ctx, profile, "opp-interview")
	require.NoError(t, err)
	require.Empty(t, app.SeekerStage, "medium-confidence signal does not overwrite tracker")

	// Confirm -> email_confirmed, upgrading the same milestone once.
	interviewID := signalIDForMessage(t, e, profile, "msg-interview")
	confirmed, err := e.svc.ConfirmSignal(e.ctx, profile, interviewID, "")
	require.NoError(t, err)
	require.Equal(t, SignalStatusConfirmed, confirmed.Status)
	state, err := e.outcomes.GetState(e.ctx, "app-interview")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationEmailConfirmed, state.Verification)
	require.NotNil(t, state.FirstInterviewAt)
	count, err = e.outcomes.CountEvents(e.ctx, "app-interview")
	require.NoError(t, err)
	require.Equal(t, 3, count, "confirmation records one upgrade event after detection and cancellation")

	// Repeat confirmation is idempotent and does not add an event.
	_, err = e.svc.ConfirmSignal(e.ctx, profile, interviewID, "")
	require.NoError(t, err)
	count, err = e.outcomes.CountEvents(e.ctx, "app-interview")
	require.NoError(t, err)
	require.Equal(t, 3, count)
	app, _ = e.apps.GetByPair(e.ctx, profile, "opp-interview")
	require.Equal(t, "interview", app.SeekerStage)

	// Confirming a terminal rejection upgrades it once.
	rejectID := signalIDForMessage(t, e, profile, "msg-reject")
	_, err = e.svc.ConfirmSignal(e.ctx, profile, rejectID, "")
	require.NoError(t, err)
	state, err = e.outcomes.GetState(e.ctx, "app-reject")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeNotSelected, state.CurrentOutcome)
	require.Equal(t, applications.VerificationEmailConfirmed, state.Verification)
	count, _ = e.outcomes.CountEvents(e.ctx, "app-reject")
	require.Equal(t, 2, count)

	// Ignored signal does not record a confirmation.
	offerID := signalIDForMessage(t, e, profile, "msg-offer")
	ignored, err := e.svc.IgnoreSignal(e.ctx, profile, offerID)
	require.NoError(t, err)
	require.Equal(t, SignalStatusIgnored, ignored.Status)
	state, err = e.outcomes.GetState(e.ctx, "app-offer")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationEmailDetected, state.Verification)
	count, _ = e.outcomes.CountEvents(e.ctx, "app-offer")
	require.Equal(t, 1, count)
	_, err = e.svc.ConfirmSignal(e.ctx, profile, offerID, "")
	require.ErrorIs(t, err, ErrConflict)
	count, _ = e.outcomes.CountEvents(e.ctx, "app-offer")
	require.Equal(t, 1, count)

	// Redelivering mailbox events does not create duplicate signals or events.
	_, err = e.db.ExecContext(e.ctx, `UPDATE email_mailbox_watches SET event_cursor = 0, next_poll_at = $1, lease_until = NULL WHERE candidate_id = $2`, e.now.Add(-time.Minute), profile)
	require.NoError(t, err)
	callsBefore := e.classify.calls
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, sum.Signals)
	require.Equal(t, callsBefore, e.classify.calls)
	for appID, wantCount := range map[string]int{"app-interview": 3, "app-offer": 1, "app-reject": 2} {
		got, countErr := e.outcomes.CountEvents(e.ctx, appID)
		require.NoError(t, countErr)
		require.Equal(t, wantCount, got, appID)
	}
}

func TestEmailInsightAutoApplyKeepsSeekerStageAndRecordsDetected(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-stage-kept"
	e.insertApplication(t, profile, "app-1", "opp-1", "Backend Engineer", "Acme Ltd")
	preset := applications.SeekerOffer
	_, err := e.apps.SetSeekerStage(e.ctx, profile, "opp-1", applications.StageUpdate{Stage: &preset})
	require.NoError(t, err)
	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{IMAPHost: "imap.fastmail.com", Username: "candidate@example.com", Password: "pw", EmailAddress: "candidate@example.com"})
	require.NoError(t, err)
	e.addMessage(t, profile, view.ID, "msg-interview", "jobs@acme.test", "Interview invitation", "Let's schedule your interview", "Invite body")
	e.classify.outputs = []*Classification{{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.95, ApplicationID: "app-1", Stage: "interview", Employer: "Acme Ltd"}}

	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Signals)
	require.Equal(t, 0, sum.AutoApplied, "auto-apply never overwrites a seeker-set stage")
	app, err := e.apps.GetByPair(e.ctx, profile, "opp-1")
	require.NoError(t, err)
	require.Equal(t, string(applications.SeekerOffer), app.SeekerStage)
	sig, err := e.store.SignalByMessage(e.ctx, profile, view.ID, "msg-interview")
	require.NoError(t, err)
	require.Equal(t, SignalStatusSuggested, sig.Status)
	state, err := e.outcomes.GetState(e.ctx, "app-1")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationEmailDetected, state.Verification)
}

func TestEmailInsightDeterministicLinkingStoresMethodAndFailsClosed(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-linking"
	e.insertApplication(t, profile, "app-acme", "opp-acme", "Backend Engineer", "Acme Ltd")
	e.insertApplication(t, profile, "app-beta", "opp-beta", "Data Analyst", "Beta Corp")
	e.insertApplication(t, profile, "app-amb-1", "opp-amb-1", "Ops Lead", "Gamma Co")
	e.insertApplication(t, profile, "app-amb-2", "opp-amb-2", "Ops Lead", "Gamma Co")
	e.insertApplication(t, profile, "app-future", "opp-future", "Nurse", "Afya")
	e.insertApplication(t, profile, "app-thread", "opp-thread", "Cook", "Kitchen")
	future := e.now.Add(48 * time.Hour)
	_, err := e.db.ExecContext(e.ctx, `UPDATE applications SET submitted_at = $1 WHERE candidate_id = $2 AND application_id = 'app-future'`, future, profile)
	require.NoError(t, err)

	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{
		IMAPHost: "imap.fastmail.com", Username: "candidate@example.com", Password: "pw", EmailAddress: "candidate@example.com",
	})
	require.NoError(t, err)

	e.addMessage(t, profile, view.ID, "msg-domain", "jobs@acme.test", "Your application update", "Update", "SECRET_BODY_MARKER domain body")
	e.addMessage(t, profile, view.ID, "msg-spoof", "jobs@acme-jobs.evil.test", "Your application update", "Update", "SECRET_BODY_MARKER spoof body")
	e.addMessage(t, profile, view.ID, "msg-ambiguous", "jobs@gamma.test", "Your application update", "Update", "SECRET_BODY_MARKER ambiguous body")
	e.addMessage(t, profile, view.ID, "msg-before", "jobs@afya.test", "Your application update", "Update", "SECRET_BODY_MARKER before body")
	e.addMessage(t, profile, view.ID, "msg-thread-1", "jobs@kitchen.test", "Your application update", "Update", "SECRET_BODY_MARKER thread one")
	e.addMessage(t, profile, view.ID, "msg-thread-2", "jobs@relay.test", "Your application update", "Update", "SECRET_BODY_MARKER thread two")
	e.mailbox.messages["msg-thread-1"].ThreadId = "thread-continuity"
	e.mailbox.messages["msg-thread-2"].ThreadId = "thread-continuity"
	e.classify.outputs = []*Classification{
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.91, ApplicationID: "app-beta",
			Stage: "interview", Employer: "Acme Ltd", Role: "Backend Engineer", Excerpt: "domain excerpt"},
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.91, ApplicationID: "app-acme",
			Stage: "interview", Employer: "Acme Ltd", Excerpt: "spoof excerpt"},
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.91,
			Stage: "interview", Employer: "Gamma Co", Role: "Ops Lead", Excerpt: "ambiguous excerpt"},
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.91, ApplicationID: "app-future",
			Stage: "interview", Employer: "Afya", Role: "Nurse", Excerpt: "before excerpt"},
		{Relevant: true, SignalKind: KindScreening, Confidence: 0.8,
			Stage: "responded", Employer: "Kitchen", Excerpt: "thread one excerpt"},
		{Relevant: true, SignalKind: KindRecruiterReply, Confidence: 0.8,
			Stage: "responded", Excerpt: "thread two excerpt"},
	}

	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, sum.Errors)
	require.Equal(t, 6, sum.Signals)

	decodeEvidence := func(sig Signal) map[string]any {
		t.Helper()
		var evidence map[string]any
		require.NoError(t, json.Unmarshal([]byte(sig.LinkEvidenceJSON), &evidence))
		return evidence
	}
	byMsg := map[string]Signal{}
	signals, err := e.store.ListSignals(e.ctx, profile, "", 20)
	require.NoError(t, err)
	for _, sig := range signals {
		byMsg[sig.MailboxMessageID] = sig
		require.NotContains(t, sig.LinkEvidenceJSON, "@", "stored link evidence must not contain a raw sender address")
		require.NotContains(t, sig.LinkEvidenceJSON, "SECRET_BODY_MARKER")
	}

	domain := byMsg["msg-domain"]
	require.Equal(t, "app-acme", domain.ApplicationID, "deterministic evidence overrides the wrong LLM guess")
	require.Equal(t, LinkMethodSenderDomain, domain.LinkMethod)
	require.GreaterOrEqual(t, domain.LinkConfidence, 0.9)
	domainEvidence := decodeEvidence(domain)
	require.Equal(t, true, domainEvidence["llm_suggestion_overridden"])
	require.Equal(t, true, domainEvidence["sender_domain_match"])
	require.Equal(t, "interview", domain.StageSuggestion)

	spoof := byMsg["msg-spoof"]
	require.Empty(t, spoof.ApplicationID)
	require.Equal(t, LinkMethodNone, spoof.LinkMethod)
	require.Zero(t, spoof.LinkConfidence)
	require.Empty(t, spoof.StageSuggestion)
	require.Equal(t, false, decodeEvidence(spoof)["sender_domain_match"])

	ambiguous := byMsg["msg-ambiguous"]
	require.Empty(t, ambiguous.ApplicationID)
	require.Equal(t, LinkMethodNone, ambiguous.LinkMethod)
	require.Equal(t, true, decodeEvidence(ambiguous)["ambiguous"])

	before := byMsg["msg-before"]
	require.Empty(t, before.ApplicationID)
	beforeEvidence := decodeEvidence(before)
	require.Equal(t, "before", beforeEvidence["timing"])
	require.Equal(t, true, beforeEvidence["llm_suggestion_ignored"])

	threadOne := byMsg["msg-thread-1"]
	require.Equal(t, "app-thread", threadOne.ApplicationID)
	require.Equal(t, LinkMethodSenderDomain, threadOne.LinkMethod)
	threadTwo := byMsg["msg-thread-2"]
	require.Equal(t, "app-thread", threadTwo.ApplicationID, "same thread continues the earlier application link")
	require.Equal(t, LinkMethodThread, threadTwo.LinkMethod)
	require.GreaterOrEqual(t, threadTwo.LinkConfidence, 0.9)

	// The candidate API exposes derived link metadata, never body markers.
	status, err := e.svc.Status(e.ctx, profile)
	require.NoError(t, err)
	rawStatus := mustJSON(t, status)
	require.Contains(t, rawStatus, `"link_method":"thread_continuity"`)
	require.NotContains(t, rawStatus, "SECRET_BODY_MARKER")
	for _, sigView := range status.Signals {
		if sigView.MailboxMessageID == "msg-domain" {
			require.Equal(t, LinkMethodSenderDomain, sigView.LinkMethod)
			require.NotEmpty(t, sigView.LinkEvidence)
			require.NotContains(t, mustJSON(t, sigView.LinkEvidence), "@")
		}
	}
}

func TestEmailInsightWorkerClassifiesAppliesAndConfirmsIdempotently(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-worker"
	e.insertApplication(t, profile, "app-1", "opp-1", "Backend Engineer", "Acme Ltd")
	// A second application to verify the classifier grounds the right one.
	e.insertApplication(t, profile, "app-2", "opp-2", "Data Analyst", "Beta Corp")
	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{IMAPHost: "imap.fastmail.com", Username: "candidate@example.com", Password: "pw", EmailAddress: "candidate@example.com"})
	require.NoError(t, err)
	connID := view.ID

	// Unrelated mail passes metadata gate=false and never fetches a body.
	e.addMessage(t, profile, connID, "msg-news", "news@shop.test", "50% off this weekend", "Sale ends soon", "unrelated body")
	// Relevant interview invite, high confidence and linked -> auto-applied.
	e.addMessage(t, profile, connID, "msg-interview", "Recruiter <jobs@myworkdayjobs.com>", "Interview invitation - Backend Engineer", "Let's schedule your interview", "We would like to invite you to an interview for Backend Engineer on Jan 5 at 9:30. Meeting: https://meet.example.com/abc")
	// Relevant but medium confidence -> suggested for candidate review.
	e.addMessage(t, profile, connID, "msg-screen", "talent@acme.test", "Your application update", "We reviewed your application", "We reviewed your application for Backend Engineer and would like to know more.")
	// Deleted event later supersedes a suggested signal.

	eventTime := time.Date(2027, 1, 5, 9, 30, 0, 0, time.UTC)
	e.classify.outputs = []*Classification{
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.95, ApplicationID: "app-1", Stage: "interview", Employer: "Acme Ltd", Role: "Backend Engineer", MeetingLink: "https://meet.example.com/abc", EventTime: &eventTime, Excerpt: "We would like to invite you to an interview"},
		{Relevant: true, SignalKind: KindScreening, Confidence: 0.72, ApplicationID: "app-1", Stage: "responded", Employer: "Acme Ltd", Role: "Backend Engineer", Excerpt: "We reviewed your application"},
	}

	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Watches)
	require.Equal(t, 0, sum.Errors)
	require.Equal(t, 2, sum.Signals)
	require.Equal(t, 1, sum.AutoApplied)
	require.Equal(t, 2, e.classify.calls, "unrelated mail skips the model")
	require.Equal(t, 2, e.mailbox.getBodyCalls, "unrelated mail skips body fetch")

	signals, err := e.store.ListSignals(e.ctx, profile, "", 10)
	require.NoError(t, err)
	require.Len(t, signals, 2)
	byMsg := map[string]Signal{}
	for _, sig := range signals {
		byMsg[sig.MailboxMessageID] = sig
	}
	interview := byMsg["msg-interview"]
	require.Equal(t, SignalStatusConfirmed, interview.Status)
	require.Equal(t, ConfirmationAuto, interview.ConfirmationSource)
	require.Equal(t, "app-1", interview.ApplicationID)
	require.Equal(t, "opp-1", interview.OpportunityID)
	require.True(t, interview.SenderVerified)
	require.Equal(t, "https://meet.example.com/abc", interview.MeetingLink)
	require.NotNil(t, interview.EventTime)
	require.NotContains(t, mustJSON(t, interview), "We would like to invite you to an interview for Backend Engineer on Jan 5", "full body is not stored")

	app1, err := e.apps.GetByPair(e.ctx, profile, "opp-1")
	require.NoError(t, err)
	require.Equal(t, "interview", app1.SeekerStage, "high-confidence linked update auto-applies once")

	screen := byMsg["msg-screen"]
	require.Equal(t, SignalStatusSuggested, screen.Status)
	require.Equal(t, "app-1", screen.ApplicationID)
	app1, _ = e.apps.GetByPair(e.ctx, profile, "opp-1")
	require.Equal(t, "interview", app1.SeekerStage, "suggested update does not overwrite tracker")

	// Another candidate cannot confirm/ignore the signal.
	_, err = e.svc.ConfirmSignal(e.ctx, "other-profile", screen.ID, "responded")
	require.ErrorIs(t, err, ErrNotFound)
	// Candidate confirms with a corrected stage -> tracker updates.
	confirmed, err := e.svc.ConfirmSignal(e.ctx, profile, screen.ID, "offer")
	require.NoError(t, err)
	require.Equal(t, SignalStatusConfirmed, confirmed.Status)
	require.Equal(t, ConfirmationCandidate, confirmed.ConfirmationSource)
	app1, _ = e.apps.GetByPair(e.ctx, profile, "opp-1")
	require.Equal(t, "offer", app1.SeekerStage)
	// Repeat confirmation is idempotently accepted (same state).
	again, err := e.svc.ConfirmSignal(e.ctx, profile, screen.ID, "")
	require.NoError(t, err)
	require.Equal(t, SignalStatusConfirmed, again.Status)

	// Redelivery of the same events (cursor reset) does not create duplicates
	// or call the model/body fetch again.
	_, err = e.db.ExecContext(e.ctx, `UPDATE email_mailbox_watches SET event_cursor = 0, next_poll_at = $1, lease_until = NULL WHERE candidate_id = $2`, e.now.Add(-time.Minute), profile)
	require.NoError(t, err)
	callsBefore := e.classify.calls
	bodyBefore := e.mailbox.getBodyCalls
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, sum.Signals)
	require.Equal(t, callsBefore, e.classify.calls)
	require.Equal(t, bodyBefore, e.mailbox.getBodyCalls)

	// A deleted mailbox message supersedes a still-suggested signal.
	e.addMessage(t, profile, connID, "msg-reject", "no-reply@lever.co", "Update on your application", "We won't be moving forward", "We regret to inform you...")
	e.classify.outputs = []*Classification{{Relevant: true, SignalKind: KindRejection, Confidence: 0.72, ApplicationID: "app-2", Stage: "rejected", Employer: "Beta Corp", Role: "Data Analyst", Excerpt: "We won't be moving forward"}}
	_, err = e.db.ExecContext(e.ctx, `UPDATE email_mailbox_watches SET next_poll_at = $1, lease_until = NULL WHERE candidate_id = $2`, e.now.Add(-time.Minute), profile)
	require.NoError(t, err)
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Signals)
	signals, _ = e.store.ListSignals(e.ctx, profile, "", 10)
	var rejectID string
	for _, sig := range signals {
		if sig.MailboxMessageID == "msg-reject" {
			rejectID = sig.ID
			require.Equal(t, SignalStatusSuggested, sig.Status)
		}
	}
	require.NotEmpty(t, rejectID)
	seq := int64(len(e.mailbox.events[profile]) + 1)
	e.mailbox.events[profile] = append(e.mailbox.events[profile], &mailboxv1.MailboxEvent{
		Id: "ev-delete", Sequence: seq, Type: mailboxv1.EventType_EVENT_TYPE_MESSAGE_DELETED,
		ConnectionId: connID, ProfileId: profile, MessageId: "msg-reject", OccurredAt: timestamppb.New(e.now),
	})
	_, err = e.db.ExecContext(e.ctx, `UPDATE email_mailbox_watches SET next_poll_at = $1, lease_until = NULL WHERE candidate_id = $2`, e.now.Add(-time.Minute), profile)
	require.NoError(t, err)
	_, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	sig, err := e.store.SignalByID(e.ctx, profile, rejectID)
	require.NoError(t, err)
	require.Equal(t, SignalStatusSuperseded, sig.Status)
}

type outboxRow struct {
	candidateID   string
	applicationID string
	kind          string
	dedupeKey     string
	status        string
	payload       string
}

func outboxRows(t *testing.T, e *testEnv, kind string) []outboxRow {
	t.Helper()
	rows, err := e.db.QueryContext(e.ctx, `
SELECT candidate_id, application_id, kind, dedupe_key, status, payload::text
FROM application_notification_outbox
WHERE kind = $1 ORDER BY created_at, id`, kind)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := []outboxRow{}
	for rows.Next() {
		var r outboxRow
		require.NoError(t, rows.Scan(&r.candidateID, &r.applicationID, &r.kind, &r.dedupeKey, &r.status, &r.payload))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func (e *testEnv) rewindWatch(t *testing.T, candidateID string) {
	t.Helper()
	_, err := e.db.ExecContext(e.ctx, `
UPDATE email_mailbox_watches
SET event_cursor = 0, next_poll_at = $1, lease_until = NULL
WHERE candidate_id = $2`, e.now.Add(-time.Minute), candidateID)
	require.NoError(t, err)
}

func TestEmailInsightInterviewInviteEnqueuesOneDedupedNotice(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-interview-notice"
	e.insertApplication(t, profile, "app-notice", "opp-notice", "Backend Engineer", "Acme Ltd")
	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{
		IMAPHost: "imap.fastmail.com", Username: "candidate@example.com", Password: "pw", EmailAddress: "candidate@example.com",
	})
	require.NoError(t, err)
	eventTime := time.Date(2027, 1, 5, 9, 30, 0, 0, time.UTC)
	e.addMessage(t, profile, view.ID, "msg-invite-1", "Recruiter <jobs@acme.test>",
		"Interview invitation - Backend Engineer", "Let's schedule your interview",
		"SECRET_BODY_MARKER We invite you for an interview. Join https://meet.example.com/abc")
	e.classify.outputs = []*Classification{{
		Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.72,
		ApplicationID: "app-notice", Stage: "interview", Employer: "Acme Ltd", Role: "Backend Engineer",
		EventTime: &eventTime, Location: "Nairobi office", MeetingLink: "https://meet.example.com/abc",
		Excerpt: "SECRET_EXCERPT_MARKER",
	}}
	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Signals)
	rows := outboxRows(t, e, applications.OutboxKindInterviewInvite)
	require.Len(t, rows, 1)
	require.Equal(t, profile, rows[0].candidateID)
	require.Equal(t, "app-notice", rows[0].applicationID)
	require.Equal(t, applications.OutboxStatusPending, rows[0].status)
	require.Contains(t, rows[0].payload, `"signal_id"`)
	require.Contains(t, rows[0].payload, `"application_id"`)
	for _, secret := range []string{"SECRET_BODY_MARKER", "SECRET_EXCERPT_MARKER", "jobs@acme.test", "meet.example.com", "Nairobi office"} {
		require.NotContains(t, rows[0].payload, secret, "outbox payload carries ids only, never mailbox content or links")
	}

	// Replaying the same mailbox event creates no second signal or notice.
	e.rewindWatch(t, profile)
	callsBefore := e.classify.calls
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Signals)
	require.Equal(t, callsBefore, e.classify.calls)
	require.Len(t, outboxRows(t, e, applications.OutboxKindInterviewInvite), 1)

	// A duplicate invitation message in the same thread for the same event
	// time is a separate signal (for review) but does not spam a second notice.
	e.addMessage(t, profile, view.ID, "msg-invite-2", "Recruiter <jobs@acme.test>",
		"Interview invitation - Backend Engineer", "Same interview details",
		"SECRET_BODY_MARKER duplicate invite")
	e.mailbox.messages["msg-invite-2"].ThreadId = "thread-msg-invite-1"
	e.classify.outputs = []*Classification{{
		Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.72,
		ApplicationID: "app-notice", Stage: "interview", Employer: "Acme Ltd", Role: "Backend Engineer",
		EventTime: &eventTime, Location: "Nairobi office", MeetingLink: "https://meet.example.com/abc",
	}}
	e.rewindWatch(t, profile)
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Signals)
	require.Len(t, outboxRows(t, e, applications.OutboxKindInterviewInvite), 1)

	// A reschedule with a new event time is a new event revision and queues
	// exactly one new notice.
	e.addMessage(t, profile, view.ID, "msg-change", "Recruiter <jobs@acme.test>",
		"Interview rescheduled - Backend Engineer", "Your interview moved",
		"SECRET_BODY_MARKER rescheduled invite")
	rescheduled := eventTime.Add(24 * time.Hour)
	e.classify.outputs = []*Classification{{
		Relevant: true, SignalKind: KindInterviewChange, Confidence: 0.72,
		ApplicationID: "app-notice", Stage: "interview", Employer: "Acme Ltd", Role: "Backend Engineer",
		EventTime: &rescheduled, Location: "Nairobi office", MeetingLink: "https://meet.example.com/abc",
	}}
	e.rewindWatch(t, profile)
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Signals)
	require.Len(t, outboxRows(t, e, applications.OutboxKindInterviewInvite), 2)
}

func TestEmailInsightInterviewNoticeSkipsUnlinkedTerminalAndIgnoredSignals(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-notice-filters"
	e.insertApplication(t, profile, "app-active", "opp-active", "Backend Engineer", "Acme Ltd")
	e.insertApplication(t, profile, "app-terminal", "opp-terminal", "Data Analyst", "Beta Corp")
	_, err := e.db.ExecContext(e.ctx, `UPDATE applications SET status = 'rejected' WHERE application_id = 'app-terminal'`)
	require.NoError(t, err)
	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{
		IMAPHost: "imap.fastmail.com", Username: "candidate@example.com", Password: "pw", EmailAddress: "candidate@example.com",
	})
	require.NoError(t, err)
	eventTime := time.Date(2027, 1, 5, 9, 30, 0, 0, time.UTC)
	e.addMessage(t, profile, view.ID, "msg-unlinked", "jobs@unknown.test", "Interview invitation", "Let's talk", "body")
	e.addMessage(t, profile, view.ID, "msg-terminal", "jobs@beta.test", "Interview invitation - Data Analyst", "Let's talk", "body")
	e.addMessage(t, profile, view.ID, "msg-offer", "jobs@acme.test", "Offer - Backend Engineer", "Offer", "body")
	e.addMessage(t, profile, view.ID, "msg-ignored", "jobs@acme.test", "Interview invitation - Backend Engineer", "Let's talk", "body")
	e.classify.outputs = []*Classification{
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.9, ApplicationID: "", Stage: "interview", Employer: "Unknown", EventTime: &eventTime},
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.9, ApplicationID: "app-terminal", Stage: "interview", Employer: "Beta Corp", EventTime: &eventTime},
		{Relevant: true, SignalKind: KindOffer, Confidence: 0.9, ApplicationID: "app-active", Stage: "offer", Employer: "Acme Ltd"},
		{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.72, ApplicationID: "app-active", Stage: "interview", Employer: "Acme Ltd", Role: "Backend Engineer", EventTime: &eventTime},
	}
	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 4, sum.Signals)
	require.Len(t, outboxRows(t, e, applications.OutboxKindInterviewInvite), 1,
		"only the linked, active interview signal queues a notice")

	ignoredID := signalIDForMessage(t, e, profile, "msg-ignored")
	_, err = e.svc.IgnoreSignal(e.ctx, profile, ignoredID)
	require.NoError(t, err)
	e.rewindWatch(t, profile)
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Signals)
	require.Len(t, outboxRows(t, e, applications.OutboxKindInterviewInvite), 1,
		"a candidate-ignored signal never queues another notice on replay")
}

func TestEmailInsightWorkerFailureRetriesWithoutAdvancingCursor(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-retry"
	e.insertApplication(t, profile, "app-1", "opp-1", "Engineer", "Acme")
	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{IMAPHost: "imap.fastmail.com", Username: "x@example.com", Password: "pw", EmailAddress: "x@example.com"})
	require.NoError(t, err)
	e.addMessage(t, profile, view.ID, "msg-1", "jobs@acme.test", "Interview invitation", "Schedule", "Interview invite body")
	e.classify.errs = []error{errors.New("model unavailable")}
	e.classify.outputs = []*Classification{{Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.7, ApplicationID: "app-1", Stage: "interview"}}

	_, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	// Cursor stays at the prior value, lease is released and backoff is set.
	watches, err := e.store.WatchesForCandidate(e.ctx, profile)
	require.NoError(t, err)
	require.Len(t, watches, 1)
	require.Equal(t, int64(0), watches[0].EventCursor)
	require.Equal(t, "worker_failed", watches[0].LastErrorCode)
	require.True(t, watches[0].NextPollAt.After(e.now))

	// Nothing to process before the backoff expires.
	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, sum.Watches)

	// After backoff, the same event retries and succeeds exactly once.
	watches, _ = e.store.WatchesForCandidate(e.ctx, profile)
	e.now = watches[0].NextPollAt.Add(time.Second)
	sum, err = e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Signals)
	signals, err := e.store.ListSignals(e.ctx, profile, "", 10)
	require.NoError(t, err)
	require.Len(t, signals, 1)
}

func (e *testEnv) insertSuggestedSignal(t *testing.T, profile, id, appID, oppID, connectionID, messageID, kind, stageSuggestion string) *Signal {
	t.Helper()
	sig := &Signal{
		ID: id, CandidateID: profile, ConnectionID: connectionID, MailboxMessageID: messageID,
		ThreadID: "thread-" + messageID, ApplicationID: appID, OpportunityID: oppID,
		SignalKind: kind, Confidence: 0.72, StageSuggestion: stageSuggestion,
		Employer: "Acme Ltd", Role: "Backend Engineer", Sender: "secret-sender@acme.test",
		SenderDomain: "acme.test", SenderVerified: true, Excerpt: "SECRET_EXCERPT_MARKER",
		DataJSON: `{"classifier":"email-signal-v1"}`, Status: SignalStatusSuggested,
		ReceivedAt: e.now.Add(-time.Minute), CreatedAt: e.now, UpdatedAt: e.now,
	}
	inserted, err := e.store.InsertSignal(e.ctx, sig)
	require.NoError(t, err)
	require.True(t, inserted)
	var (
		outcome   applications.Outcome
		eventType applications.OutcomeEventType
		hasLedger bool
	)
	switch kind {
	case KindInterviewInvite, KindInterviewChange:
		outcome, eventType, hasLedger = applications.OutcomeInterview, applications.OutcomeEventInterview, true
	case KindOffer:
		outcome, eventType, hasLedger = applications.OutcomeOffer, applications.OutcomeEventOffer, true
	case KindRejection:
		outcome, eventType, hasLedger = applications.OutcomeNotSelected, applications.OutcomeEventOutcome, true
	}
	if appID != "" && oppID != "" && hasLedger {
		_, err := e.outcomes.Record(e.ctx, applications.OutcomeEventInput{
			CandidateID: profile, ApplicationID: appID, EventType: eventType, Outcome: outcome,
			Verification: applications.VerificationEmailDetected, Source: applications.SourceExternal,
			Actor: applications.ActorSystem, OccurredAt: sig.ReceivedAt,
			DedupeKey: "email_signal:" + connectionID + ":" + messageID + ":detected",
			Data:      map[string]any{"kind": sig.SignalKind, "confidence": sig.Confidence, "signal_id": sig.ID, "application_id": appID},
		})
		require.NoError(t, err)
	}
	return sig
}

func TestEmailInsightConfirmAndCorrectPromptsRecordLedgerCorrectionsIdempotently(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-confirm-correct"
	e.insertApplication(t, profile, "app-confirm", "opp-confirm", "Backend Engineer", "Acme Ltd")
	e.insertApplication(t, profile, "app-correct", "opp-correct", "Data Analyst", "Beta Corp")
	e.insertApplication(t, profile, "app-other", "opp-other", "Ops Lead", "Gamma Co")

	confirmSig := e.insertSuggestedSignal(t, profile, "sig-confirm", "app-confirm", "opp-confirm", "conn-1", "msg-confirm", KindInterviewInvite, "interview")
	correctSig := e.insertSuggestedSignal(t, profile, "sig-correct", "app-correct", "opp-correct", "conn-1", "msg-correct", KindOffer, "offer")

	// One-tap confirm: accepts the detected outcome as email_confirmed and sets
	// the tracker stage. Repeating it records nothing new.
	confirmed, err := e.svc.ConfirmSignal(e.ctx, profile, confirmSig.ID, "")
	require.NoError(t, err)
	require.Equal(t, SignalStatusConfirmed, confirmed.Status)
	require.Equal(t, ConfirmationCandidate, confirmed.ConfirmationSource)
	app, err := e.apps.GetByPair(e.ctx, profile, "opp-confirm")
	require.NoError(t, err)
	require.Equal(t, string(applications.SeekerInterview), app.SeekerStage)
	state, err := e.outcomes.GetState(e.ctx, "app-confirm")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationEmailConfirmed, state.Verification)
	count, err := e.outcomes.CountEvents(e.ctx, "app-confirm")
	require.NoError(t, err)
	require.Equal(t, 2, count, "detected plus confirmed")
	again, err := e.svc.ConfirmSignal(e.ctx, profile, confirmSig.ID, "")
	require.NoError(t, err)
	require.Equal(t, SignalStatusConfirmed, again.Status)
	count, err = e.outcomes.CountEvents(e.ctx, "app-confirm")
	require.NoError(t, err)
	require.Equal(t, 2, count, "repeat confirm is idempotent")

	// Correcting a detected outcome chooses a valid tracker stage, marks the
	// signal corrected, updates the tracker stage and records a correction
	// event at candidate_reported level (not email_confirmed).
	corrected, err := e.svc.CorrectSignal(e.ctx, profile, correctSig.ID, "rejected")
	require.NoError(t, err)
	require.Equal(t, SignalStatusCorrected, corrected.Status)
	require.Equal(t, ConfirmationCandidateCorrection, corrected.ConfirmationSource)
	app, err = e.apps.GetByPair(e.ctx, profile, "opp-correct")
	require.NoError(t, err)
	require.Equal(t, string(applications.SeekerNotSelected), app.SeekerStage)
	state, err = e.outcomes.GetState(e.ctx, "app-correct")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeNotSelected, state.CurrentOutcome)
	require.Equal(t, applications.VerificationCandidateReported, state.Verification)
	count, err = e.outcomes.CountEvents(e.ctx, "app-correct")
	require.NoError(t, err)
	require.Equal(t, 2, count, "detected offer plus correction")

	events, err := e.outcomes.ListEventsByApplication(e.ctx, profile, "app-correct", 20)
	require.NoError(t, err)
	foundCorrection := false
	for _, ev := range events {
		if ev.EventType == string(applications.OutcomeEventCorrection) {
			foundCorrection = true
			require.Equal(t, string(applications.OutcomeNotSelected), ev.Outcome)
			require.Equal(t, string(applications.VerificationCandidateReported), ev.Verification)
			require.Equal(t, string(applications.ActorUser), ev.Actor)
			raw := string(ev.Data)
			require.Contains(t, raw, `"signal_id"`)
			require.Contains(t, raw, `"sig-correct"`)
			require.Contains(t, raw, `"corrected_stage"`)
			require.Contains(t, raw, `"not_selected"`)
			require.NotContains(t, raw, "secret-sender@acme.test")
			require.NotContains(t, raw, "SECRET_EXCERPT_MARKER")
		}
	}
	require.True(t, foundCorrection, "correction must be recorded in the outcome ledger")

	// Repeating the same correction is idempotent and adds no duplicate event.
	again, err = e.svc.CorrectSignal(e.ctx, profile, correctSig.ID, "rejected")
	require.NoError(t, err)
	require.Equal(t, SignalStatusCorrected, again.Status)
	count, err = e.outcomes.CountEvents(e.ctx, "app-correct")
	require.NoError(t, err)
	require.Equal(t, 2, count, "repeat correction is idempotent")

	// A second, different correction is a new ledger event and moves the
	// projection to the newly chosen stage.
	_, err = e.svc.CorrectSignal(e.ctx, profile, correctSig.ID, "interview")
	require.NoError(t, err)
	app, _ = e.apps.GetByPair(e.ctx, profile, "opp-correct")
	require.Equal(t, string(applications.SeekerInterview), app.SeekerStage)
	state, _ = e.outcomes.GetState(e.ctx, "app-correct")
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationCandidateReported, state.Verification)
	count, _ = e.outcomes.CountEvents(e.ctx, "app-correct")
	require.Equal(t, 3, count)

	// Another candidate cannot confirm or correct this signal, and the owner's
	// signal state is unchanged.
	_, err = e.svc.ConfirmSignal(e.ctx, "other-profile", confirmSig.ID, "")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = e.svc.CorrectSignal(e.ctx, "other-profile", correctSig.ID, "hired")
	require.ErrorIs(t, err, ErrNotFound)
	still, err := e.store.SignalByID(e.ctx, profile, correctSig.ID)
	require.NoError(t, err)
	require.Equal(t, SignalStatusCorrected, still.Status)

	// Unlinked or missing signals cannot be corrected into a fabricated ledger
	// outcome, and invalid stages are rejected. Confirm after correction is a
	// conflict rather than a duplicate confirmation.
	unlinked := e.insertSuggestedSignal(t, profile, "sig-unlinked", "", "", "conn-1", "msg-unlinked", KindOffer, "offer")
	eventsBefore, err := e.outcomes.ListEventsByCandidate(e.ctx, profile, 100)
	require.NoError(t, err)
	_, err = e.svc.CorrectSignal(e.ctx, profile, unlinked.ID, "offer")
	require.ErrorIs(t, err, ErrInvalid)
	eventsAfter, err := e.outcomes.ListEventsByCandidate(e.ctx, profile, 100)
	require.NoError(t, err)
	require.Len(t, eventsAfter, len(eventsBefore), "unlinked signal correction must not write a ledger event")
	unlinkedAfter, err := e.store.SignalByID(e.ctx, profile, unlinked.ID)
	require.NoError(t, err)
	require.Equal(t, SignalStatusSuggested, unlinkedAfter.Status)
	_, err = e.svc.CorrectSignal(e.ctx, profile, "sig-missing", "offer")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = e.svc.CorrectSignal(e.ctx, profile, correctSig.ID, "not-a-stage")
	require.ErrorIs(t, err, ErrInvalid)
	_, err = e.svc.ConfirmSignal(e.ctx, profile, correctSig.ID, "")
	require.ErrorIs(t, err, ErrConflict)

	// The ledger stores only derived metadata: never raw mailbox content,
	// sender addresses, excerpts or tokens.
	allEvents, err := e.outcomes.ListEventsByCandidate(e.ctx, profile, 100)
	require.NoError(t, err)
	for _, ev := range allEvents {
		raw := string(ev.Data)
		require.NotContains(t, raw, "secret-sender@acme.test")
		require.NotContains(t, raw, "SECRET_EXCERPT_MARKER")
		require.NotContains(t, raw, "SECRET_BODY_MARKER")
	}
}

func TestEmailInsightCorrectionDoesNotOverrideStrongerATSEvidence(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-ats-preserve"
	e.insertApplication(t, profile, "app-ats", "opp-ats", "Nurse", "Afya")
	// An authenticated ATS milestone already set the application to interview.
	_, err := e.outcomes.Record(e.ctx, applications.OutcomeEventInput{
		CandidateID: profile, ApplicationID: "app-ats",
		EventType: applications.OutcomeEventEmployer, Outcome: applications.OutcomeInterview,
		Verification: applications.VerificationATSReported, Source: applications.SourceStawiHire,
		Actor: applications.ActorSystem, OccurredAt: e.now.Add(-2 * time.Hour),
		DedupeKey: "ats:interview:app-ats",
	})
	require.NoError(t, err)

	// A later email signal is corrected by the seeker to a different stage.
	sig := &Signal{
		ID: "sig-ats", CandidateID: profile, ConnectionID: "conn-ats", MailboxMessageID: "msg-ats",
		ApplicationID: "app-ats", OpportunityID: "opp-ats", SignalKind: KindOffer,
		Confidence: 0.75, StageSuggestion: "offer", Employer: "Afya", Role: "Nurse",
		Sender: "secret-sender@afya.test", Excerpt: "SECRET_EXCERPT_MARKER",
		Status: SignalStatusSuggested, ReceivedAt: e.now.Add(-time.Minute),
		CreatedAt: e.now, UpdatedAt: e.now,
	}
	inserted, err := e.store.InsertSignal(e.ctx, sig)
	require.NoError(t, err)
	require.True(t, inserted)

	corrected, err := e.svc.CorrectSignal(e.ctx, profile, sig.ID, "not_selected")
	require.NoError(t, err)
	require.Equal(t, SignalStatusCorrected, corrected.Status)

	// The seeker's tracker stage reflects their explicit correction...
	app, err := e.apps.GetByPair(e.ctx, profile, "opp-ats")
	require.NoError(t, err)
	require.Equal(t, string(applications.SeekerNotSelected), app.SeekerStage)

	// ...and the ledger keeps the correction as history, but the stronger
	// ats_reported projection is not overwritten by weaker candidate evidence.
	state, err := e.outcomes.GetState(e.ctx, "app-ats")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationATSReported, state.Verification)
	require.Equal(t, string(applications.SourceStawiHire), state.Source)

	events, err := e.outcomes.ListEventsByApplication(e.ctx, profile, "app-ats", 20)
	require.NoError(t, err)
	require.Len(t, events, 2)
	var sawCorrection bool
	for _, ev := range events {
		if ev.EventType == string(applications.OutcomeEventCorrection) {
			sawCorrection = true
			require.Equal(t, string(applications.OutcomeNotSelected), ev.Outcome)
			require.Equal(t, string(applications.VerificationCandidateReported), ev.Verification)
		}
	}
	require.True(t, sawCorrection, "correction remains in ledger history even when ATS evidence is stronger")

	// Repeating the same correction is idempotent.
	_, err = e.svc.CorrectSignal(e.ctx, profile, sig.ID, "not_selected")
	require.NoError(t, err)
	count, err := e.outcomes.CountEvents(e.ctx, "app-ats")
	require.NoError(t, err)
	require.Equal(t, 2, count)
}

func TestEmailInsightPromptsRemainOffUntilEnabled(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-prompts-off"
	e.insertApplication(t, profile, "app-prompt", "opp-prompt", "Backend Engineer", "Acme Ltd")
	view, err := e.svc.ConnectImap(e.ctx, profile, ConnectImapInput{
		IMAPHost: "imap.fastmail.com", Username: "candidate@example.com", Password: "pw", EmailAddress: "candidate@example.com",
	})
	require.NoError(t, err)
	e.addMessage(t, profile, view.ID, "msg-prompt", "jobs@acme.test", "Interview invitation - Backend Engineer", "Let's schedule your interview", "Interview invite body")
	e.classify.outputs = []*Classification{{
		Relevant: true, SignalKind: KindInterviewInvite, Confidence: 0.72,
		ApplicationID: "app-prompt", Stage: "interview", Employer: "Acme Ltd",
	}}
	sender := &recordingPromptSender{}
	e.worker.Prompts = sender
	// PromptsEnabled stays false by default: WhatsApp delivery waits for P1-09.
	require.False(t, e.worker.PromptsEnabled)

	sum, err := e.worker.RunOnce(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Signals)
	require.Empty(t, sender.prompts, "WhatsApp prompt delivery must stay off until enabled")
	signals, err := e.store.ListSignals(e.ctx, profile, "", 10)
	require.NoError(t, err)
	require.Len(t, signals, 1)
	require.Equal(t, SignalStatusSuggested, signals[0].Status)
}

type recordingPromptSender struct {
	prompts []SignalPrompt
}

func (r *recordingPromptSender) SendSignalPrompt(_ context.Context, prompt SignalPrompt) error {
	r.prompts = append(r.prompts, prompt)
	return nil
}

func TestEmailInsightCorrectSignalHandlerOwnershipAndValidation(t *testing.T) {
	e := newTestEnv(t)
	profile := "profile-correct-api"
	e.insertApplication(t, profile, "app-api", "opp-api", "Backend Engineer", "Acme Ltd")
	sig := e.insertSuggestedSignal(t, profile, "sig-api", "app-api", "opp-api", "conn-api", "msg-api", KindInterviewInvite, "interview")

	mux := http.NewServeMux()
	Routes{Seeker: httpmw.NewCandidateAuth(nil)}.Register(mux, e.svc)
	do := func(method, path, candidate, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if candidate != "" {
			req.Header.Set("X-Candidate-ID", candidate)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Ownership: another candidate cannot correct the signal.
	rec := do(http.MethodPost, "/me/email/signals/"+sig.ID+"/correct", "other-profile", `{"stage":"offer"}`)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	still, err := e.store.SignalByID(e.ctx, profile, sig.ID)
	require.NoError(t, err)
	require.Equal(t, SignalStatusSuggested, still.Status)

	// Invalid and missing stages are rejected.
	rec = do(http.MethodPost, "/me/email/signals/"+sig.ID+"/correct", profile, `{"stage":"nonsense"}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = do(http.MethodPost, "/me/email/signals/"+sig.ID+"/correct", profile, `{}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	// Owner correction succeeds and response exposes no raw mailbox body/token.
	rec = do(http.MethodPost, "/me/email/signals/"+sig.ID+"/correct", profile, `{"stage":"offer"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"status":"corrected"`)
	require.NotContains(t, rec.Body.String(), "SECRET_BODY_MARKER")
	require.NotContains(t, rec.Body.String(), "secret-token")
	app, err := e.apps.GetByPair(e.ctx, profile, "opp-api")
	require.NoError(t, err)
	require.Equal(t, string(applications.SeekerOffer), app.SeekerStage)

	// Replay does not duplicate ledger events.
	countBefore, err := e.outcomes.CountEvents(e.ctx, "app-api")
	require.NoError(t, err)
	rec = do(http.MethodPost, "/me/email/signals/"+sig.ID+"/correct", profile, `{"stage":"offer"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	countAfter, err := e.outcomes.CountEvents(e.ctx, "app-api")
	require.NoError(t, err)
	require.Equal(t, countBefore, countAfter)

	// Wrong method and missing signal are rejected safely.
	rec = do(http.MethodGet, "/me/email/signals/"+sig.ID+"/correct", profile, "")
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	rec = do(http.MethodPost, "/me/email/signals/sig-missing/correct", profile, `{"stage":"offer"}`)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestEmailInsightHandlersEndToEnd(t *testing.T) {
	e := newTestEnv(t)
	mux := http.NewServeMux()
	Routes{Seeker: httpmw.NewCandidateAuth(nil)}.Register(mux, e.svc)

	// Unconfigured service returns a structured 200 with configured=false.
	unconfigured := &Service{Store: e.store}
	h := httpmw.NewCandidateAuth(nil)(EmailStatusHandler(unconfigured))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me/email", nil)
	req.Header.Set("X-Candidate-ID", "profile-api")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"configured":false`)

	// Missing auth is refused.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/me/email", nil)
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// Connect IMAP over HTTP; response never echoes the app password.
	body := `{"imap_host":"imap.fastmail.com","username":"a@example.com","password":"secret-app-password","email_address":"a@example.com"}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/me/email/connect/imap", strings.NewReader(body))
	req.Header.Set("X-Candidate-ID", "profile-api")
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "secret-app-password")

	// GET status lists it without any secret.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/me/email", nil)
	req.Header.Set("X-Candidate-ID", "profile-api")
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"configured":true`)
	require.Contains(t, rec.Body.String(), "imap.fastmail.com")
	require.NotContains(t, rec.Body.String(), "secret-app-password")
	require.NotContains(t, rec.Body.String(), "password")

	// Provider verification failure maps to a safe 422 without echoing secrets.
	e.mailbox.failUpdate = errors.New("smtp login failed")
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/me/email/connections/"+fakeConnectionID(e)+"/credentials", strings.NewReader(`{"password":"bad-secret"}`))
	req.Header.Set("X-Candidate-ID", "profile-api")
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "bad-secret")
}
