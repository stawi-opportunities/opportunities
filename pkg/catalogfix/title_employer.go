package catalogfix

import (
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// titleEmployerFixture names the "Title at Employer" split in the repair
// log. A changed rule takes a new name.
const titleEmployerFixture = "title-at-employer/v1"

// titleEmployerState is a row's title and employer before or after the split.
type titleEmployerState struct {
	Title         string  `json:"title"`
	IssuingEntity *string `json:"issuing_entity"`
}

// fixTitleEmployers splits listings titled "Role at Employer" whose employer
// is missing or is the title again (domain.SplitTitleEmployer), as ingest
// now does. Each change is claimed in the repair log in the transaction that
// makes it, and the update only applies to a row still holding the title it
// read (title and employer), so a re-run, a concurrent setup Job or a
// re-crawl in between changes nothing twice. Slugs are kept: published URLs stay valid.
func fixTitleEmployers(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var rows []titleRow
		if err := db.Raw(`SELECT canonical_id, title, issuing_entity FROM opportunities
			WHERE canonical_id > ?
			  AND title ILIKE '% at %'
			  AND (issuing_entity IS NULL OR btrim(issuing_entity) = ''
			       OR lower(btrim(issuing_entity)) = lower(btrim(title)))
			ORDER BY canonical_id LIMIT ?`, after, batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		for _, r := range rows {
			issuer := ""
			if r.IssuingEntity != nil {
				issuer = *r.IssuingEntity
			}
			title, employer, ok := domain.SplitTitleEmployer(r.Title, issuer)
			if !ok {
				continue
			}
			did := false
			err := db.Transaction(func(tx *gorm.DB) error {
				owned, err := Claim(tx, Repair{
					Fixture: titleEmployerFixture, CanonicalID: r.CanonicalID, Action: "split-title",
					Before: titleEmployerState{Title: r.Title, IssuingEntity: r.IssuingEntity},
					After:  titleEmployerState{Title: title, IssuingEntity: &employer},
					Reason: `the title held "role at employer" and the employer was missing or the title again`,
				})
				if err != nil || !owned {
					return err
				}
				res := tx.Exec(`UPDATE opportunities
					SET title = ?, issuing_entity = ?, updated_at = now()
					WHERE canonical_id = ? AND title = ? AND issuing_entity IS NOT DISTINCT FROM ?`,
					title, employer, r.CanonicalID, r.Title, r.IssuingEntity)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					// Changed since it was read: give the claim back for the next run.
					return errRowMoved
				}
				did = true
				return nil
			})
			switch {
			case errors.Is(err, errRowMoved):
			case err != nil:
				return changed, fmt.Errorf("split %s: %w", r.CanonicalID, err)
			case did:
				changed++
			}
		}
	}
}

// errRowMoved rolls back a claim whose row changed after it was read.
var errRowMoved = errors.New("catalogfix: row changed since it was read")
