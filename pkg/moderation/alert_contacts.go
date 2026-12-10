// Package moderation holds Stawi CV moderation settings: the contacts a
// partition alerts when a post is held for review.
package moderation

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AlertContact is one profile-service contact alerted about held posts in a
// partition. The row's tenant_id/partition_id are the partition.
type AlertContact struct {
	data.BaseModel `gorm:"embedded"`
	// ContactID is a profile-service contact id. One live row per contact
	// per partition.
	ContactID string `gorm:"type:varchar(64);not null;uniqueIndex:moderation_alert_contacts_partition_contact,expression:tenant_id\\,partition_id\\,contact_id,where:deleted_at IS NULL"`
	// Label is an optional display label.
	Label string `gorm:"type:varchar(255);not null;default:''"`
}

// TableName is the gorm table.
func (AlertContact) TableName() string { return "moderation_alert_contacts" }

// Schema is this package's models, AutoMigrated by matching's setup Job with
// the rest of the product schema.
func Schema() []any { return []any{&AlertContact{}} }

// ErrNoPartition: the context carries no tenant and partition, so there is no
// partition to read or write.
var ErrNoPartition = errors.New("moderation: no tenant/partition in the caller's claims")

// AlertContactRepository reads and writes a partition's alert contacts.
type AlertContactRepository interface {
	// List returns the alert contacts of the caller's partition (claims).
	List(ctx context.Context) ([]*AlertContact, error)
	// Replace makes the caller's partition's alert contacts exactly ids and
	// returns them. Contacts already present keep their rows; the same list
	// twice changes nothing.
	Replace(ctx context.Context, ids []string) ([]*AlertContact, error)
	// ContactIDsFor returns the alert contact ids of one partition, for
	// background work with no caller claims (the held-post alert drain). The
	// caller scopes ctx as its process requires.
	ContactIDsFor(ctx context.Context, tenantID, partitionID string) ([]string, error)
}

type alertContactRepository struct {
	datastore.BaseRepository[*AlertContact]
}

// NewAlertContactRepository builds the repository on the product pool.
func NewAlertContactRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) AlertContactRepository {
	return &alertContactRepository{
		BaseRepository: datastore.NewBaseRepository[*AlertContact](ctx, dbPool, workMan,
			func() *AlertContact { return &AlertContact{} }),
	}
}

func callerPartition(ctx context.Context) (string, string, error) {
	c := security.ClaimsFromContext(ctx)
	if c == nil || c.GetTenantID() == "" || c.GetPartitionID() == "" {
		return "", "", ErrNoPartition
	}
	return c.GetTenantID(), c.GetPartitionID(), nil
}

func (r *alertContactRepository) scoped(ctx context.Context, readOnly bool, tenantID, partitionID string) *gorm.DB {
	return r.Pool().DB(ctx, readOnly).Model(&AlertContact{}).
		Where("tenant_id = ? AND partition_id = ?", tenantID, partitionID)
}

func (r *alertContactRepository) list(ctx context.Context, readOnly bool, tenantID, partitionID string) ([]*AlertContact, error) {
	var out []*AlertContact
	if err := r.scoped(ctx, readOnly, tenantID, partitionID).Order("created_at, contact_id").Find(&out).Error; err != nil {
		return nil, fmt.Errorf("moderation: list alert contacts: %w", err)
	}
	return out, nil
}

func (r *alertContactRepository) List(ctx context.Context) ([]*AlertContact, error) {
	tenantID, partitionID, err := callerPartition(ctx)
	if err != nil {
		return nil, err
	}
	return r.list(ctx, true, tenantID, partitionID)
}

func (r *alertContactRepository) Replace(ctx context.Context, ids []string) ([]*AlertContact, error) {
	tenantID, partitionID, err := callerPartition(ctx)
	if err != nil {
		return nil, err
	}
	keep := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup || id == "" {
			continue
		}
		seen[id] = struct{}{}
		keep = append(keep, id)
	}

	// The removal and the additions commit together: a failed add leaves
	// the previous set. A short transaction, no locks; the partial unique
	// index makes a concurrent or repeated add a no-op instead of a
	// duplicate.
	err = r.Pool().DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		del := tx.Model(&AlertContact{}).Where("tenant_id = ? AND partition_id = ?", tenantID, partitionID)
		if len(keep) > 0 {
			del = del.Where("contact_id NOT IN ?", keep)
		}
		if err := del.Delete(&AlertContact{}).Error; err != nil {
			return fmt.Errorf("moderation: remove alert contacts: %w", err)
		}
		if len(keep) == 0 {
			return nil
		}
		rows := make([]*AlertContact, 0, len(keep))
		for _, id := range keep {
			row := &AlertContact{ContactID: id}
			row.TenantID, row.PartitionID = tenantID, partitionID
			rows = append(rows, row)
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
			return fmt.Errorf("moderation: add alert contacts: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.list(ctx, false, tenantID, partitionID)
}

func (r *alertContactRepository) ContactIDsFor(ctx context.Context, tenantID, partitionID string) ([]string, error) {
	var ids []string
	if err := r.scoped(ctx, true, tenantID, partitionID).Order("created_at, contact_id").
		Pluck("contact_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("moderation: alert contact ids: %w", err)
	}
	return ids, nil
}
