package catalogfix

import (
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
)

// duplicateRefsFixture names the move of seekers' references off merged
// duplicates in catalog_repairs.
const duplicateRefsFixture = "duplicate-references/v1"

// maxSurvivorHops bounds the chain of merges followed to the listing that
// survived (a survivor merged later into another listing), so a cycle in
// bad data cannot loop.
const maxSurvivorHops = 5

type duplicateRefRow struct {
	CanonicalID  string
	HiddenReason string
}

type appRef struct {
	ApplicationID string `json:"application_id"`
	CandidateID   string `json:"candidate_id"`
}

// repointDuplicateReferences moves what seekers hold on a merged duplicate
// (mergeDuplicateListings) to the listing that survived: saved jobs
// (candidate_saved_jobs) and the applications they track
// (applications). A hidden duplicate drops out of their saved and applied
// lists, so without the move the seeker loses it.
//
// A seeker who already saved the survivor keeps that one save, and the
// duplicate's is dropped. A seeker who already tracks an application on the
// survivor keeps both rows as they are: the duplicate's carries its own
// notes, reminders and attachments, and no rule picks which to lose.
// On-site applications (ats_applications) are not touched: they belong to
// employer posts, which are never merged.
//
// Each duplicate is claimed in catalog_repairs, with its references before
// and after, in the transaction that moves them, so a re-run changes
// nothing. It returns how many references moved or were dropped.
func repointDuplicateReferences(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	pattern := jobqueue.DuplicateHiddenReason("") + "%"
	for {
		var rows []duplicateRefRow
		if err := db.Raw(`SELECT o.canonical_id, o.hidden_reason FROM opportunities o
			WHERE o.canonical_id > ? AND o.hidden = true AND o.hidden_reason LIKE ?
			  AND (EXISTS (SELECT 1 FROM candidate_saved_jobs s WHERE s.opportunity_id = o.canonical_id)
			    OR EXISTS (SELECT 1 FROM applications a WHERE a.opportunity_id = o.canonical_id))
			ORDER BY o.canonical_id LIMIT ?`, after, pattern, batchSize).Scan(&rows).Error; err != nil {
			return changed, fmt.Errorf("read duplicates with references: %w", err)
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		for _, r := range rows {
			first, ok := jobqueue.DuplicateOf(r.HiddenReason)
			if !ok {
				continue
			}
			survivor, err := finalSurvivor(db, first)
			if err != nil {
				return changed, err
			}
			if survivor == "" || survivor == r.CanonicalID {
				continue // a merge cycle: nothing to move to
			}
			n, err := repointOne(db, r.CanonicalID, survivor)
			if err != nil {
				return changed, fmt.Errorf("repoint %s to %s: %w", r.CanonicalID, survivor, err)
			}
			changed += n
		}
	}
}

// finalSurvivor follows id while it is itself a merged duplicate, and
// returns the last listing of the chain, or "" when the chain does not
// end within maxSurvivorHops.
func finalSurvivor(db *gorm.DB, id string) (string, error) {
	for range maxSurvivorHops {
		var reason []string
		if err := db.Raw(`SELECT coalesce(hidden_reason, '') FROM opportunities WHERE canonical_id = ? AND hidden = true`,
			id).Scan(&reason).Error; err != nil {
			return "", fmt.Errorf("read survivor %s: %w", id, err)
		}
		next, ok := "", false
		if len(reason) == 1 {
			next, ok = jobqueue.DuplicateOf(reason[0])
		}
		if !ok {
			return id, nil
		}
		id = next
	}
	return "", nil
}

func repointOne(db *gorm.DB, dup, survivor string) (int, error) {
	changed := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		var saved, savedSurvivor []string
		if err := tx.Model(&savedjobs.Record{}).Where("opportunity_id = ?", dup).
			Order("candidate_id").Pluck("candidate_id", &saved).Error; err != nil {
			return fmt.Errorf("read saved jobs: %w", err)
		}
		if err := tx.Model(&savedjobs.Record{}).Where("opportunity_id = ? AND candidate_id IN ?", survivor, nonEmpty(saved)).
			Pluck("candidate_id", &savedSurvivor).Error; err != nil {
			return fmt.Errorf("read survivor saves: %w", err)
		}
		var apps []appRef
		if err := tx.Model(&applications.ApplicationRecord{}).Where("opportunity_id = ?", dup).
			Order("application_id").Select("application_id, candidate_id").Scan(&apps).Error; err != nil {
			return fmt.Errorf("read applications: %w", err)
		}
		appCandidates := make([]string, 0, len(apps))
		for _, a := range apps {
			appCandidates = append(appCandidates, a.CandidateID)
		}
		var appsSurvivor []string
		if err := tx.Model(&applications.ApplicationRecord{}).Where("opportunity_id = ? AND candidate_id IN ?", survivor, nonEmpty(appCandidates)).
			Pluck("candidate_id", &appsSurvivor).Error; err != nil {
			return fmt.Errorf("read survivor applications: %w", err)
		}

		var moveSaved, dropSaved []string
		for _, c := range saved {
			if slices.Contains(savedSurvivor, c) {
				dropSaved = append(dropSaved, c)
			} else {
				moveSaved = append(moveSaved, c)
			}
		}
		var moveApps, keepApps []appRef
		for _, a := range apps {
			if slices.Contains(appsSurvivor, a.CandidateID) {
				keepApps = append(keepApps, a)
			} else {
				moveApps = append(moveApps, a)
			}
		}

		owned, err := Claim(tx, Repair{
			Fixture: duplicateRefsFixture, CanonicalID: dup, Action: "repoint",
			Before: map[string]any{"saved_by": saved, "applications": apps},
			After: map[string]any{
				"survivor":           survivor,
				"saves_moved":        moveSaved,
				"saves_dropped":      dropSaved,
				"applications_moved": moveApps,
				"applications_kept":  keepApps,
			},
			Reason: "merged duplicate: seekers' saved jobs and tracked applications follow the listing that survived",
		})
		if err != nil || !owned {
			return err
		}
		if len(dropSaved) > 0 {
			if err := tx.Where("opportunity_id = ? AND candidate_id IN ?", dup, dropSaved).
				Delete(&savedjobs.Record{}).Error; err != nil {
				return fmt.Errorf("drop saves the survivor already has: %w", err)
			}
		}
		if len(moveSaved) > 0 {
			if err := tx.Model(&savedjobs.Record{}).Where("opportunity_id = ? AND candidate_id IN ?", dup, moveSaved).
				UpdateColumn("opportunity_id", survivor).Error; err != nil {
				return fmt.Errorf("move saves: %w", err)
			}
		}
		if len(moveApps) > 0 {
			ids := make([]string, 0, len(moveApps))
			for _, a := range moveApps {
				ids = append(ids, a.ApplicationID)
			}
			// UpdateColumn: the seeker's own timeline (updated_at) is not
			// a catalog change.
			if err := tx.Model(&applications.ApplicationRecord{}).Where("application_id IN ? AND opportunity_id = ?", ids, dup).
				UpdateColumn("opportunity_id", survivor).Error; err != nil {
				return fmt.Errorf("move applications: %w", err)
			}
		}
		changed = len(dropSaved) + len(moveSaved) + len(moveApps)
		return nil
	})
	return changed, err
}

// nonEmpty keeps an IN list valid when there is nothing to match.
func nonEmpty(ids []string) []string {
	if len(ids) == 0 {
		return []string{""}
	}
	return ids
}
