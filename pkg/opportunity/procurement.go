package opportunity

import (
	"regexp"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// ProcurementNoticePattern matches the start of a procurement notice's
// title: an organisation buying goods or services (a tender), not hiring.
// Boards such as ReliefWeb publish these as jobs ("Request for Quotations:
// premises insurance for ILO offices in Iraq"). It is written for both Go
// (RE2) and PostgreSQL (ARE), so the catalog backfill selects with the same
// rule ingest applies.
const ProcurementNoticePattern = `^\W*(request\s+for\s+(quotation|proposal)|rfq\M|rfp\M|invitation\s+to\s+bid|expression\s+of\s+interest|call\s+for\s+(tender|proposal))`

var (
	procurementNoticeRE = regexp.MustCompile(`(?i)` + strings.ReplaceAll(ProcurementNoticePattern, `\M`, `\b`))
	// procurementRoleRE: "RFP Writer", "RFQ Analyst" are jobs about
	// handling tenders, not tenders.
	procurementRoleRE = regexp.MustCompile(`(?i)^\W*(rfq|rfp)s?\s+(manager|writer|analyst|specialist|coordinator|lead|engineer|associate|director|executive|officer|team)\b`)
)

// IsProcurementNotice reports whether a listing titled title is a
// procurement notice (request for quotation or proposal, RFQ, RFP,
// invitation to bid, expression of interest, call for tender or proposal)
// rather than a job. Entities are decoded and case is ignored.
func IsProcurementNotice(title string) bool {
	t := domain.DecodeEntities(title)
	return procurementNoticeRE.MatchString(t) && !procurementRoleRE.MatchString(t)
}
