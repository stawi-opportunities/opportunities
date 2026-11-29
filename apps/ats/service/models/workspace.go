package models

import (
	"time"

	"github.com/pitabwire/frame/v3/data"
)

// Workspace is an employer's company workspace: a tenancy partition under
// the Stawi CV partition. Its own row lives in that partition
// (BaseModel.PartitionID == WorkspacePartitionID).
type Workspace struct {
	data.BaseModel `gorm:"embedded"`

	Name string `gorm:"type:text;not null" json:"name"`
	// NameKey is the normalised name; an owner has one workspace per name.
	NameKey        string `gorm:"type:varchar(120);not null;uniqueIndex:ats_ws_owner_name,expression:owner_profile_id\\,name_key,where:deleted_at IS NULL" json:"-"`
	OwnerProfileID string `gorm:"type:varchar(50);not null;index" json:"owner_profile_id"`
	Status         string `gorm:"type:varchar(20);not null;default:'active'" json:"status"`
}

func (Workspace) TableName() string { return "ats_workspaces" }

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

	WorkspaceID string     `gorm:"type:varchar(50);not null;index" json:"workspace_id"`
	Email       string     `gorm:"type:text;not null" json:"email"`
	Role        string     `gorm:"type:varchar(20);not null" json:"role"`
	TokenHash   string     `gorm:"type:varchar(64);not null;uniqueIndex" json:"-"`
	Status      string     `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	ExpiresAt   time.Time  `gorm:"not null" json:"expires_at"`
	InvitedBy   string     `gorm:"type:varchar(50);not null" json:"invited_by"`
	AcceptedBy  string     `gorm:"type:varchar(50);not null;default:''" json:"accepted_by"`
	AcceptedAt  *time.Time `json:"accepted_at,omitempty"`
}

func (WorkspaceInvite) TableName() string { return "ats_workspace_invites" }

// Workspace roles.
const (
	RoleOwner       = "owner"
	RoleRecruiter   = "recruiter"
	RoleInterviewer = "interviewer"

	WorkspaceActive = "active"

	InvitePending  = "pending"
	InviteAccepted = "accepted"
	InviteRevoked  = "revoked"
	InviteExpired  = "expired"
)

// ValidRole reports whether r is a workspace role.
func ValidRole(r string) bool {
	return r == RoleOwner || r == RoleRecruiter || r == RoleInterviewer
}
