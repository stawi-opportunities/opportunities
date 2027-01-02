package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/tenancy"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
)

// Registry is the tenancy the workspace registry (workspaces, members,
// invites) lives in: the Stawi CV tenant's registry partition. Every query
// here is bound to it, so RLS confines the registry to that one partition.
// A workspace's own data lives in its own partition, which a request is
// bound to only after membership is checked here.
type Registry struct {
	TenantID    string
	PartitionID string
}

// WorkspaceRepository stores employer workspaces, their members and
// invites in the registry partition. Lookups filter by workspace id or the
// caller's own profile id; it never returns a row the caller did not ask
// for by one of those.
type WorkspaceRepository interface {
	// ReserveWorkspace records a provisioning workspace for its owner after
	// checking the limits, all under one lock so parallel creates cannot
	// pass a limit together. An active workspace of the same owner and name
	// is returned instead (nothing reserved).
	ReserveWorkspace(ctx context.Context, ws *models.Workspace, limits CreateLimits, now time.Time) (existing *models.Workspace, err error)
	// ActivateWorkspace records the workspace's partition, company profile
	// and its owner membership, and marks it active.
	ActivateWorkspace(ctx context.Context, ws *models.Workspace, owner *models.WorkspaceMember) error
	// RecordPartition notes a provisioning workspace's partition as soon as
	// tenancy created it (for the sweeper, should activation never come).
	RecordPartition(ctx context.Context, ws *models.Workspace) error
	// StaleReservations are workspaces still provisioning since before
	// olderThan: their create was abandoned.
	StaleReservations(ctx context.Context, olderThan time.Time, limit int) ([]*models.Workspace, error)
	// DropReservation removes a provisioning workspace whose partition was
	// not created (or was removed again).
	DropReservation(ctx context.Context, workspaceID string) error
	GetByOwnerName(ctx context.Context, ownerProfileID, nameKey string) (*models.Workspace, error)
	// GetByID returns the active workspace by id, or nil.
	GetByID(ctx context.Context, workspaceID string) (*models.Workspace, error)
	// GetByPartition returns the active workspace owning the data partition,
	// or nil.
	GetByPartition(ctx context.Context, tenantID, partitionID string) (*models.Workspace, error)
	// SetCompanyProfileID records the workspace's company profile, keeping
	// the same one on a repeated call; another already set conflicts.
	SetCompanyProfileID(ctx context.Context, workspaceID, profileID string) error
	// Rename changes the workspace display name and its owner-scoped key.
	Rename(ctx context.Context, workspaceID, name, nameKey string) error
	// MarkContactVerified records when a verified contact was proved for the
	// workspace, keeping the first proof (no-op once set).
	MarkContactVerified(ctx context.Context, workspaceID string, at time.Time) error
	// ListActiveCompanyWorkspaces returns active company workspaces for a
	// bounded verification refresh, oldest first.
	ListActiveCompanyWorkspaces(ctx context.Context, limit int) ([]*models.Workspace, error)
	// Membership is the profile's membership of the active workspace and
	// the workspace, or (nil, nil) when it is not a member.
	Membership(ctx context.Context, workspaceID, profileID string) (*models.WorkspaceMember, *models.Workspace, error)
	ListForProfile(ctx context.Context, profileID string) ([]WorkspaceRole, error)
	Members(ctx context.Context, workspaceID string) ([]*models.WorkspaceMember, error)
	// SetRole and Remove refuse to leave the workspace without an owner.
	SetRole(ctx context.Context, workspaceID, profileID, role string) (*models.WorkspaceMember, error)
	Remove(ctx context.Context, workspaceID, profileID string) error

	// CreateInvite stores a pending invite under the invite limits, checked
	// atomically with the insert (one lock per workspace and inviter).
	// ErrConflict when the address already has a pending, unexpired invite
	// to the workspace (revoke it first); an expired one is closed.
	// The invitation email's outbox row (email) is inserted in the same
	// transaction.
	CreateInvite(ctx context.Context, inv *models.WorkspaceInvite, email *models.OutboxMessage, limits InviteLimits, now time.Time) error
	ListInvites(ctx context.Context, workspaceID string) ([]*models.WorkspaceInvite, error)
	RevokeInvite(ctx context.Context, workspaceID, inviteID string) error
	// PendingInvite is the pending, unexpired invite with this token hash,
	// or nil.
	PendingInvite(ctx context.Context, tokenHash string, now time.Time) (*models.WorkspaceInvite, error)
	// AcceptInvite redeems a pending, unexpired invite by its token hash for
	// profileID, making them a member with the invite's role (an existing
	// member keeps their role). ErrNotFound for an unknown, used, revoked
	// or expired token.
	AcceptInvite(ctx context.Context, tokenHash, profileID string, now time.Time) (*models.Workspace, error)
}

// InviteLimits bound invitations per day.
type InviteLimits struct {
	PerWorkspaceDay int64
	PerInviterDay   int64
}

// CreateLimits bound workspace creation.
type CreateLimits struct {
	PerOwnerPerDay int64
	OwnedMax       int64
	GlobalPerDay   int64
	// StaleAfter: a reservation still provisioning after this was abandoned
	// (its creator crashed); it no longer counts or blocks its name.
	StaleAfter time.Duration
}

// WorkspaceRole is a workspace with the caller's role in it.
type WorkspaceRole struct {
	Workspace *models.Workspace
	Role      string
}

type workspaceRepository struct {
	pool     pool.Pool
	registry Registry
}

// NewWorkspaceRepository constructs a WorkspaceRepository over the
// registry partition.
func NewWorkspaceRepository(dbPool pool.Pool, registry Registry) WorkspaceRepository {
	return &workspaceRepository{pool: dbPool, registry: registry}
}

// db binds the registry partition: the query sees only registry rows.
func (r *workspaceRepository) db(ctx context.Context, readOnly bool) *gorm.DB {
	return r.pool.DB(withRegistryClaims(ctx, r.registry), readOnly)
}

// withRegistryClaims binds ctx to the registry partition (configured, never
// taken from a request).
func withRegistryClaims(ctx context.Context, registry Registry) context.Context {
	return tenancy.WithClaims(ctx, &tenancy.Claims{
		TenantID:     registry.TenantID,
		PartitionIDs: []string{registry.PartitionID},
	})
}

func (r *workspaceRepository) stamp(m *data.BaseModel) {
	m.TenantID, m.PartitionID = r.registry.TenantID, r.registry.PartitionID
}

// wsCreateLock is the optimistic guard key that serialises the limit check
// and reservation of every workspace create (a short transaction: tenancy
// is called outside it).
const wsCreateLock = "ats:workspace:create"

func (r *workspaceRepository) ReserveWorkspace(ctx context.Context, ws *models.Workspace, limits CreateLimits, now time.Time) (*models.Workspace, error) {
	if r.registry.TenantID == "" || r.registry.PartitionID == "" {
		return nil, fmt.Errorf("%w: workspace registry partition not configured", models.ErrUnavailable)
	}
	var existing *models.Workspace
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := dataguard.Claim(tx, wsCreateLock); err != nil {
			return fmt.Errorf("ats: workspace create claim: %w", err)
		}
		// Abandoned reservations that never got a partition free their name
		// and stop counting; one with a partition waits for the sweeper,
		// which removes the partition first.
		if err := tx.Where("status = ? AND created_at < ? AND data_partition_id = ''", models.WorkspaceProvisioning, now.Add(-limits.StaleAfter)).
			Delete(&models.Workspace{}).Error; err != nil {
			return fmt.Errorf("ats: drop stale reservations: %w", err)
		}
		w, err := first[models.Workspace](tx.Where("owner_profile_id = ? AND name_key = ?", ws.OwnerProfileID, ws.NameKey))
		if err != nil {
			return fmt.Errorf("ats: get workspace: %w", err)
		}
		if w != nil {
			if w.Status != models.WorkspaceActive {
				return fmt.Errorf("%w: that workspace is still being set up; try again in a moment", models.ErrConflict)
			}
			existing = w
			return nil
		}
		since := now.Add(-24 * time.Hour)
		var mine, owned, all int64
		if err := tx.Model(&models.Workspace{}).Where("owner_profile_id = ? AND created_at >= ? AND kind = ?", ws.OwnerProfileID, since, kindOf(ws)).
			Count(&mine).Error; err != nil {
			return fmt.Errorf("ats: count workspaces: %w", err)
		}
		if mine >= limits.PerOwnerPerDay {
			return fmt.Errorf("%w: at most %d new workspaces a day", models.ErrRateLimited, limits.PerOwnerPerDay)
		}
		if err := tx.Model(&models.Workspace{}).Where("owner_profile_id = ? AND kind = ?", ws.OwnerProfileID, kindOf(ws)).Count(&owned).Error; err != nil {
			return fmt.Errorf("ats: count owned workspaces: %w", err)
		}
		if owned >= limits.OwnedMax {
			return fmt.Errorf("%w: at most %d owned workspaces", models.ErrRateLimited, limits.OwnedMax)
		}
		if err := tx.Model(&models.Workspace{}).Where("created_at >= ? AND kind = ?", since, kindOf(ws)).Count(&all).Error; err != nil {
			return fmt.Errorf("ats: count all workspaces: %w", err)
		}
		if all >= limits.GlobalPerDay {
			return fmt.Errorf("%w: too many new workspaces today; try again tomorrow", models.ErrRateLimited)
		}
		ws.Status = models.WorkspaceProvisioning
		r.stamp(&ws.BaseModel)
		if err := tx.Create(ws).Error; err != nil {
			return fmt.Errorf("ats: reserve workspace: %w", err)
		}
		return nil
	})
	return existing, err
}

func (r *workspaceRepository) ActivateWorkspace(ctx context.Context, ws *models.Workspace, owner *models.WorkspaceMember) error {
	if ws.DataTenantID == "" || ws.DataPartitionID == "" {
		return fmt.Errorf("%w: workspace needs its partition", models.ErrInvalid)
	}
	return r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		res := tx.Table(models.Workspace{}.TableName()).
			Where("id = ? AND status = ? AND deleted_at IS NULL", ws.ID, models.WorkspaceProvisioning).
			Updates(map[string]any{
				"status": models.WorkspaceActive, "data_tenant_id": ws.DataTenantID,
				"data_partition_id": ws.DataPartitionID, "company_profile_id": ws.CompanyProfileID,
				"modified_at": time.Now().UTC(),
			})
		if res.Error != nil {
			return fmt.Errorf("ats: activate workspace: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: workspace reservation expired", models.ErrConflict)
		}
		owner.WorkspaceID = ws.ID
		r.stamp(&owner.BaseModel)
		if err := tx.Create(owner).Error; err != nil {
			return fmt.Errorf("ats: add owner: %w", err)
		}
		ws.Status = models.WorkspaceActive
		ws.ModifiedAt = time.Now().UTC()
		return nil
	})
}

func (r *workspaceRepository) RecordPartition(ctx context.Context, ws *models.Workspace) error {
	if err := r.db(ctx, false).Table(models.Workspace{}.TableName()).
		Where("id = ? AND status = ? AND deleted_at IS NULL", ws.ID, models.WorkspaceProvisioning).
		Updates(map[string]any{"data_tenant_id": ws.DataTenantID, "data_partition_id": ws.DataPartitionID, "modified_at": time.Now().UTC()}).Error; err != nil {
		return fmt.Errorf("ats: record workspace partition: %w", err)
	}
	return nil
}

func (r *workspaceRepository) StaleReservations(ctx context.Context, olderThan time.Time, limit int) ([]*models.Workspace, error) {
	var out []*models.Workspace
	if err := r.db(ctx, true).Where("status = ? AND created_at < ?", models.WorkspaceProvisioning, olderThan).
		Order("created_at").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: stale reservations: %w", err)
	}
	return out, nil
}

func (r *workspaceRepository) DropReservation(ctx context.Context, workspaceID string) error {
	if err := r.db(ctx, false).Where("id = ? AND status = ?", workspaceID, models.WorkspaceProvisioning).
		Delete(&models.Workspace{}).Error; err != nil {
		return fmt.Errorf("ats: drop reservation: %w", err)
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
		Where("owner_profile_id = ? AND name_key = ? AND status = ?", ownerProfileID, nameKey, models.WorkspaceActive))
	if err != nil {
		return nil, fmt.Errorf("ats: get workspace: %w", err)
	}
	return ws, nil
}

func (r *workspaceRepository) GetByID(ctx context.Context, workspaceID string) (*models.Workspace, error) {
	ws, err := first[models.Workspace](r.db(ctx, true).
		Where("id = ? AND status = ?", workspaceID, models.WorkspaceActive))
	if err != nil {
		return nil, fmt.Errorf("ats: get workspace: %w", err)
	}
	return ws, nil
}

func (r *workspaceRepository) GetByPartition(ctx context.Context, tenantID, partitionID string) (*models.Workspace, error) {
	ws, err := first[models.Workspace](r.db(ctx, true).
		Where("data_tenant_id = ? AND data_partition_id = ? AND status = ?", tenantID, partitionID, models.WorkspaceActive))
	if err != nil {
		return nil, fmt.Errorf("ats: get workspace by partition: %w", err)
	}
	return ws, nil
}

func (r *workspaceRepository) SetCompanyProfileID(ctx context.Context, workspaceID, profileID string) error {
	res := r.db(ctx, false).Table(models.Workspace{}.TableName()).
		Where("id = ? AND status = ? AND deleted_at IS NULL AND (company_profile_id = '' OR company_profile_id = ?)",
			workspaceID, models.WorkspaceActive, profileID).
		Updates(map[string]any{"company_profile_id": profileID, "modified_at": time.Now().UTC()})
	if res.Error != nil {
		return fmt.Errorf("ats: set company profile: %w", res.Error)
	}
	if res.RowsAffected > 0 {
		return nil
	}
	ws, err := r.GetByID(ctx, workspaceID)
	if err != nil {
		return err
	}
	if ws == nil {
		return fmt.Errorf("%w: workspace not found", models.ErrNotFound)
	}
	if ws.CompanyProfileID == profileID {
		return nil
	}
	return fmt.Errorf("%w: workspace already has another company profile", models.ErrConflict)
}

func (r *workspaceRepository) MarkContactVerified(ctx context.Context, workspaceID string, at time.Time) error {
	res := r.db(ctx, false).Table(models.Workspace{}.TableName()).
		Where("id = ? AND status = ? AND deleted_at IS NULL AND contact_verified_at IS NULL", workspaceID, models.WorkspaceActive).
		Updates(map[string]any{"contact_verified_at": at, "modified_at": time.Now().UTC()})
	if res.Error != nil {
		return fmt.Errorf("ats: mark contact verified: %w", res.Error)
	}
	return nil
}

func (r *workspaceRepository) ListActiveCompanyWorkspaces(ctx context.Context, limit int) ([]*models.Workspace, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []*models.Workspace
	if err := r.db(ctx, true).
		Where("status = ? AND kind = ?", models.WorkspaceActive, models.WorkspaceKindCompany).
		Order("created_at, id").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: list company workspaces: %w", err)
	}
	return out, nil
}

func (r *workspaceRepository) Rename(ctx context.Context, workspaceID, name, nameKey string) error {
	res := r.db(ctx, false).Table(models.Workspace{}.TableName()).
		Where("id = ? AND status = ? AND deleted_at IS NULL", workspaceID, models.WorkspaceActive).
		Updates(map[string]any{"name": name, "name_key": nameKey, "modified_at": time.Now().UTC()})
	if res.Error != nil {
		if data.ErrorIsDuplicateKey(res.Error) {
			return fmt.Errorf("%w: you already have a workspace with that name", models.ErrConflict)
		}
		return fmt.Errorf("ats: rename workspace: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: workspace not found", models.ErrNotFound)
	}
	return nil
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

// lockMembers claims the workspace's member guard and reads its rows for
// an owner-count check, so concurrent role changes and removals serialise
// on the guard instead of row locks.
func lockMembers(tx *gorm.DB, workspaceID string) ([]*models.WorkspaceMember, error) {
	if err := dataguard.Claim(tx, "ats:workspace:members:"+workspaceID); err != nil {
		return nil, fmt.Errorf("ats: claim members: %w", err)
	}
	var rows []*models.WorkspaceMember
	if err := tx.Where("workspace_id = ?", workspaceID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("ats: read members: %w", err)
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

func (r *workspaceRepository) CreateInvite(ctx context.Context, inv *models.WorkspaceInvite, email *models.OutboxMessage, limits InviteLimits, now time.Time) error {
	r.stamp(&inv.BaseModel)
	if email != nil {
		r.stamp(&email.BaseModel)
	}
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		// Concurrent invites of one workspace or one inviter serialise here,
		// so the counts below cannot be passed together.
		if err := dataguard.Claim(tx, "ats:invite:ws:"+inv.WorkspaceID, "ats:invite:by:"+inv.InvitedBy); err != nil {
			return fmt.Errorf("ats: invite claim: %w", err)
		}
		since := now.Add(-24 * time.Hour)
		var perWS, perInviter int64
		if err := tx.Model(&models.WorkspaceInvite{}).Where("workspace_id = ? AND created_at >= ?", inv.WorkspaceID, since).
			Count(&perWS).Error; err != nil {
			return fmt.Errorf("ats: count invites: %w", err)
		}
		if perWS >= limits.PerWorkspaceDay {
			return fmt.Errorf("%w: at most %d invites a day for a workspace", models.ErrRateLimited, limits.PerWorkspaceDay)
		}
		if err := tx.Model(&models.WorkspaceInvite{}).Where("invited_by = ? AND created_at >= ?", inv.InvitedBy, since).
			Count(&perInviter).Error; err != nil {
			return fmt.Errorf("ats: count invites: %w", err)
		}
		if perInviter >= limits.PerInviterDay {
			return fmt.Errorf("%w: at most %d invites a day from one person", models.ErrRateLimited, limits.PerInviterDay)
		}
		pending, err := first[models.WorkspaceInvite](tx.Where("workspace_id = ? AND email = ? AND status = ?",
			inv.WorkspaceID, inv.Email, models.InvitePending))
		if err != nil {
			return fmt.Errorf("ats: read pending invite: %w", err)
		}
		if pending != nil {
			if now.Before(pending.ExpiresAt) {
				return fmt.Errorf("%w: %s already has a pending invite; revoke it to send a new one", models.ErrConflict, inv.Email)
			}
			if err := tx.Table(models.WorkspaceInvite{}.TableName()).Where("id = ?", pending.ID).
				Updates(map[string]any{"status": models.InviteExpired, "modified_at": now}).Error; err != nil {
				return fmt.Errorf("ats: close expired invite: %w", err)
			}
		}
		if err := tx.Create(inv).Error; err != nil {
			return fmt.Errorf("ats: create invite: %w", err)
		}
		if email != nil {
			if err := tx.Create(email).Error; err != nil {
				return fmt.Errorf("ats: record invite email: %w", err)
			}
		}
		return nil
	})
	if data.ErrorIsDuplicateKey(err) {
		return fmt.Errorf("%w: %s already has a pending invite", models.ErrConflict, inv.Email)
	}
	return err
}

func (r *workspaceRepository) PendingInvite(ctx context.Context, tokenHash string, now time.Time) (*models.WorkspaceInvite, error) {
	inv, err := first[models.WorkspaceInvite](r.db(ctx, true).
		Where("token_hash = ? AND status = ? AND expires_at > ?", tokenHash, models.InvitePending, now))
	if err != nil {
		return nil, fmt.Errorf("ats: read invite: %w", err)
	}
	return inv, nil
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
		Where("id = ? AND workspace_id = ? AND status = ? AND deleted_at IS NULL", inviteID, workspaceID, models.InvitePending).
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
		inv, err := first[models.WorkspaceInvite](tx.Where("token_hash = ?", tokenHash))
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
		// Claim the invite through a conditional update: a concurrent accept
		// loses the race and sees no row affected instead of adding a second
		// member or accepting after a revoke.
		res := tx.Table(models.WorkspaceInvite{}.TableName()).
			Where("id = ? AND status = ? AND expires_at > ?", inv.ID, models.InvitePending, now).
			Updates(map[string]any{"status": models.InviteAccepted, "accepted_by": profileID, "accepted_at": now, "modified_at": now})
		if res.Error != nil {
			return fmt.Errorf("ats: close invite: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: invite is not valid (unknown, used, revoked or expired)", models.ErrNotFound)
		}
		m := &models.WorkspaceMember{WorkspaceID: w.ID, ProfileID: profileID, Role: inv.Role}
		r.stamp(&m.BaseModel)
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(m).Error; err != nil {
			return fmt.Errorf("ats: add member: %w", err)
		}
		ws = w
		return nil
	})
	return ws, err
}

// kindOf is ws's kind (company when unset). Every limit counts each kind
// on its own (per owner per day, owned, site-wide per day), so a personal
// workspace made for free posts never uses up a company's limits, nor the
// other way round.
func kindOf(ws *models.Workspace) string {
	if ws.Kind == "" {
		return models.WorkspaceKindCompany
	}
	return ws.Kind
}
