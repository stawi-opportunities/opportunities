package emailinsight

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"google.golang.org/protobuf/types/known/timestamppb"

	mailboxv1 "github.com/antinvestor/service-mailbox/apps/default/gen/mailbox/v1"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

const (
	defaultConsumer     = "stawi-cv"
	defaultPurpose      = "Detect application updates and interview invitations from your email"
	defaultBackfillDays = 90
	maxBackfillDays     = 365
)

var (
	ErrNotConfigured = errors.New("email connection is not available")
	ErrInvalid       = errors.New("invalid email settings")
	ErrConflict      = errors.New("email item cannot be changed")
	ErrProvider      = errors.New("could not sign in to your mail server; check the server details and app password")
)

var readOnlyScopes = []string{
	"mailbox.connections.read",
	"mailbox.messages.read",
	"mailbox.events.consume",
}

// Service owns Stawi CV's mailbox connection UI operations and account
// export/erase contract. It never handles provider tokens or passwords itself;
// everything goes through the shared Mailbox Service.
type Service struct {
	Store               *Store
	Mailbox             MailboxClient
	Applications        *applications.Store
	Outcomes            *applications.OutcomeStore
	OAuthProviders      []string
	PublicSiteURL       string
	DefaultBackfillDays int
	MaxBackfillDays     int
	Now                 func() time.Time
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) maxBackfill() int {
	if s != nil && s.MaxBackfillDays > 0 {
		return s.MaxBackfillDays
	}
	return maxBackfillDays
}

func (s *Service) defaultBackfill() int {
	if s != nil && s.DefaultBackfillDays > 0 {
		return s.DefaultBackfillDays
	}
	return defaultBackfillDays
}

func (s *Service) configured() bool { return s != nil && s.Mailbox != nil }

// ConnectionView is the safe connection shape exposed to the browser: no
// tokens or passwords, only host/port/TLS/username metadata the mailbox
// service returns for the owner.
type ConnectionView struct {
	ID                 string            `json:"id"`
	Provider           string            `json:"provider"`
	Address            string            `json:"address"`
	Status             string            `json:"status"`
	ProviderScopes     []string          `json:"provider_scopes"`
	BackfillWindowDays int               `json:"backfill_window_days"`
	LastSyncAt         *time.Time        `json:"last_sync_at,omitempty"`
	LastErrorCode      string            `json:"last_error_code,omitempty"`
	Verified           bool              `json:"verified"`
	CreatedAt          *time.Time        `json:"created_at,omitempty"`
	UpdatedAt          *time.Time        `json:"updated_at,omitempty"`
	IMAP               *ImapSettingsView `json:"imap,omitempty"`
	Grants             []GrantView       `json:"grants"`
}

type ImapSettingsView struct {
	IMAPHost       string `json:"imap_host"`
	IMAPPort       int    `json:"imap_port"`
	IMAPTLSMode    string `json:"imap_tls_mode"`
	Username       string `json:"username"`
	SMTPHost       string `json:"smtp_host,omitempty"`
	SMTPPort       int    `json:"smtp_port,omitempty"`
	SMTPTLSMode    string `json:"smtp_tls_mode,omitempty"`
	SMTPUsername   string `json:"smtp_username,omitempty"`
	SMTPConfigured bool   `json:"smtp_configured"`
}

type GrantView struct {
	ID           string     `json:"id"`
	ConnectionID string     `json:"connection_id"`
	Consumer     string     `json:"consumer"`
	Purpose      string     `json:"purpose"`
	Scopes       []string   `json:"scopes"`
	Status       string     `json:"status"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
}

type SignalView struct {
	ID                 string         `json:"id"`
	ConnectionID       string         `json:"connection_id"`
	MailboxMessageID   string         `json:"mailbox_message_id"`
	ThreadID           string         `json:"thread_id,omitempty"`
	ApplicationID      string         `json:"application_id,omitempty"`
	OpportunityID      string         `json:"opportunity_id,omitempty"`
	SignalKind         string         `json:"signal_kind"`
	Confidence         float64        `json:"confidence"`
	StageSuggestion    string         `json:"stage_suggestion,omitempty"`
	Employer           string         `json:"employer,omitempty"`
	Role               string         `json:"role,omitempty"`
	Deadline           *time.Time     `json:"deadline,omitempty"`
	EventTime          *time.Time     `json:"event_time,omitempty"`
	Location           string         `json:"location,omitempty"`
	MeetingLink        string         `json:"meeting_link,omitempty"`
	Sender             string         `json:"sender,omitempty"`
	SenderDomain       string         `json:"sender_domain,omitempty"`
	SenderVerified     bool           `json:"sender_verified"`
	LinkMethod         string         `json:"link_method,omitempty"`
	LinkConfidence     float64        `json:"link_confidence,omitempty"`
	LinkEvidence       map[string]any `json:"link_evidence,omitempty"`
	Excerpt            string         `json:"excerpt,omitempty"`
	Status             string         `json:"status"`
	ConfirmationSource string         `json:"confirmation_source,omitempty"`
	ReceivedAt         time.Time      `json:"received_at"`
	ConfirmedAt        *time.Time     `json:"confirmed_at,omitempty"`
	Fields             map[string]any `json:"fields,omitempty"`
}

// StatusView is GET /me/email.
type StatusView struct {
	Configured     bool             `json:"configured"`
	Consumer       string           `json:"consumer"`
	OAuthProviders []string         `json:"oauth_providers"`
	Connections    []ConnectionView `json:"connections"`
	Signals        []SignalView     `json:"signals"`
	SuggestedCount int              `json:"suggested_count"`
	ReadOnlyNotice string           `json:"read_only_notice"`
	PrivacyNotice  string           `json:"privacy_notice"`
}

type ConnectImapInput struct {
	IMAPHost           string
	IMAPPort           int
	IMAPTLSMode        string
	Username           string
	Password           string
	EmailAddress       string
	SMTPHost           string
	SMTPPort           int
	SMTPTLSMode        string
	SMTPUsername       string
	SMTPPassword       string
	BackfillWindowDays int
}

type UpdateImapInput struct {
	IMAPHost     string
	IMAPPort     int
	IMAPTLSMode  string
	Username     string
	Password     string
	EmailAddress string
	SMTPHost     string
	SMTPPort     int
	SMTPTLSMode  string
	SMTPUsername string
	SMTPPassword string
}

type StatusUpdateResult struct {
	Connection *ConnectionView `json:"connection"`
}

// AccountExport is the safe mailbox metadata included in the seeker's data
// export. It contains no tokens, passwords or message bodies.
type AccountExport struct {
	Connections []ConnectionView `json:"connections"`
	Grants      []GrantView      `json:"grants"`
}

func providerName(p mailboxv1.Provider) string {
	switch p {
	case mailboxv1.Provider_PROVIDER_GMAIL:
		return "gmail"
	case mailboxv1.Provider_PROVIDER_MICROSOFT:
		return "microsoft"
	case mailboxv1.Provider_PROVIDER_IMAP:
		return "imap"
	case mailboxv1.Provider_PROVIDER_FORWARDING:
		return "forwarding"
	default:
		return "unknown"
	}
}

func providerEnum(name string) (mailboxv1.Provider, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "gmail":
		return mailboxv1.Provider_PROVIDER_GMAIL, true
	case "microsoft", "outlook":
		return mailboxv1.Provider_PROVIDER_MICROSOFT, true
	case "imap":
		return mailboxv1.Provider_PROVIDER_IMAP, true
	default:
		return mailboxv1.Provider_PROVIDER_UNSPECIFIED, false
	}
}

func connectionStatusName(status mailboxv1.ConnectionStatus) string {
	switch status {
	case mailboxv1.ConnectionStatus_CONNECTION_STATUS_PENDING:
		return "pending"
	case mailboxv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE:
		return "active"
	case mailboxv1.ConnectionStatus_CONNECTION_STATUS_PAUSED:
		return "paused"
	case mailboxv1.ConnectionStatus_CONNECTION_STATUS_ERROR:
		return "error"
	case mailboxv1.ConnectionStatus_CONNECTION_STATUS_REVOKED:
		return "revoked"
	default:
		return "unknown"
	}
}

func grantStatusName(status mailboxv1.GrantStatus) string {
	switch status {
	case mailboxv1.GrantStatus_GRANT_STATUS_ACTIVE:
		return "active"
	case mailboxv1.GrantStatus_GRANT_STATUS_REVOKED:
		return "revoked"
	case mailboxv1.GrantStatus_GRANT_STATUS_EXPIRED:
		return "expired"
	default:
		return "unknown"
	}
}

func watchStatusForConnection(status mailboxv1.ConnectionStatus) string {
	switch status {
	case mailboxv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE:
		return WatchStatusActive
	case mailboxv1.ConnectionStatus_CONNECTION_STATUS_PAUSED, mailboxv1.ConnectionStatus_CONNECTION_STATUS_ERROR:
		return WatchStatusPaused
	default:
		return WatchStatusDisconnected
	}
}

func timeFromProto(ts *timestamppb.Timestamp) *time.Time {
	if ts == nil {
		return nil
	}
	t := ts.AsTime().UTC()
	return &t
}

func connectionView(conn *mailboxv1.MailboxConnection, grants []GrantView) ConnectionView {
	out := ConnectionView{
		ID:                 conn.GetId(),
		Provider:           providerName(conn.GetProvider()),
		Address:            conn.GetAddress(),
		Status:             connectionStatusName(conn.GetStatus()),
		ProviderScopes:     append([]string{}, conn.GetProviderScopes()...),
		BackfillWindowDays: int(conn.GetBackfillWindowDays()),
		LastSyncAt:         timeFromProto(conn.GetLastSyncAt()),
		LastErrorCode:      conn.GetLastErrorCode(),
		Verified:           conn.GetVerified(),
		CreatedAt:          timeFromProto(conn.GetCreatedAt()),
		UpdatedAt:          timeFromProto(conn.GetUpdatedAt()),
		Grants:             grants,
	}
	if out.ProviderScopes == nil {
		out.ProviderScopes = []string{}
	}
	if out.Grants == nil {
		out.Grants = []GrantView{}
	}
	if imap := conn.GetImap(); imap != nil {
		out.IMAP = &ImapSettingsView{
			IMAPHost: imap.GetImapHost(), IMAPPort: int(imap.GetImapPort()), IMAPTLSMode: imap.GetImapTlsMode(),
			Username: imap.GetUsername(), SMTPHost: imap.GetSmtpHost(), SMTPPort: int(imap.GetSmtpPort()),
			SMTPTLSMode: imap.GetSmtpTlsMode(), SMTPUsername: imap.GetSmtpUsername(),
			SMTPConfigured: imap.GetSmtpConfigured(),
		}
	}
	return out
}

func grantView(g *mailboxv1.MailboxGrant) GrantView {
	scopes := append([]string{}, g.GetScopes()...)
	if scopes == nil {
		scopes = []string{}
	}
	return GrantView{
		ID: g.GetId(), ConnectionID: g.GetConnectionId(), Consumer: g.GetConsumer(),
		Purpose: g.GetPurpose(), Scopes: scopes, Status: grantStatusName(g.GetStatus()),
		CreatedAt: timeFromProto(g.GetCreatedAt()), RevokedAt: timeFromProto(g.GetRevokedAt()),
	}
}

func signalView(sig Signal) SignalView {
	fields := map[string]any{}
	if strings.TrimSpace(sig.DataJSON) != "" {
		_ = json.Unmarshal([]byte(sig.DataJSON), &fields)
	}
	linkEvidence := map[string]any{}
	if strings.TrimSpace(sig.LinkEvidenceJSON) != "" {
		_ = json.Unmarshal([]byte(sig.LinkEvidenceJSON), &linkEvidence)
	}
	return SignalView{
		ID: sig.ID, ConnectionID: sig.ConnectionID, MailboxMessageID: sig.MailboxMessageID,
		ThreadID: sig.ThreadID, ApplicationID: sig.ApplicationID, OpportunityID: sig.OpportunityID,
		SignalKind: sig.SignalKind, Confidence: sig.Confidence, StageSuggestion: sig.StageSuggestion,
		Employer: sig.Employer, Role: sig.Role, Deadline: sig.Deadline, EventTime: sig.EventTime,
		Location: sig.Location, MeetingLink: sig.MeetingLink, Sender: sig.Sender,
		SenderDomain: sig.SenderDomain, SenderVerified: sig.SenderVerified,
		LinkMethod: sig.LinkMethod, LinkConfidence: sig.LinkConfidence, LinkEvidence: linkEvidence,
		Excerpt: sig.Excerpt,
		Status:  sig.Status, ConfirmationSource: sig.ConfirmationSource, ReceivedAt: sig.ReceivedAt,
		ConfirmedAt: sig.ConfirmedAt, Fields: fields,
	}
}

func mapMailboxError(err error) error {
	if err == nil {
		return nil
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument:
		return fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	case connect.CodeNotFound:
		return ErrNotFound
	case connect.CodeFailedPrecondition, connect.CodeAlreadyExists:
		return fmt.Errorf("%w: %s", ErrConflict, err.Error())
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
		return ErrProvider
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		return ErrNotConfigured
	default:
		return fmt.Errorf("%w: %v", ErrProvider, err)
	}
}

func (s *Service) requireMailbox() error {
	if !s.configured() {
		return ErrNotConfigured
	}
	return nil
}

func (s *Service) upsertWatch(ctx context.Context, profileID string, conn *mailboxv1.MailboxConnection, now time.Time) error {
	if s.Store == nil || conn == nil {
		return nil
	}
	w := &MailboxWatch{
		ID:           xid.New().String(),
		CandidateID:  profileID,
		ConnectionID: conn.GetId(),
		Provider:     providerName(conn.GetProvider()),
		Address:      conn.GetAddress(),
		Status:       watchStatusForConnection(conn.GetStatus()),
		NextPollAt:   now,
		CreatedAt:    now,
	}
	if err := s.Store.UpsertWatch(ctx, w); err != nil {
		return err
	}
	return nil
}

// Status returns the candidate's connected mailboxes, grants and recent
// derived application signals, reconciling local worker watches with what the
// Mailbox Service reports.
func (s *Service) Status(ctx context.Context, profileID string) (*StatusView, error) {
	out := &StatusView{
		Configured:     s.configured(),
		Consumer:       defaultConsumer,
		OAuthProviders: s.oauthProviders(),
		Connections:    []ConnectionView{},
		Signals:        []SignalView{},
		ReadOnlyNotice: "Stawi CV only reads mail you allow to detect application updates. It never sends or replies from your mailbox.",
		PrivacyNotice:  "Your mailbox is private to you. Stawi Hire (employers) never gets access to your inbox or connected email. You can pause or disconnect at any time, and disconnecting wipes Stawi CV's stored mailbox credentials.",
	}
	if out.OAuthProviders == nil {
		out.OAuthProviders = []string{}
	}
	if s.Store != nil {
		signals, err := s.Store.ListSignals(ctx, profileID, "", 50)
		if err != nil {
			return nil, err
		}
		for _, sig := range signals {
			out.Signals = append(out.Signals, signalView(sig))
			if sig.Status == SignalStatusSuggested {
				out.SuggestedCount++
			}
		}
	}
	if !s.configured() {
		return out, nil
	}
	connsResp, err := s.Mailbox.ListConnections(ctx, &mailboxv1.ListConnectionsRequest{ProfileId: profileID})
	if err != nil {
		return nil, mapMailboxError(err)
	}
	grantsResp, err := s.Mailbox.ListGrants(ctx, &mailboxv1.ListGrantsRequest{ProfileId: profileID})
	if err != nil {
		return nil, mapMailboxError(err)
	}
	grantsByConn := map[string][]GrantView{}
	for _, g := range grantsResp.GetGrants() {
		gv := grantView(g)
		grantsByConn[gv.ConnectionID] = append(grantsByConn[gv.ConnectionID], gv)
	}
	now := s.now()
	active := map[string]struct{}{}
	for _, conn := range connsResp.GetConnections() {
		active[conn.GetId()] = struct{}{}
		if err := s.upsertWatch(ctx, profileID, conn, now); err != nil {
			util.Log(ctx).WithError(err).WithField("connection_id", conn.GetId()).Warn("email-insight: sync watch failed")
		}
		out.Connections = append(out.Connections, connectionView(conn, grantsByConn[conn.GetId()]))
	}
	// Stop polling local watches whose connection is gone from the mailbox
	// service (erased, or disconnected elsewhere).
	if watches, err := s.Store.WatchesForCandidate(ctx, profileID); err == nil {
		for _, w := range watches {
			if _, ok := active[w.ConnectionID]; !ok && w.Status != WatchStatusDisconnected {
				_ = s.Store.SetWatchStatus(ctx, profileID, w.ConnectionID, WatchStatusDisconnected, now)
			}
		}
	}
	return out, nil
}

func (s *Service) oauthProviders() []string {
	out := make([]string, 0, len(s.OAuthProviders))
	for _, raw := range s.OAuthProviders {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "gmail" || p == "microsoft" || p == "outlook" {
			if p == "outlook" {
				p = "microsoft"
			}
			if !containsString(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// ConnectImap verifies and stores app-password mailbox credentials through
// the Mailbox Service, then starts polling its event stream locally.
func (s *Service) ConnectImap(ctx context.Context, profileID string, in ConnectImapInput) (*ConnectionView, error) {
	if err := s.requireMailbox(); err != nil {
		return nil, err
	}
	backfill := in.BackfillWindowDays
	if backfill == 0 {
		backfill = s.defaultBackfill()
	}
	if backfill < 1 || backfill > s.maxBackfill() {
		return nil, fmt.Errorf("%w: backfill window must be between 1 and %d days", ErrInvalid, s.maxBackfill())
	}
	resp, err := s.Mailbox.ConnectImap(ctx, &mailboxv1.ConnectImapRequest{
		ProfileId:          profileID,
		Consumer:           defaultConsumer,
		Purpose:            defaultPurpose,
		Scopes:             readOnlyScopes,
		ImapHost:           strings.TrimSpace(in.IMAPHost),
		ImapPort:           int32(in.IMAPPort),
		ImapTlsMode:        strings.TrimSpace(in.IMAPTLSMode),
		Username:           strings.TrimSpace(in.Username),
		Password:           in.Password,
		EmailAddress:       strings.TrimSpace(in.EmailAddress),
		SmtpHost:           strings.TrimSpace(in.SMTPHost),
		SmtpPort:           int32(in.SMTPPort),
		SmtpTlsMode:        strings.TrimSpace(in.SMTPTLSMode),
		SmtpUsername:       strings.TrimSpace(in.SMTPUsername),
		SmtpPassword:       in.SMTPPassword,
		BackfillWindowDays: int32(backfill),
	})
	if err != nil {
		util.Log(ctx).WithError(err).WithField("profile_id", profileID).Warn("email-insight: connect imap failed")
		return nil, mapMailboxError(err)
	}
	conn := resp.GetConnection()
	if conn == nil || conn.GetProfileId() != profileID {
		return nil, ErrProvider
	}
	now := s.now()
	if err := s.upsertWatch(ctx, profileID, conn, now); err != nil {
		return nil, err
	}
	grants := []GrantView{}
	if g := resp.GetGrant(); g != nil && g.GetConnectionId() == conn.GetId() {
		grants = append(grants, grantView(g))
	}
	view := connectionView(conn, grants)
	return &view, nil
}

// StartOAuth returns the Mailbox Service authorization URL for a configured
// OAuth provider. The candidate finishes consent in the browser; Stawi CV
// never sees provider tokens.
func (s *Service) StartOAuth(ctx context.Context, profileID, providerName string) (string, string, *time.Time, error) {
	if err := s.requireMailbox(); err != nil {
		return "", "", nil, err
	}
	providerName = strings.ToLower(strings.TrimSpace(providerName))
	if providerName == "outlook" {
		providerName = "microsoft"
	}
	if !containsString(s.oauthProviders(), providerName) {
		return "", "", nil, fmt.Errorf("%w: %s sign-in is not configured on this deployment yet; use an email app password instead", ErrInvalid, providerName)
	}
	prov, ok := providerEnum(providerName)
	if !ok {
		return "", "", nil, fmt.Errorf("%w: unsupported provider", ErrInvalid)
	}
	returnURL := strings.TrimRight(strings.TrimSpace(s.PublicSiteURL), "/") + "/?email=connected#settings"
	resp, err := s.Mailbox.StartConnection(ctx, &mailboxv1.StartConnectionRequest{
		Provider:           prov,
		ReturnUrl:          returnURL,
		Consumer:           defaultConsumer,
		Purpose:            defaultPurpose,
		Scopes:             readOnlyScopes,
		BackfillWindowDays: int32(s.defaultBackfill()),
		ProfileId:          profileID,
	})
	if err != nil {
		util.Log(ctx).WithError(err).WithField("profile_id", profileID).WithField("provider", providerName).Warn("email-insight: start oauth failed")
		return "", "", nil, mapMailboxError(err)
	}
	if strings.TrimSpace(resp.GetAuthorizationUrl()) == "" {
		return "", "", nil, fmt.Errorf("%w: provider did not return an authorization URL", ErrProvider)
	}
	return resp.GetAuthorizationUrl(), resp.GetState(), timeFromProto(resp.GetExpiresAt()), nil
}

// ownedConnection enforces candidate ownership for connection-specific calls:
// the Mailbox Service token can reach all connections Stawi CV holds a grant
// for, so the consumer must check profile_id itself.
func (s *Service) ownedConnection(ctx context.Context, profileID, connectionID string) (*mailboxv1.MailboxConnection, error) {
	connectionID = strings.TrimSpace(connectionID)
	if connectionID == "" {
		return nil, fmt.Errorf("%w: connection_id is required", ErrInvalid)
	}
	resp, err := s.Mailbox.GetConnection(ctx, &mailboxv1.GetConnectionRequest{ConnectionId: connectionID})
	if err != nil {
		return nil, mapMailboxError(err)
	}
	conn := resp.GetConnection()
	if conn == nil || conn.GetProfileId() != profileID {
		return nil, ErrNotFound
	}
	return conn, nil
}

func (s *Service) updateOwnedWatch(ctx context.Context, profileID string, conn *mailboxv1.MailboxConnection, now time.Time) error {
	if s.Store == nil || conn == nil {
		return nil
	}
	return s.Store.SetWatchStatus(ctx, profileID, conn.GetId(), watchStatusForConnection(conn.GetStatus()), now)
}

// RotateImapCredentials updates server settings/password for an owned IMAP connection.
func (s *Service) RotateImapCredentials(ctx context.Context, profileID, connectionID string, in UpdateImapInput) (*ConnectionView, error) {
	if err := s.requireMailbox(); err != nil {
		return nil, err
	}
	if _, err := s.ownedConnection(ctx, profileID, connectionID); err != nil {
		return nil, err
	}
	resp, err := s.Mailbox.UpdateImapCredentials(ctx, &mailboxv1.UpdateImapCredentialsRequest{
		ConnectionId: connectionID,
		ImapHost:     strings.TrimSpace(in.IMAPHost),
		ImapPort:     int32(in.IMAPPort),
		ImapTlsMode:  strings.TrimSpace(in.IMAPTLSMode),
		Username:     strings.TrimSpace(in.Username),
		Password:     in.Password,
		EmailAddress: strings.TrimSpace(in.EmailAddress),
		SmtpHost:     strings.TrimSpace(in.SMTPHost),
		SmtpPort:     int32(in.SMTPPort),
		SmtpTlsMode:  strings.TrimSpace(in.SMTPTLSMode),
		SmtpUsername: strings.TrimSpace(in.SMTPUsername),
		SmtpPassword: in.SMTPPassword,
	})
	if err != nil {
		util.Log(ctx).WithError(err).WithField("profile_id", profileID).WithField("connection_id", connectionID).Warn("email-insight: update imap credentials failed")
		return nil, mapMailboxError(err)
	}
	conn := resp.GetConnection()
	if conn == nil || conn.GetProfileId() != profileID {
		return nil, ErrProvider
	}
	now := s.now()
	if err := s.upsertWatch(ctx, profileID, conn, now); err != nil {
		return nil, err
	}
	view := connectionView(conn, nil)
	return &view, nil
}

func (s *Service) Pause(ctx context.Context, profileID, connectionID string) (*ConnectionView, error) {
	if err := s.requireMailbox(); err != nil {
		return nil, err
	}
	if _, err := s.ownedConnection(ctx, profileID, connectionID); err != nil {
		return nil, err
	}
	resp, err := s.Mailbox.PauseConnection(ctx, &mailboxv1.PauseConnectionRequest{ConnectionId: connectionID})
	if err != nil {
		return nil, mapMailboxError(err)
	}
	conn := resp.GetConnection()
	if conn == nil || conn.GetProfileId() != profileID {
		return nil, ErrNotFound
	}
	now := s.now()
	_ = s.updateOwnedWatch(ctx, profileID, conn, now)
	view := connectionView(conn, nil)
	return &view, nil
}

func (s *Service) Resume(ctx context.Context, profileID, connectionID string) (*ConnectionView, error) {
	if err := s.requireMailbox(); err != nil {
		return nil, err
	}
	if _, err := s.ownedConnection(ctx, profileID, connectionID); err != nil {
		return nil, err
	}
	resp, err := s.Mailbox.ResumeConnection(ctx, &mailboxv1.ResumeConnectionRequest{ConnectionId: connectionID})
	if err != nil {
		return nil, mapMailboxError(err)
	}
	conn := resp.GetConnection()
	if conn == nil || conn.GetProfileId() != profileID {
		return nil, ErrNotFound
	}
	now := s.now()
	_ = s.updateOwnedWatch(ctx, profileID, conn, now)
	view := connectionView(conn, nil)
	return &view, nil
}

func (s *Service) Disconnect(ctx context.Context, profileID, connectionID string) (*ConnectionView, error) {
	if err := s.requireMailbox(); err != nil {
		return nil, err
	}
	if _, err := s.ownedConnection(ctx, profileID, connectionID); err != nil {
		return nil, err
	}
	resp, err := s.Mailbox.DisconnectConnection(ctx, &mailboxv1.DisconnectConnectionRequest{ConnectionId: connectionID})
	if err != nil {
		return nil, mapMailboxError(err)
	}
	conn := resp.GetConnection()
	if conn == nil || conn.GetProfileId() != profileID {
		return nil, ErrNotFound
	}
	now := s.now()
	if s.Store != nil {
		_ = s.Store.SetWatchStatus(ctx, profileID, connectionID, WatchStatusDisconnected, now)
	}
	view := connectionView(conn, nil)
	return &view, nil
}

// RevokeGrant revokes Stawi CV's own consumer grant on an owned connection.
func (s *Service) RevokeGrant(ctx context.Context, profileID, grantID string) error {
	if err := s.requireMailbox(); err != nil {
		return err
	}
	grantID = strings.TrimSpace(grantID)
	if grantID == "" {
		return fmt.Errorf("%w: grant_id is required", ErrInvalid)
	}
	grants, err := s.Mailbox.ListGrants(ctx, &mailboxv1.ListGrantsRequest{ProfileId: profileID})
	if err != nil {
		return mapMailboxError(err)
	}
	var target *mailboxv1.MailboxGrant
	for _, g := range grants.GetGrants() {
		if g.GetId() == grantID {
			target = g
			break
		}
	}
	if target == nil {
		return ErrNotFound
	}
	if _, err := s.ownedConnection(ctx, profileID, target.GetConnectionId()); err != nil {
		return err
	}
	if _, err := s.Mailbox.RevokeGrant(ctx, &mailboxv1.RevokeGrantRequest{GrantId: grantID}); err != nil {
		return mapMailboxError(err)
	}
	if s.Store != nil {
		_ = s.Store.SetWatchStatus(ctx, profileID, target.GetConnectionId(), WatchStatusPaused, s.now())
	}
	return nil
}

// signalSuggestedStage returns the candidate-visible tracker stage suggested
// by a signal, if the classifier produced one.
func signalSuggestedStage(sig *Signal) (applications.SeekerStage, bool) {
	if sig == nil {
		return "", false
	}
	raw := strings.TrimSpace(sig.StageSuggestion)
	if raw == "" {
		raw = stageForKind(sig.SignalKind)
	}
	if raw == "" {
		return "", false
	}
	return applications.CanonicalSeekerStage(raw)
}

// ConfirmSignal accepts a suggested email signal and applies its stage to the
// linked application tracker when present. Passing a stage that differs from
// the detected suggestion is a correction, not new email evidence: it records
// a candidate_reported correction event and marks the signal handled.
func (s *Service) ConfirmSignal(ctx context.Context, profileID, signalID, stageOverride string) (*SignalView, error) {
	if s.Store == nil {
		return nil, fmt.Errorf("%w: email signals unavailable", ErrNotConfigured)
	}
	sig, err := s.Store.SignalByID(ctx, profileID, strings.TrimSpace(signalID))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	switch sig.Status {
	case SignalStatusIgnored:
		return nil, fmt.Errorf("%w: this email update was ignored", ErrConflict)
	case SignalStatusSuperseded:
		return nil, fmt.Errorf("%w: this email update was superseded", ErrConflict)
	case SignalStatusCorrected:
		return nil, fmt.Errorf("%w: this email update was already corrected", ErrConflict)
	}
	var explicitStage applications.SeekerStage
	if strings.TrimSpace(stageOverride) != "" {
		canonical, ok := applications.CanonicalSeekerStage(stageOverride)
		if !ok {
			return nil, fmt.Errorf("%w: unknown application stage", ErrInvalid)
		}
		explicitStage = canonical
	}
	suggestedStage, hasSuggestion := signalSuggestedStage(sig)
	stageText := suggestedStage
	if explicitStage != "" {
		stageText = explicitStage
	}
	// An explicit stage that differs from the detected suggestion is the
	// seeker correcting the classifier, so the ledger records candidate
	// evidence rather than claiming email_confirmed for the corrected outcome.
	isCorrection := explicitStage != "" && (!hasSuggestion || explicitStage != suggestedStage)
	wasSuggested := sig.Status == SignalStatusSuggested
	var app *CandidateApplication
	if wasSuggested && sig.ApplicationID != "" && stageText != "" && s.Applications != nil {
		var appErr error
		app, appErr = s.Store.ApplicationForCandidate(ctx, profileID, sig.ApplicationID)
		if appErr != nil {
			if errors.Is(appErr, ErrNotFound) {
				return nil, fmt.Errorf("%w: linked application no longer exists", ErrNotFound)
			}
			return nil, appErr
		}
		if stageText.Valid() {
			if _, setErr := s.Applications.SetSeekerStage(ctx, profileID, app.OpportunityID, applications.StageUpdate{Stage: &stageText}); setErr != nil {
				if !errors.Is(setErr, applications.ErrNotFound) {
					return nil, setErr
				}
			}
		}
	}
	updated, err := s.Store.SetSignalStatus(ctx, profileID, sig.ID, SignalStatusConfirmed, ConfirmationCandidate, s.now())
	if err != nil {
		if errors.Is(err, ErrAlreadyRecorded) {
			return nil, fmt.Errorf("%w: this email update was already handled", ErrConflict)
		}
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if s.Outcomes != nil && updated.ApplicationID != "" && (wasSuggested || updated.ConfirmationSource == ConfirmationAuto) {
		if app == nil {
			var appErr error
			app, appErr = s.Store.ApplicationForCandidate(ctx, profileID, updated.ApplicationID)
			if appErr != nil {
				if !errors.Is(appErr, ErrNotFound) {
					util.Log(ctx).WithError(appErr).WithField("signal_id", updated.ID).
						Warn("email-insight: load linked application for outcome failed")
				}
			}
		}
		if app != nil {
			if wasSuggested && isCorrection {
				if recErr := recordSignalCorrection(ctx, s.Outcomes, updated, app, stageText, s.now()); recErr != nil {
					util.Log(ctx).WithError(recErr).WithField("signal_id", updated.ID).
						Warn("email-insight: record corrected outcome evidence failed")
				}
			} else {
				override := ""
				if wasSuggested && explicitStage != "" {
					override = string(explicitStage)
				}
				if recErr := recordSignalOutcome(ctx, s.Outcomes, updated, app, override,
					applications.VerificationEmailConfirmed, s.now()); recErr != nil {
					util.Log(ctx).WithError(recErr).WithField("signal_id", updated.ID).
						Warn("email-insight: record confirmed outcome evidence failed")
				}
			}
		}
	}
	view := signalView(*updated)
	return &view, nil
}

// CorrectSignal records the seeker's correction of a detected email outcome:
// it sets the real tracker stage, marks the signal corrected so it stops
// prompting, and writes a candidate_reported correction event to the outcome
// ledger. A repeat correction is idempotent.
func (s *Service) CorrectSignal(ctx context.Context, profileID, signalID, stage string) (*SignalView, error) {
	if s.Store == nil {
		return nil, fmt.Errorf("%w: email signals unavailable", ErrNotConfigured)
	}
	sig, err := s.Store.SignalByID(ctx, profileID, strings.TrimSpace(signalID))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	switch sig.Status {
	case SignalStatusIgnored:
		return nil, fmt.Errorf("%w: this email update was ignored", ErrConflict)
	case SignalStatusSuperseded:
		return nil, fmt.Errorf("%w: this email update was superseded", ErrConflict)
	}
	canonical, ok := applications.CanonicalSeekerStage(stage)
	if !ok {
		return nil, fmt.Errorf("%w: unknown application stage", ErrInvalid)
	}
	if strings.TrimSpace(sig.ApplicationID) == "" {
		return nil, fmt.Errorf("%w: this email update is not linked to a tracked application", ErrInvalid)
	}
	app, err := s.Store.ApplicationForCandidate(ctx, profileID, sig.ApplicationID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: linked application no longer exists", ErrNotFound)
		}
		return nil, err
	}
	updated, err := s.Store.CorrectSignalStatus(ctx, profileID, sig.ID, ConfirmationCandidateCorrection, s.now())
	if err != nil {
		if errors.Is(err, ErrAlreadyRecorded) {
			return nil, fmt.Errorf("%w: this email update was already handled", ErrConflict)
		}
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if s.Applications != nil {
		if _, setErr := s.Applications.SetSeekerStage(ctx, profileID, app.OpportunityID, applications.StageUpdate{Stage: &canonical}); setErr != nil {
			if !errors.Is(setErr, applications.ErrNotFound) {
				return nil, setErr
			}
		}
	}
	if s.Outcomes != nil {
		if recErr := recordSignalCorrection(ctx, s.Outcomes, updated, app, canonical, s.now()); recErr != nil {
			return nil, recErr
		}
	}
	view := signalView(*updated)
	return &view, nil
}

// IgnoreSignal marks a suggested email signal as not relevant.
func (s *Service) IgnoreSignal(ctx context.Context, profileID, signalID string) (*SignalView, error) {
	if s.Store == nil {
		return nil, fmt.Errorf("%w: email signals unavailable", ErrNotConfigured)
	}
	updated, err := s.Store.SetSignalStatus(ctx, profileID, strings.TrimSpace(signalID), SignalStatusIgnored, ConfirmationCandidate, s.now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		if errors.Is(err, ErrAlreadyRecorded) {
			return nil, fmt.Errorf("%w: this email update was already handled", ErrConflict)
		}
		return nil, err
	}
	view := signalView(*updated)
	return &view, nil
}

// ExportForAccount returns mailbox connection/grant metadata for the seeker's
// data export (never tokens or message bodies).
func (s *Service) ExportForAccount(ctx context.Context, profileID string) (*AccountExport, error) {
	if !s.configured() {
		return nil, nil
	}
	resp, err := s.Mailbox.ExportProfileData(ctx, &mailboxv1.ExportProfileDataRequest{ProfileId: profileID})
	if err != nil {
		return nil, mapMailboxError(err)
	}
	out := &AccountExport{Connections: []ConnectionView{}, Grants: []GrantView{}}
	grantsByConn := map[string][]GrantView{}
	for _, g := range resp.GetGrants() {
		gv := grantView(g)
		out.Grants = append(out.Grants, gv)
		grantsByConn[gv.ConnectionID] = append(grantsByConn[gv.ConnectionID], gv)
	}
	for _, conn := range resp.GetConnections() {
		out.Connections = append(out.Connections, connectionView(conn, grantsByConn[conn.GetId()]))
	}
	return out, nil
}

// DeleteProfileData erases the candidate's mailbox connections, grants,
// cached messages/drafts and events in the shared Mailbox Service.
func (s *Service) DeleteProfileData(ctx context.Context, profileID string) (int64, error) {
	if !s.configured() {
		return 0, nil
	}
	resp, err := s.Mailbox.DeleteProfileData(ctx, &mailboxv1.DeleteProfileDataRequest{ProfileId: profileID})
	if err != nil {
		return 0, mapMailboxError(err)
	}
	return int64(resp.GetConnections()), nil
}
