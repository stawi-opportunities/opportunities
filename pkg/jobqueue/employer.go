package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/xid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/publish"
)

// EmployerSourceID is the source of listings employers post through Stawi
// CV Hire (the ATS). The employer is a verified workspace on the platform,
// so these listings carry attributes.employer_verified = true. It is never
// crawled: no source row, recipe or reconcile touches it.
const EmployerSourceID = "stawi-hire"

// EmployerListingRecord is the catalog's view of one ATS job: which
// listing it is and the newest listing revision applied, so an older or
// repeated message (queue redelivery, reordering) never wins.
type EmployerListingRecord struct {
	// JobID is the ATS job id; it is also the listing's canonical_id.
	JobID       string    `gorm:"primaryKey;type:varchar(20)"`
	TenantID    string    `gorm:"type:varchar(50);not null;index"`
	PartitionID string    `gorm:"type:varchar(50);not null"`
	Revision    int64     `gorm:"not null"`
	Listed      bool      `gorm:"not null"`
	CreatedAt   time.Time `gorm:"not null;default:now()"`
	UpdatedAt   time.Time `gorm:"not null;default:now()"`
}

func (EmployerListingRecord) TableName() string { return "employer_listings" }

// Hidden reasons an employer listing can carry.
const (
	HiddenEmployerUnlisted = "employer unlisted"
	HiddenEmployerClosed   = "employer closed the job"
)

// ErrInvalidEmployerListing means a message cannot be applied (bad ids).
var ErrInvalidEmployerListing = errors.New("jobqueue: invalid employer listing")

// ApplyEmployerListing makes the public catalog match one ATS job state.
// A listed job is upserted as an active, visible job listing whose
// canonical_id is the job id (so the public page and the candidate apply
// call share one id); an unlisted or closed job is hidden. A message whose
// revision is not newer than the applied one is skipped (applied false).
// A listing a moderator hid (any other hidden reason) stays hidden when
// the employer republishes it.
func (s *Store) ApplyEmployerListing(ctx context.Context, l eventsv1.EmployerListingV1) (applied bool, err error) {
	if _, perr := xid.FromString(l.JobID); perr != nil || l.TenantID == "" || l.PartitionID == "" || l.Revision <= 0 {
		return false, fmt.Errorf("%w: job_id must be an xid with tenant, partition and a positive revision", ErrInvalidEmployerListing)
	}
	if l.Listed && (strings.TrimSpace(l.Title) == "" || strings.TrimSpace(l.ApplyURLTemplate) == "") {
		return false, fmt.Errorf("%w: a listed job needs a title and an apply URL", ErrInvalidEmployerListing)
	}
	err = s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialise every message of this job, including the first ones,
		// when there is no employer_listings row yet to lock.
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, "employer_listing:"+l.JobID).Error; err != nil {
			return fmt.Errorf("lock employer listing: %w", err)
		}
		var prior EmployerListingRecord
		res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("job_id = ?", l.JobID).Limit(1).Find(&prior)
		if res.Error != nil {
			return fmt.Errorf("read employer listing: %w", res.Error)
		}
		if res.RowsAffected == 1 {
			if prior.TenantID != l.TenantID || prior.PartitionID != l.PartitionID {
				return fmt.Errorf("%w: job %s belongs to another workspace", ErrInvalidEmployerListing, l.JobID)
			}
			if l.Revision <= prior.Revision {
				return nil
			}
		}
		if l.Listed {
			if err := upsertEmployerListing(tx, l); err != nil {
				return err
			}
		} else if err := hideEmployerListing(tx, l); err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "job_id"}},
			DoUpdates: clause.Assignments(map[string]any{"revision": l.Revision, "listed": l.Listed, "updated_at": time.Now().UTC()}),
		}).Create(&EmployerListingRecord{
			JobID: l.JobID, TenantID: l.TenantID, PartitionID: l.PartitionID,
			Revision: l.Revision, Listed: l.Listed,
		}).Error; err != nil {
			return fmt.Errorf("record employer listing: %w", err)
		}
		applied = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("apply employer listing %s rev %d: %w", l.JobID, l.Revision, err)
	}
	return applied, nil
}

func upsertEmployerListing(tx *gorm.DB, l eventsv1.EmployerListingV1) error {
	const kind = "job"
	id := l.JobID
	// The slug (and so the public URL) is fixed when the listing is first
	// created; a title edit does not move the page.
	slug := makeSlug(kind, l.Title, l.EmployerName, id)
	var existing []struct {
		Slug     string
		SourceID *string
	}
	if err := tx.Raw(`SELECT slug, source_id FROM opportunities WHERE canonical_id = ?`, id).Scan(&existing).Error; err != nil {
		return fmt.Errorf("read employer listing: %w", err)
	}
	if len(existing) == 1 {
		if existing[0].SourceID == nil || *existing[0].SourceID != EmployerSourceID {
			return fmt.Errorf("%w: id %s belongs to another source", ErrInvalidEmployerListing, id)
		}
		slug = existing[0].Slug
	}
	applyURL := strings.ReplaceAll(l.ApplyURLTemplate, "{slug}", slug)
	posted := time.Now().UTC()
	if t, err := time.Parse(time.RFC3339, l.PublishedAt); err == nil {
		posted = t.UTC()
	}
	attrs, err := json.Marshal(map[string]any{
		"employer_verified": true,
		"apply_channel":     "stawi_hire",
		"ats_job_id":        l.JobID,
	})
	if err != nil {
		return fmt.Errorf("marshal attributes: %w", err)
	}
	location := strings.TrimSpace(l.Location)
	remote := strings.Contains(strings.ToLower(location), "remote")
	if err := tx.Exec(`INSERT INTO opportunity_identities (hard_key, canonical_id) VALUES (?, ?)
		ON CONFLICT (hard_key) DO NOTHING`, "ats:"+id, id).Error; err != nil {
		return fmt.Errorf("employer listing identity: %w", err)
	}
	if err := tx.Exec(`INSERT INTO opportunities (
			canonical_id, slug, kind, source_id, title, description, issuing_entity, city, remote,
			apply_url, posted_at, status, first_seen_at, last_seen_at, attributes, hidden, hidden_reason)
		VALUES (?, ?, ?, ?, ?, NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), ?, ?, ?, 'active', NOW(), NOW(), ?::jsonb, false, NULL)
		ON CONFLICT (canonical_id) DO UPDATE SET
			title=EXCLUDED.title, description=EXCLUDED.description,
			issuing_entity=EXCLUDED.issuing_entity, city=EXCLUDED.city, remote=EXCLUDED.remote,
			apply_url=EXCLUDED.apply_url, posted_at=COALESCE(opportunities.posted_at, EXCLUDED.posted_at),
			status='active', last_seen_at=NOW(), attributes=opportunities.attributes || EXCLUDED.attributes,
			hidden=CASE WHEN opportunities.hidden AND COALESCE(opportunities.hidden_reason,'') NOT IN (?, ?) THEN true ELSE false END,
			hidden_reason=CASE WHEN opportunities.hidden AND COALESCE(opportunities.hidden_reason,'') NOT IN (?, ?) THEN opportunities.hidden_reason ELSE NULL END,
			updated_at=NOW()`,
		id, slug, kind, EmployerSourceID, strings.TrimSpace(l.Title), publish.DescriptionHTML(l.Description),
		strings.TrimSpace(l.EmployerName), location, remote, applyURL, posted, string(attrs),
		HiddenEmployerUnlisted, HiddenEmployerClosed, HiddenEmployerUnlisted, HiddenEmployerClosed).Error; err != nil {
		return fmt.Errorf("upsert employer listing: %w", err)
	}
	if err := tx.Exec(`INSERT INTO opportunity_sources
			(canonical_id, source_id, external_id, apply_url, first_seen_at, last_seen_at, active)
		VALUES (?, ?, ?, ?, NOW(), NOW(), true)
		ON CONFLICT (canonical_id, source_id, external_id) DO UPDATE SET
			apply_url=EXCLUDED.apply_url, last_seen_at=NOW(), active=true, inactive_after=NULL`,
		id, EmployerSourceID, id, applyURL).Error; err != nil {
		return fmt.Errorf("employer listing lineage: %w", err)
	}
	return nil
}

func hideEmployerListing(tx *gorm.DB, l eventsv1.EmployerListingV1) error {
	reason := HiddenEmployerUnlisted
	if l.Reason == "closed" {
		reason = HiddenEmployerClosed
	}
	// A moderator's hide keeps its reason; otherwise the employer's applies.
	if err := tx.Exec(`UPDATE opportunities SET hidden=true,
			hidden_reason=CASE WHEN hidden AND COALESCE(hidden_reason,'') NOT IN (?, ?) THEN hidden_reason ELSE ? END,
			updated_at=NOW()
		WHERE canonical_id = ? AND source_id = ?`,
		HiddenEmployerUnlisted, HiddenEmployerClosed, reason, l.JobID, EmployerSourceID).Error; err != nil {
		return fmt.Errorf("hide employer listing: %w", err)
	}
	if err := tx.Exec(`UPDATE opportunity_sources SET active=false WHERE canonical_id = ? AND source_id = ?`,
		l.JobID, EmployerSourceID).Error; err != nil {
		return fmt.Errorf("deactivate employer listing lineage: %w", err)
	}
	return nil
}
