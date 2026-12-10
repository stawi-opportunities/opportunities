package catalogfix

import (
	"errors"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

// ProcurementFixture names the backfill that takes procurement notices off
// the job board (catalog_repairs.fixture).
const ProcurementFixture = "procurement-notice-not-a-job/v1"

// ProcurementHiddenReason is the hidden_reason of a procurement notice
// stored as a job. It is not a system reason (jobqueue.systemHiddenReasons),
// so a crawl never unhides the row; a moderator can.
const ProcurementHiddenReason = "not a job: procurement notice"

// errRowMoved rolls back a claim whose row changed between the read and the
// write; the next setup Job looks at it again.
var errRowMoved = errors.New("catalogfix: row changed before it was hidden")

type procurementRow struct {
	CanonicalID string
	Title       string
}

// hideProcurementNotices hides live job rows whose title is a procurement
// notice (opportunity.IsProcurementNotice): ingest now rejects them
// (crawlaccept.ReasonProcurementNotice), and this takes down the ones older
// ingest stored, such as ReliefWeb's requests for quotation. Each hide is
// claimed in catalog_repairs in the same transaction, so a row is hidden at
// most once: a re-run changes nothing, and a moderator who unhides one is
// not overruled.
func hideProcurementNotices(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var rows []procurementRow
		if err := db.Raw(`SELECT canonical_id, title FROM opportunities
			WHERE canonical_id > ? AND kind = 'job' AND hidden = false AND title ~* ?
			ORDER BY canonical_id LIMIT ?`, after, opportunity.ProcurementNoticePattern, batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		for _, r := range rows {
			// The SQL pattern selects; the Go rule (with its role-word
			// exceptions: "RFP Writer" is a job) decides.
			if !opportunity.IsProcurementNotice(r.Title) {
				continue
			}
			hidden, err := hideProcurementNotice(db, r)
			if err != nil {
				return changed, err
			}
			if hidden {
				changed++
			}
		}
	}
}

func hideProcurementNotice(db *gorm.DB, r procurementRow) (bool, error) {
	hidden := false
	err := db.Transaction(func(tx *gorm.DB) error {
		claimed, err := Claim(tx, Repair{
			Fixture:     ProcurementFixture,
			CanonicalID: r.CanonicalID,
			Action:      "hide",
			Before:      map[string]any{"kind": "job", "title": r.Title, "hidden": false},
			After:       map[string]any{"hidden": true, "hidden_reason": ProcurementHiddenReason},
			Reason:      "a procurement notice (request for quotation or proposal, invitation to bid, expression of interest, call for tender) listed as a job",
		})
		if err != nil || !claimed {
			return err
		}
		res := tx.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = ?, updated_at = now()
			WHERE canonical_id = ? AND kind = 'job' AND hidden = false`, ProcurementHiddenReason, r.CanonicalID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errRowMoved
		}
		hidden = true
		return nil
	})
	if errors.Is(err, errRowMoved) {
		return false, nil
	}
	return hidden, err
}
