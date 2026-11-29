package business

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// PartitionProvisioner creates a workspace's tenancy partition.
type PartitionProvisioner interface {
	// CreateWorkspacePartition creates a partition named name under the
	// Stawi CV partition and returns (tenantID, partitionID).
	CreateWorkspacePartition(ctx context.Context, name, ownerProfileID string) (tenantID, partitionID string, err error)
}

// Workspace limits.
const (
	WorkspaceCreateLimit  = 3 // per owner per day
	WorkspaceCreateWindow = 24 * time.Hour
	WorkspaceOwnedLimit   = 10
	InviteLimit           = 20 // per workspace per day
	InviteTTL             = 7 * 24 * time.Hour
	minWorkspaceName      = 2
	maxWorkspaceName      = 100
)

// NormalizeWorkspaceName trims and collapses spaces; nameKey is its
// case-folded form, unique per owner.
func NormalizeWorkspaceName(name string) (display, key string, err error) {
	display = strings.Join(strings.Fields(name), " ")
	n := len([]rune(display))
	if n < minWorkspaceName || n > maxWorkspaceName {
		return "", "", fmt.Errorf("%w: company name must be %d-%d characters", models.ErrInvalid, minWorkspaceName, maxWorkspaceName)
	}
	if strings.IndexFunc(display, unicode.IsControl) >= 0 {
		return "", "", fmt.Errorf("%w: company name must be plain text", models.ErrInvalid)
	}
	return display, strings.ToLower(display), nil
}

// CreateWorkspace creates a company workspace, with its own tenancy
// partition, owned by the caller. The same name again returns the
// caller's existing workspace (created false).
func (s *Service) CreateWorkspace(ctx context.Context, name string) (*models.Workspace, bool, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, false, err
	}
	display, key, err := NormalizeWorkspaceName(name)
	if err != nil {
		return nil, false, err
	}
	if existing, err := s.Workspaces.GetByOwnerName(ctx, profileID, key); err != nil || existing != nil {
		return existing, false, err
	}
	recent, err := s.Workspaces.CountCreatedSince(ctx, profileID, time.Now().UTC().Add(-WorkspaceCreateWindow))
	if err != nil {
		return nil, false, err
	}
	if recent >= WorkspaceCreateLimit {
		return nil, false, fmt.Errorf("%w: at most %d new workspaces a day", models.ErrRateLimited, WorkspaceCreateLimit)
	}
	owned, err := s.Workspaces.CountOwned(ctx, profileID)
	if err != nil {
		return nil, false, err
	}
	if owned >= WorkspaceOwnedLimit {
		return nil, false, fmt.Errorf("%w: at most %d owned workspaces", models.ErrRateLimited, WorkspaceOwnedLimit)
	}
	if s.Partitions == nil {
		return nil, false, fmt.Errorf("%w: workspace provisioning not configured", models.ErrUnavailable)
	}
	tenantID, partitionID, err := s.Partitions.CreateWorkspacePartition(ctx, display, profileID)
	if err != nil {
		return nil, false, err
	}
	ws := &models.Workspace{Name: display, NameKey: key, OwnerProfileID: profileID, Status: models.WorkspaceActive}
	ws.TenantID, ws.PartitionID = tenantID, partitionID
	owner := &models.WorkspaceMember{ProfileID: profileID, Role: models.RoleOwner}
	if err := s.Workspaces.CreateWithOwner(ctx, ws, owner); err != nil {
		// A concurrent create of the same name won: return it. Its twin
		// partition stays empty and unused.
		if existing, gerr := s.Workspaces.GetByOwnerName(ctx, profileID, key); gerr == nil && existing != nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	return ws, true, nil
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
	if !models.ValidRole(role) {
		return nil, fmt.Errorf("%w: role must be owner, recruiter or interviewer", models.ErrInvalid)
	}
	n, err := s.Workspaces.CountInvitesSince(ctx, wsID, time.Now().UTC().Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	if n >= InviteLimit {
		return nil, fmt.Errorf("%w: at most %d invites a day", models.ErrRateLimited, InviteLimit)
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return nil, err
	}
	inv := &models.WorkspaceInvite{
		WorkspaceID: wsID, Email: strings.ToLower(addr.Address), Role: role, TokenHash: hash,
		Status: models.InvitePending, ExpiresAt: time.Now().UTC().Add(InviteTTL), InvitedBy: sc.ProfileID,
	}
	inv.TenantID, inv.PartitionID = sc.TenantID, sc.PartitionID
	if err := s.Workspaces.CreateInvite(ctx, inv); err != nil {
		return nil, err
	}
	url := InviteURL(s.SiteBaseURL, token)
	if err := s.Notify.EnqueueWorkspaceInvite(ctx, inv, WorkspaceNameFromContext(ctx), url); err != nil {
		return nil, fmt.Errorf("ats: invite email: %w", err)
	}
	return &InviteResult{Invite: inv, URL: url}, nil
}

// InviteURL is the accept page for token.
func InviteURL(siteBaseURL, token string) string {
	return strings.TrimRight(siteBaseURL, "/") + "/ats/invite?token=" + token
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
		return nil, "", fmt.Errorf("%w: invite is not valid", models.ErrNotFound)
	}
	ws, err := s.Workspaces.AcceptInvite(ctx, hashToken(token), profileID, time.Now().UTC())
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

type boundWorkspace struct{ id, name, role string }

// WithWorkspace records the workspace a request is bound to (set by the
// handlers' workspace interceptor after it verified membership).
func WithWorkspace(ctx context.Context, ws *models.Workspace, role string) context.Context {
	return context.WithValue(ctx, workspaceCtxKey{}, boundWorkspace{id: ws.ID, name: ws.Name, role: role})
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
