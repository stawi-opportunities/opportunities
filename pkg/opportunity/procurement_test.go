package opportunity

import (
	"regexp"
	"strings"
	"testing"
)

func TestIsProcurementNotice(t *testing.T) {
	cases := []struct {
		title string
		want  bool
	}{
		// The ReliefWeb listing the audit found, and its siblings.
		{"Request for Quotations: Premises Insurance Service for ILO Offices in Iraq", true},
		{"REQUEST FOR QUOTATION - Supply of office furniture", true},
		{"request for proposal for a baseline survey", true},
		{"Request for Proposals (RFP): Endline Evaluation", true},
		{"RFQ: Supply and delivery of laptops", true},
		{"RFQ-2026-014 Printing services", true},
		{"rfp for audit services", true},
		{"Invitation to Bid - Construction of boreholes", true},
		{"Expression of Interest: Roster of translators", true},
		{"EXPRESSION OF INTEREST (EOI) for consultancy firms", true},
		{"Call for Tender: Vehicle hire", true},
		{"Call for Proposals – Youth livelihoods grants", true},
		{"  “Request for Quotation” fuel supply", true},
		{"Request for Quotation &amp; Proposal: catering", true},
		// Jobs.
		{"Procurement Officer", false},
		{"Senior Procurement Specialist (Tenders and RFQs)", false},
		{"RFP Writer", false},
		{"RFQ Analyst - Supply Chain", false},
		{"RFP Manager", false},
		{"Proposal Writer", false},
		{"Bid Manager", false},
		{"Request Fulfilment Analyst", false},
		{"RFQs Coordinator", false},
		{"RFPartner Success Lead", false},
		{"Call Centre Agent", false},
		{"Interest Rate Analyst", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsProcurementNotice(c.title); got != c.want {
			t.Errorf("IsProcurementNotice(%q) = %v, want %v", c.title, got, c.want)
		}
	}
}

// The backfill selects candidates in PostgreSQL with the same pattern; its
// Go form must be a valid RE2 expression with the PostgreSQL-only word end
// (\M) translated.
func TestProcurementNoticePatternIsPortable(t *testing.T) {
	if strings.Contains(procurementNoticeRE.String(), `\M`) {
		t.Fatalf("Go pattern still holds the PostgreSQL word end: %s", procurementNoticeRE)
	}
	if _, err := regexp.Compile(`(?i)` + strings.ReplaceAll(ProcurementNoticePattern, `\M`, `\b`)); err != nil {
		t.Fatal(err)
	}
}
