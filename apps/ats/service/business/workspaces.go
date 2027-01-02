package business

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// PartitionProvisioner creates and removes workspace tenancy partitions.
type PartitionProvisioner interface {
	// CreateWorkspacePartition creates the workspace's own partition, a
	// child of the Stawi CV Hire container, and returns (tenantID, partitionID).
	CreateWorkspacePartition(ctx context.Context, workspaceID, name, ownerProfileID string) (tenantID, partitionID string, err error)
	// RemoveWorkspacePartition removes a workspace partition this service
	// created that never became a workspace (an orphan).
	RemoveWorkspacePartition(ctx context.Context, partitionID string) error
}

// EmailVerifier reads the caller's verified contacts.
type EmailVerifier interface {
	VerifiedContacts(ctx context.Context, profileID string) (VerifiedContacts, error)
}

// VerifiedContacts are a person's proven addresses: lower-cased emails and
// phone numbers (the sign-in contact, or contacts reported verified).
type VerifiedContacts struct {
	Emails []string
	Phones []string
}

// Workspace limits.
const (
	WorkspaceCreateLimit     = 3 // per owner per day
	WorkspaceOwnedLimit      = 10
	DefaultWorkspaceDailyCap = 200 // across all employers
	// workspaceReservationTTL: a create still provisioning after this was
	// abandoned (its process died) and frees its name.
	workspaceReservationTTL = 10 * time.Minute
	InviteLimit             = 20 // per workspace per day
	InviterDailyLimit       = 40 // per inviting person per day, across workspaces
	InviteTTL               = 7 * 24 * time.Hour
	minWorkspaceName        = 2
	maxWorkspaceName        = 100
)

// NormalizeWorkspaceName trims and collapses spaces; nameKey is its
// case-folded form, unique per owner. The name is shown to candidates and
// in invitation emails, so it must be a plain company name: no markup
// characters, no links, no control characters.
func NormalizeWorkspaceName(name string) (display, key string, err error) {
	display = strings.Join(strings.Fields(name), " ")
	n := len([]rune(display))
	if n < minWorkspaceName || n > maxWorkspaceName {
		return "", "", fmt.Errorf("%w: company name must be %d-%d characters", models.ErrInvalid, minWorkspaceName, maxWorkspaceName)
	}
	if strings.IndexFunc(display, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`<>"'&`+"`", r)
	}) >= 0 {
		return "", "", fmt.Errorf("%w: company name must be plain text (no < > \" ' & or `)", models.ErrInvalid)
	}
	if looksLikeLink(display) {
		return "", "", fmt.Errorf("%w: company name must not be a web or email address", models.ErrInvalid)
	}
	return display, strings.ToLower(display), nil
}

// looksLikeLink reports a URL, a domain or an email address in a name
// (mail clients turn those into links).
func looksLikeLink(s string) bool {
	l := strings.ToLower(s)
	if strings.Contains(l, "://") || strings.Contains(l, "www.") || strings.Contains(l, "@") {
		return true
	}
	for _, f := range strings.FieldsFunc(l, func(r rune) bool { return unicode.IsSpace(r) || r == '/' || r == ',' }) {
		i := strings.LastIndexByte(f, '.')
		if i <= 0 || i == len(f)-1 {
			continue
		}
		tld := f[i+1:]
		if len(tld) >= 2 && strings.IndexFunc(tld, func(r rune) bool { return r < 'a' || r > 'z' }) < 0 {
			return true // label.tld
		}
	}
	return false
}

// CreateWorkspace creates a company workspace, with its own tenancy
// partition, owned by the caller. The same name again returns the
// caller's existing workspace (created false).
//
// The limits are checked and the workspace reserved in one locked
// transaction before tenancy is called, so parallel creates cannot pass a
// limit together; a partition created for a reservation that then fails
// is removed again.
func (s *Service) CreateWorkspace(ctx context.Context, name string) (*models.Workspace, bool, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, false, err
	}
	display, key, err := NormalizeWorkspaceName(name)
	if err != nil {
		return nil, false, err
	}
	capDay := s.WorkspaceDailyCap
	if capDay <= 0 {
		capDay = DefaultWorkspaceDailyCap
	}
	return s.createWorkspace(ctx, profileID, &models.Workspace{
		Name: display, NameKey: key, OwnerProfileID: profileID, Kind: models.WorkspaceKindCompany,
	}, capDay)
}

// PersonalWorkspace returns the caller's personal workspace, the one their
// free job posts and applicants live in, creating it (with its own
// tenancy partition, exactly as a company workspace is made) the first
// time. created is true when it was made now.
func (s *Service) PersonalWorkspace(ctx context.Context) (*models.Workspace, bool, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, false, err
	}
	capDay := s.PostLimits.GlobalPerDay
	if capDay <= 0 {
		capDay = DefaultPostsGlobalDaily
	}
	for attempt := 0; ; attempt++ {
		ws, created, err := s.createWorkspace(ctx, profileID, &models.Workspace{
			Name: models.PersonalWorkspaceName, NameKey: models.PersonalWorkspaceKey,
			OwnerProfileID: profileID, Kind: models.WorkspaceKindPersonal,
		}, capDay)
		// A parallel first post of the same poster is creating it: wait for
		// that one rather than fail (a double tap on Post).
		if !errors.Is(err, models.ErrConflict) || attempt == personalWorkspaceWaits {
			return ws, created, err
		}
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-time.After(personalWorkspaceWait):
		}
	}
}

// A parallel create of the same personal workspace is waited for up to
// personalWorkspaceWaits × personalWorkspaceWait (tenancy takes seconds).
const (
	personalWorkspaceWaits = 20
	personalWorkspaceWait  = 500 * time.Millisecond
)

// FindPersonalWorkspace is the caller's personal workspace, or nil when
// they have not posted yet.
func (s *Service) FindPersonalWorkspace(ctx context.Context, profileID string) (*models.Workspace, error) {
	return s.Workspaces.GetByOwnerName(ctx, profileID, models.PersonalWorkspaceKey)
}

// createWorkspace creates ws (Name, NameKey, OwnerProfileID and Kind set),
// with its own tenancy partition, owned by its owner. The same name again
// returns the owner's existing workspace (created false). capDay is the
// site-wide daily cap for ws's kind.
//
// The limits are checked and the workspace reserved in one locked
// transaction before tenancy is called, so parallel creates cannot pass a
// limit together; a partition created for a reservation that then fails
// is removed again.
func (s *Service) createWorkspace(ctx context.Context, profileID string, ws *models.Workspace, capDay int64) (*models.Workspace, bool, error) {
	display, key := ws.Name, ws.NameKey
	if s.Partitions == nil {
		return nil, false, fmt.Errorf("%w: workspace provisioning not configured", models.ErrUnavailable)
	}
	if existing, err := s.Workspaces.GetByOwnerName(ctx, profileID, key); err != nil || existing != nil {
		return existing, false, err
	}
	// A workspace is a tenancy partition: only a person with a verified
	// email may create one, so throwaway accounts cannot use up the daily
	// cap.
	if s.Emails == nil {
		return nil, false, fmt.Errorf("%w: email check not configured", models.ErrUnavailable)
	}
	verified, err := s.Emails.VerifiedContacts(ctx, profileID)
	if err != nil {
		return nil, false, err
	}
	// A verified email or phone (a phone-code sign-in) both prove a real
	// person; invites still need the invited email (AcceptInvite).
	if len(verified.Emails) == 0 && len(verified.Phones) == 0 {
		return nil, false, fmt.Errorf("%w: verify your email address or phone number first", models.ErrForbidden)
	}
	contactAt := time.Now().UTC()
	ws.ContactVerifiedAt = &contactAt
	perOwner := orDefault(s.WorkspacePerOwnerDaily, WorkspaceCreateLimit)
	existing, err := s.Workspaces.ReserveWorkspace(ctx, ws, repository.CreateLimits{
		PerOwnerPerDay: perOwner, OwnedMax: orDefault(s.WorkspaceOwnedMax, WorkspaceOwnedLimit),
		GlobalPerDay: capDay, StaleAfter: workspaceReservationTTL,
	}, time.Now().UTC())
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		return existing, false, nil
	}
	tenantID, partitionID, err := s.Partitions.CreateWorkspacePartition(ctx, ws.ID, display, profileID)
	if err != nil {
		s.dropReservation(ctx, ws.ID)
		return nil, false, err
	}
	ws.DataTenantID, ws.DataPartitionID = tenantID, partitionID
	// Recorded at once: if this process dies before activation, the
	// sweeper finds the partition and removes it.
	if err := s.Workspaces.RecordPartition(ctx, ws); err != nil {
		util.Log(ctx).WithError(err).WithField("workspace_id", ws.ID).Warn("ats: reservation partition not recorded")
	}
	if ws.Kind == models.WorkspaceKindCompany && s.Companies != nil {
		profileID, profileErr := s.provisionCompanyProfile(ctx, ws, CompanyProfileInput{Name: display})
		if profileErr != nil {
			if rerr := s.Partitions.RemoveWorkspacePartition(ctx, partitionID); rerr != nil {
				util.Log(ctx).WithError(rerr).WithField("partition_id", partitionID).WithField("workspace_id", ws.ID).
					Error("ats: orphan workspace partition not removed")
			}
			s.dropReservation(ctx, ws.ID)
			return nil, false, profileErr
		}
		ws.CompanyProfileID = profileID
	}
	owner := &models.WorkspaceMember{ProfileID: profileID, Role: models.RoleOwner}
	if err := s.Workspaces.ActivateWorkspace(ctx, ws, owner); err != nil {
		if rerr := s.Partitions.RemoveWorkspacePartition(ctx, partitionID); rerr != nil {
			util.Log(ctx).WithError(rerr).WithField("partition_id", partitionID).WithField("workspace_id", ws.ID).
				Error("ats: orphan workspace partition not removed")
		}
		s.dropReservation(ctx, ws.ID)
		return nil, false, err
	}
	return ws, true, nil
}

// SweepAbandonedWorkspaces removes what an abandoned create left behind (a
// create whose process died between the reservation and its activation):
// the workspace partition, when it was recorded, then the reservation.
// It returns how many reservations it cleared.
func (s *Service) SweepAbandonedWorkspaces(ctx context.Context) (int, error) {
	stale, err := s.Workspaces.StaleReservations(ctx, time.Now().UTC().Add(-workspaceReservationTTL), 50)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, ws := range stale {
		if ws.DataPartitionID != "" && s.Partitions != nil {
			if err := s.Partitions.RemoveWorkspacePartition(ctx, ws.DataPartitionID); err != nil {
				util.Log(ctx).WithError(err).WithField("workspace_id", ws.ID).WithField("partition_id", ws.DataPartitionID).
					Warn("ats: abandoned workspace partition not removed; retried next sweep")
				continue
			}
		}
		if err := s.Workspaces.DropReservation(ctx, ws.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (s *Service) dropReservation(ctx context.Context, workspaceID string) {
	if err := s.Workspaces.DropReservation(ctx, workspaceID); err != nil {
		util.Log(ctx).WithError(err).WithField("workspace_id", workspaceID).
			Warn("ats: workspace reservation not dropped; it expires on its own")
	}
}

// ListMyWorkspaces is the caller's workspaces with their role in each.
func (s *Service) ListMyWorkspaces(ctx context.Context) ([]repository.WorkspaceRole, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, err
	}
	return s.Workspaces.ListForProfile(ctx, profileID)
}

// ResolveWorkspace returns the workspace and the caller's role in it, or
// ErrForbidden when the caller is not a member (or it does not exist).
func (s *Service) ResolveWorkspace(ctx context.Context, workspaceID string) (*models.Workspace, string, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, "", fmt.Errorf("%w: X-Workspace-Id required", models.ErrForbidden)
	}
	m, ws, err := s.Workspaces.Membership(ctx, workspaceID, profileID)
	if err != nil {
		return nil, "", err
	}
	if m == nil || ws == nil {
		return nil, "", fmt.Errorf("%w: not a member of this workspace", models.ErrForbidden)
	}
	return ws, m.Role, nil
}

// currentWorkspace is the workspace the request is bound to (the
// workspace interceptor bound its partition): the one owning the scope.
func (s *Service) currentWorkspaceID(ctx context.Context) (string, error) {
	id := WorkspaceIDFromContext(ctx)
	if id == "" {
		return "", fmt.Errorf("%w: no workspace bound", models.ErrForbidden)
	}
	return id, nil
}

func (s *Service) ListMembers(ctx context.Context) ([]*models.WorkspaceMember, error) {
	id, err := s.currentWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}
	return s.Workspaces.Members(ctx, id)
}

// InviteResult is a created invite and its one-time accept link.
type InviteResult struct {
	Invite *models.WorkspaceInvite
	URL    string
}

// InviteMember invites email to the bound workspace with role and emails
// the accept link (the link is also returned to the inviter, once).
func (s *Service) InviteMember(ctx context.Context, email, role string) (*InviteResult, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	wsID, err := s.currentWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(email))
	if err != nil || addr.Name != "" || len(addr.Address) > 254 {
		return nil, fmt.Errorf("%w: a valid email address is required", models.ErrInvalid)
	}
	// Owners are made, not invited: an invite (a bearer link) can grant at
	// most recruiter; an existing owner promotes a member afterwards.
	if role != models.RoleRecruiter && role != models.RoleInterviewer {
		return nil, fmt.Errorf("%w: invite as recruiter or interviewer; make a member an owner from the team list", models.ErrInvalid)
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return nil, err
	}
	inv := &models.WorkspaceInvite{
		WorkspaceID: wsID, Email: strings.ToLower(addr.Address), Role: role, TokenHash: hash,
		Status: models.InvitePending, ExpiresAt: time.Now().UTC().Add(InviteTTL), InvitedBy: sc.ProfileID,
	}
	inv.ID = util.IDString()
	url := InviteURL(s.SiteBaseURL, token)
	// The invite and its email intent are stored together: an invite never
	// exists without its email, nor the email without its invite.
	msg, err := s.Notify.WorkspaceInviteMessage(inv, WorkspaceNameFromContext(ctx), url)
	if err != nil {
		return nil, fmt.Errorf("ats: invite email: %w", err)
	}
	if err := s.Workspaces.CreateInvite(ctx, inv, msg, repository.InviteLimits{
		PerWorkspaceDay: InviteLimit, PerInviterDay: InviterDailyLimit,
	}, time.Now().UTC()); err != nil {
		return nil, err
	}
	return &InviteResult{Invite: inv, URL: url}, nil
}

// InviteURL is the accept page for token.
func InviteURL(siteBaseURL, token string) string {
	return strings.TrimRight(siteBaseURL, "/") + "/ats/invite?token=" + token
}

// errInviteInvalid is the one answer for an unknown, used, revoked or
// expired link and for a link sent to someone else.
var errInviteInvalid = fmt.Errorf("%w: invite is not valid", models.ErrNotFound)

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), s) {
			return true
		}
	}
	return false
}

func newInviteToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("ats: invite token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Service) ListInvites(ctx context.Context) ([]*models.WorkspaceInvite, error) {
	id, err := s.currentWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Workspaces.ListInvites(ctx, id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	for _, inv := range rows {
		if inv.Status == models.InvitePending && !now.Before(inv.ExpiresAt) {
			inv.Status = models.InviteExpired
		}
	}
	return rows, nil
}

func (s *Service) RevokeInvite(ctx context.Context, inviteID string) error {
	id, err := s.currentWorkspaceID(ctx)
	if err != nil {
		return err
	}
	return s.Workspaces.RevokeInvite(ctx, id, inviteID)
}

// AcceptInvite joins the signed-in caller to the invite's workspace. The
// token is the credential: unguessable (256 bits), single-use, 7 days.
func (s *Service) AcceptInvite(ctx context.Context, token string) (*models.Workspace, string, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, "", err
	}
	token = strings.TrimSpace(token)
	if len(token) < 40 || len(token) > 64 {
		return nil, "", errInviteInvalid
	}
	now := time.Now().UTC()
	hash := hashToken(token)
	inv, err := s.Workspaces.PendingInvite(ctx, hash, now)
	if err != nil {
		return nil, "", err
	}
	if inv == nil {
		return nil, "", errInviteInvalid
	}
	// The link alone is not enough: it is accepted only by the person it
	// was sent to (a verified email of theirs). Anyone else sees the same
	// answer as for an unknown link.
	if s.Emails == nil {
		return nil, "", fmt.Errorf("%w: invite email check not configured", models.ErrUnavailable)
	}
	verified, err := s.Emails.VerifiedContacts(ctx, profileID)
	if err != nil {
		return nil, "", err
	}
	if !containsFold(verified.Emails, inv.Email) {
		// The holder of a valid link signed in with another address (or a
		// phone): say what to do, without naming the invited address.
		return nil, "", fmt.Errorf("%w: sign in with the email the invite was sent to, then open the link again", models.ErrForbidden)
	}
	ws, err := s.Workspaces.AcceptInvite(ctx, hash, profileID, now)
	if err != nil {
		return nil, "", err
	}
	m, _, err := s.Workspaces.Membership(ctx, ws.ID, profileID)
	if err != nil {
		return nil, "", err
	}
	role := ""
	if m != nil {
		role = m.Role
	}
	return ws, role, nil
}

func (s *Service) ChangeMemberRole(ctx context.Context, profileID, role string) (*models.WorkspaceMember, error) {
	id, err := s.currentWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}
	if !models.ValidRole(role) {
		return nil, fmt.Errorf("%w: role must be owner, recruiter or interviewer", models.ErrInvalid)
	}
	return s.Workspaces.SetRole(ctx, id, profileID, role)
}

func (s *Service) RemoveMember(ctx context.Context, profileID string) error {
	id, err := s.currentWorkspaceID(ctx)
	if err != nil {
		return err
	}
	return s.Workspaces.Remove(ctx, id, profileID)
}

type workspaceCtxKey struct{}

type boundWorkspace struct {
	id, name, role, kind string
	created              time.Time
}

// WithWorkspace records the workspace a request is bound to (set by the
// handlers' workspace interceptor after it verified membership).
func WithWorkspace(ctx context.Context, ws *models.Workspace, role string) context.Context {
	return context.WithValue(ctx, workspaceCtxKey{}, boundWorkspace{id: ws.ID, name: ws.Name, role: role, kind: ws.Kind, created: ws.CreatedAt})
}

// WorkspaceIDFromContext is the bound workspace id ("" when none).
func WorkspaceIDFromContext(ctx context.Context) string {
	b, _ := ctx.Value(workspaceCtxKey{}).(boundWorkspace)
	return b.id
}

// WorkspaceNameFromContext is the bound workspace's name.
func WorkspaceNameFromContext(ctx context.Context) string {
	b, _ := ctx.Value(workspaceCtxKey{}).(boundWorkspace)
	return b.name
}

// WorkspaceCreatedAtFromContext is when the bound workspace was created
// (zero when none is bound).
func WorkspaceCreatedAtFromContext(ctx context.Context) time.Time {
	b, _ := ctx.Value(workspaceCtxKey{}).(boundWorkspace)
	return b.created
}

func orDefault(v, def int64) int64 {
	if v <= 0 {
		return def
	}
	return v
}

// WorkspaceKindFromContext is the bound workspace's kind ("" when none).
func WorkspaceKindFromContext(ctx context.Context) string {
	b, _ := ctx.Value(workspaceCtxKey{}).(boundWorkspace)
	return b.kind
}
