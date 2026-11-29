package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// WorkspaceRepository stores employer workspaces, their members and
// invites. Each workspace's rows live in that workspace's partition; the
// lookups that decide membership read across partitions (a request's own
// tenancy is not the workspace's until membership is established), so this
// repository runs under the system scope and filters by workspace and
// profile explicitly. It never returns a row the caller did not ask for
// by workspace id or by their own profile id.
type WorkspaceRepository interface {
	// CreateWithOwner inserts the workspace and its owner membership in one
	// transaction. ErrConflict when the owner already has that name.
	CreateWithOwner(ctx context.Context, ws *models.Workspace, owner *models.WorkspaceMember) error
	GetByOwnerName(ctx context.Context, ownerProfileID, nameKey string) (*models.Workspace, error)
	CountCreatedSince(ctx context.Context, ownerProfileID string, since time.Time) (int64, error)
	CountOwned(ctx context.Context, ownerProfileID string) (int64, error)
	// Membership is the profile's active membership of the workspace and
	// the workspace, or (nil, nil) when it is not a member.
	Membership(ctx context.Context, workspaceID, profileID string) (*models.WorkspaceMember, *models.Workspace, error)
	ListForProfile(ctx context.Context, profileID string) ([]WorkspaceRole, error)
	Members(ctx context.Context, workspaceID string) ([]*models.WorkspaceMember, error)
	// SetRole and Remove refuse to leave the workspace without an owner.
	SetRole(ctx context.Context, workspaceID, profileID, role string) (*models.WorkspaceMember, error)
	Remove(ctx context.Context, workspaceID, profileID string) error

	CreateInvite(ctx context.Context, inv *models.WorkspaceInvite) error
	CountInvitesSince(ctx context.Context, workspaceID string, since time.Time) (int64, error)
	ListInvites(ctx context.Context, workspaceID string) ([]*models.WorkspaceInvite, error)
	RevokeInvite(ctx context.Context, workspaceID, inviteID string) error
	// AcceptInvite redeems a pending, unexpired invite by its token hash for
	// profileID, making them a member with the invite's role (an existing
	// member keeps their role). ErrNotFound for an unknown, used, revoked
	// or expired token.
	AcceptInvite(ctx context.Context, tokenHash, profileID string, now time.Time) (*models.Workspace, error)
}

// WorkspaceRole is a workspace with the caller's role in it.
type WorkspaceRole struct {
	Workspace *models.Workspace
	Role      string
}

type workspaceRepository struct {
	pool pool.Pool
}

// NewWorkspaceRepository constructs a WorkspaceRepository.
func NewWorkspaceRepository(dbPool pool.Pool) WorkspaceRepository {
	return &workspaceRepository{pool: dbPool}
}

func (r *workspaceRepository) db(ctx context.Context, readOnly bool) *gorm.DB {
	return r.pool.DB(SystemScope(ctx, "workspace membership"), readOnly)
}

func (r *workspaceRepository) CreateWithOwner(ctx context.Context, ws *models.Workspace, owner *models.WorkspaceMember) error {
	if ws.TenantID == "" || ws.PartitionID == "" {
		return fmt.Errorf("%w: workspace needs its partition", models.ErrInvalid)
	}
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(ws).Error; err != nil {
			return err
		}
		owner.WorkspaceID = ws.ID
		owner.TenantID, owner.PartitionID = ws.TenantID, ws.PartitionID
		return tx.Create(owner).Error
	})
	if data.ErrorIsDuplicateKey(err) {
		return fmt.Errorf("%w: workspace exists", models.ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("ats: create workspace: %w", err)
	}
	return nil
}

func first[T any](q *gorm.DB) (*T, error) {
	var v T
	err := q.First(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r *workspaceRepository) GetByOwnerName(ctx context.Context, ownerProfileID, nameKey string) (*models.Workspace, error) {
	ws, err := first[models.Workspace](r.db(ctx, true).
		Where("owner_profile_id = ? AND name_key = ?", ownerProfileID, nameKey))
	if err != nil {
		return nil, fmt.Errorf("ats: get workspace: %w", err)
	}
	return ws, nil
}

func (r *workspaceRepository) CountCreatedSince(ctx context.Context, ownerProfileID string, since time.Time) (int64, error) {
	var n int64
	if err := r.db(ctx, true).Model(&models.Workspace{}).
		Where("owner_profile_id = ? AND created_at >= ?", ownerProfileID, since).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("ats: count workspaces: %w", err)
	}
	return n, nil
}

func (r *workspaceRepository) CountOwned(ctx context.Context, ownerProfileID string) (int64, error) {
	var n int64
	if err := r.db(ctx, true).Model(&models.WorkspaceMember{}).
		Where("profile_id = ? AND role = ?", ownerProfileID, models.RoleOwner).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("ats: count owned workspaces: %w", err)
	}
	return n, nil
}

func (r *workspaceRepository) Membership(ctx context.Context, workspaceID, profileID string) (*models.WorkspaceMember, *models.Workspace, error) {
	db := r.db(ctx, true)
	m, err := first[models.WorkspaceMember](db.Where("workspace_id = ? AND profile_id = ?", workspaceID, profileID))
	if err != nil {
		return nil, nil, fmt.Errorf("ats: membership: %w", err)
	}
	if m == nil {
		return nil, nil, nil
	}
	ws, err := first[models.Workspace](db.Where("id = ? AND status = ?", workspaceID, models.WorkspaceActive))
	if err != nil {
		return nil, nil, fmt.Errorf("ats: workspace: %w", err)
	}
	if ws == nil {
		return nil, nil, nil
	}
	return m, ws, nil
}

func (r *workspaceRepository) ListForProfile(ctx context.Context, profileID string) ([]WorkspaceRole, error) {
	db := r.db(ctx, true)
	var members []*models.WorkspaceMember
	if err := db.Where("profile_id = ?", profileID).Order("created_at").Limit(200).Find(&members).Error; err != nil {
		return nil, fmt.Errorf("ats: list memberships: %w", err)
	}
	if len(members) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(members))
	role := map[string]string{}
	for _, m := range members {
		ids = append(ids, m.WorkspaceID)
		role[m.WorkspaceID] = m.Role
	}
	var wss []*models.Workspace
	if err := db.Where("id IN ? AND status = ?", ids, models.WorkspaceActive).Order("created_at").Find(&wss).Error; err != nil {
		return nil, fmt.Errorf("ats: list workspaces: %w", err)
	}
	out := make([]WorkspaceRole, 0, len(wss))
	for _, ws := range wss {
		out = append(out, WorkspaceRole{Workspace: ws, Role: role[ws.ID]})
	}
	return out, nil
}

func (r *workspaceRepository) Members(ctx context.Context, workspaceID string) ([]*models.WorkspaceMember, error) {
	var out []*models.WorkspaceMember
	if err := r.db(ctx, true).Where("workspace_id = ?", workspaceID).Order("created_at").Limit(500).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: list members: %w", err)
	}
	return out, nil
}

// lockMembers locks the workspace's member rows for an owner-count check.
func lockMembers(tx *gorm.DB, workspaceID string) ([]*models.WorkspaceMember, error) {
	var rows []*models.WorkspaceMember
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("workspace_id = ?", workspaceID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("ats: lock members: %w", err)
	}
	return rows, nil
}

func ownersExcept(rows []*models.WorkspaceMember, profileID string) int {
	n := 0
	for _, m := range rows {
		if m.Role == models.RoleOwner && m.ProfileID != profileID {
			n++
		}
	}
	return n
}

func (r *workspaceRepository) SetRole(ctx context.Context, workspaceID, profileID, role string) (*models.WorkspaceMember, error) {
	var out *models.WorkspaceMember
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		rows, err := lockMembers(tx, workspaceID)
		if err != nil {
			return err
		}
		for _, m := range rows {
			if m.ProfileID != profileID {
				continue
			}
			if m.Role == models.RoleOwner && role != models.RoleOwner && ownersExcept(rows, profileID) == 0 {
				return fmt.Errorf("%w: a workspace needs an owner", models.ErrInvalid)
			}
			if err := tx.Table(models.WorkspaceMember{}.TableName()).Where("id = ?", m.ID).
				Updates(map[string]any{"role": role, "modified_at": time.Now().UTC()}).Error; err != nil {
				return fmt.Errorf("ats: set role: %w", err)
			}
			m.Role = role
			out = m
			return nil
		}
		return fmt.Errorf("%w: not a member", models.ErrNotFound)
	})
	return out, err
}

func (r *workspaceRepository) Remove(ctx context.Context, workspaceID, profileID string) error {
	return r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		rows, err := lockMembers(tx, workspaceID)
		if err != nil {
			return err
		}
		for _, m := range rows {
			if m.ProfileID != profileID {
				continue
			}
			if m.Role == models.RoleOwner && ownersExcept(rows, profileID) == 0 {
				return fmt.Errorf("%w: a workspace needs an owner", models.ErrInvalid)
			}
			if err := tx.Unscoped().Where("id = ?", m.ID).Delete(&models.WorkspaceMember{}).Error; err != nil {
				return fmt.Errorf("ats: remove member: %w", err)
			}
			return nil
		}
		return fmt.Errorf("%w: not a member", models.ErrNotFound)
	})
}

func (r *workspaceRepository) CreateInvite(ctx context.Context, inv *models.WorkspaceInvite) error {
	if inv.TenantID == "" || inv.PartitionID == "" {
		return fmt.Errorf("%w: invite needs its workspace partition", models.ErrInvalid)
	}
	if err := r.db(ctx, false).Create(inv).Error; err != nil {
		return fmt.Errorf("ats: create invite: %w", err)
	}
	return nil
}

func (r *workspaceRepository) CountInvitesSince(ctx context.Context, workspaceID string, since time.Time) (int64, error) {
	var n int64
	if err := r.db(ctx, true).Model(&models.WorkspaceInvite{}).
		Where("workspace_id = ? AND created_at >= ?", workspaceID, since).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("ats: count invites: %w", err)
	}
	return n, nil
}

func (r *workspaceRepository) ListInvites(ctx context.Context, workspaceID string) ([]*models.WorkspaceInvite, error) {
	var out []*models.WorkspaceInvite
	if err := r.db(ctx, true).Where("workspace_id = ?", workspaceID).Order("created_at DESC").Limit(200).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: list invites: %w", err)
	}
	return out, nil
}

func (r *workspaceRepository) RevokeInvite(ctx context.Context, workspaceID, inviteID string) error {
	res := r.db(ctx, false).Table(models.WorkspaceInvite{}.TableName()).
		Where("id = ? AND workspace_id = ? AND status = ?", inviteID, workspaceID, models.InvitePending).
		Updates(map[string]any{"status": models.InviteRevoked, "modified_at": time.Now().UTC()})
	if res.Error != nil {
		return fmt.Errorf("ats: revoke invite: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: no pending invite", models.ErrNotFound)
	}
	return nil
}

func (r *workspaceRepository) AcceptInvite(ctx context.Context, tokenHash, profileID string, now time.Time) (*models.Workspace, error) {
	var ws *models.Workspace
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		inv, err := first[models.WorkspaceInvite](tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ?", tokenHash))
		if err != nil {
			return fmt.Errorf("ats: read invite: %w", err)
		}
		if inv == nil || inv.Status != models.InvitePending || !now.Before(inv.ExpiresAt) {
			return fmt.Errorf("%w: invite is not valid (unknown, used, revoked or expired)", models.ErrNotFound)
		}
		w, err := first[models.Workspace](tx.Where("id = ? AND status = ?", inv.WorkspaceID, models.WorkspaceActive))
		if err != nil {
			return fmt.Errorf("ats: read workspace: %w", err)
		}
		if w == nil {
			return fmt.Errorf("%w: workspace no longer exists", models.ErrNotFound)
		}
		m := &models.WorkspaceMember{WorkspaceID: w.ID, ProfileID: profileID, Role: inv.Role}
		m.TenantID, m.PartitionID = w.TenantID, w.PartitionID
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(m).Error; err != nil {
			return fmt.Errorf("ats: add member: %w", err)
		}
		if err := tx.Table(models.WorkspaceInvite{}.TableName()).Where("id = ?", inv.ID).
			Updates(map[string]any{"status": models.InviteAccepted, "accepted_by": profileID, "accepted_at": now, "modified_at": now}).Error; err != nil {
			return fmt.Errorf("ats: close invite: %w", err)
		}
		ws = w
		return nil
	})
	return ws, err
}
