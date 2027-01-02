package models

import (
	"time"

	"github.com/pitabwire/frame/v3/data"
)

// Workspace is an employer's company workspace. Its data (jobs,
// applications, interviews) lives in its own tenancy partition, a child of
// the Stawi CV Hire container in the Stawi CV tenant
// (DataTenantID/DataPartitionID). The workspace,
// member and invite rows themselves are the registry: they live in the
// Stawi CV registry partition (BaseModel tenancy), where membership is
// decided before a request is bound to a workspace.
type Workspace struct {
	data.BaseModel `gorm:"embedded"`

	Name string `gorm:"type:text;not null" json:"name"`
	// NameKey is the normalised name; an owner has one workspace per name.
	NameKey        string `gorm:"type:varchar(120);not null;uniqueIndex:ats_ws_owner_name,expression:owner_profile_id\\,name_key,where:deleted_at IS NULL" json:"-"`
	OwnerProfileID string `gorm:"type:varchar(50);not null;index" json:"owner_profile_id"`
	// Status: provisioning (its partition is being created), active.
	Status string `gorm:"type:varchar(20);not null;default:'active'" json:"status"`
	// DataTenantID / DataPartitionID: the workspace's own partition (empty
	// while provisioning).
	DataTenantID    string `gorm:"type:varchar(50);not null;default:''" json:"data_tenant_id"`
	DataPartitionID string `gorm:"type:varchar(50);not null;default:'';index" json:"data_partition_id"`
	// Kind is company (a Hire workspace someone created) or personal (made
	// for a household or small business the first time they post a free
	// job: their posts and applicants live there). An owner has at most
	// one personal workspace (its NameKey is PersonalWorkspaceKey).
	Kind string `gorm:"type:varchar(20);not null;default:'company'" json:"kind"`
	// CompanyProfileID is the service-profile institution profile holding
	// this company's public brand details (name, logo, description, website,
	// industry, location). One per company workspace, reused by every job and
	// listing of the workspace; empty until provisioned / backfilled.
	CompanyProfileID string `gorm:"type:varchar(50);not null;default:''" json:"company_profile_id"`
	// ContactVerifiedAt is when this workspace's creator proved a verified
	// email address or phone number (CreateWorkspace requires one). It is
	// internal evidence for the employer verification checks, never public.
	ContactVerifiedAt *time.Time `json:"-"`
}

func (Workspace) TableName() string { return "ats_workspaces" }

// Workspace kinds.
const (
	WorkspaceKindCompany  = "company"
	WorkspaceKindPersonal = "personal"
	// PersonalWorkspaceKey is the NameKey of an owner's personal
	// workspace: "<" is not allowed in a company name, so no company
	// workspace can take it.
	PersonalWorkspaceKey = "<personal>"
	// PersonalWorkspaceName is how a personal workspace is shown.
	PersonalWorkspaceName = "My job posts"
)

// WorkspaceMember is a profile's role in a workspace.
type WorkspaceMember struct {
	data.BaseModel `gorm:"embedded"`

	WorkspaceID string `gorm:"type:varchar(50);not null;uniqueIndex:ats_ws_member,priority:1" json:"workspace_id"`
	ProfileID   string `gorm:"type:varchar(50);not null;uniqueIndex:ats_ws_member,priority:2;index" json:"profile_id"`
	Role        string `gorm:"type:varchar(20);not null" json:"role"`
}

func (WorkspaceMember) TableName() string { return "ats_workspace_members" }

// WorkspaceInvite is an emailed, single-use invitation to a workspace.
// Only the token's sha256 is stored.
type WorkspaceInvite struct {
	data.BaseModel `gorm:"embedded"`

	// One pending invite per email per workspace (a second is ALREADY_EXISTS
	// until the first is revoked or expires).
	WorkspaceID string    `gorm:"type:varchar(50);not null;index;uniqueIndex:ats_ws_invite_pending,priority:1,where:status = 'pending' AND deleted_at IS NULL" json:"workspace_id"`
	Email       string    `gorm:"type:text;not null;uniqueIndex:ats_ws_invite_pending,priority:2" json:"email"`
	Role        string    `gorm:"type:varchar(20);not null" json:"role"`
	TokenHash   string    `gorm:"type:varchar(64);not null;uniqueIndex" json:"-"`
	Status      string    `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	ExpiresAt   time.Time `gorm:"not null" json:"expires_at"`
	// InvitedBy is indexed with created_at for the per-inviter daily cap.
	InvitedBy  string     `gorm:"type:varchar(50);not null;index:ats_ws_invite_by_day,expression:invited_by\\,created_at" json:"invited_by"`
	AcceptedBy string     `gorm:"type:varchar(50);not null;default:''" json:"accepted_by"`
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
}

func (WorkspaceInvite) TableName() string { return "ats_workspace_invites" }

// Workspace roles.
const (
	RoleOwner       = "owner"
	RoleRecruiter   = "recruiter"
	RoleInterviewer = "interviewer"

	WorkspaceActive       = "active"
	WorkspaceProvisioning = "provisioning"

	InvitePending  = "pending"
	InviteAccepted = "accepted"
	InviteRevoked  = "revoked"
	InviteExpired  = "expired"
)

// ValidRole reports whether r is a workspace role.
func ValidRole(r string) bool {
	return r == RoleOwner || r == RoleRecruiter || r == RoleInterviewer
}
