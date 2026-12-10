//go:build integration

package catalogfix_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type visibility struct {
	Hidden       bool
	HiddenReason *string
}

func TestRun_HidesProcurementNoticesStoredAsJobs(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	insert := func(id, kind, title string, hidden bool, reason string) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, hidden, hidden_reason, attributes)
			VALUES ($1::text, 'slug-'||$1::text, $2, $3, 'https://reliefweb.int/job/'||$1::text, $4, NULLIF($5::text, ''),'{"categories":["other"]}')`,
			id, kind, title, hidden, reason)
		require.NoError(t, err)
	}
	insert("rfq", "job", "Request for Quotations: Premises Insurance Service for ILO Offices in Iraq", false, "")
	insert("rfp", "job", "RFP - Endline evaluation", false, "")
	insert("itb", "job", "INVITATION TO BID: Construction of boreholes", false, "")
	insert("eoi", "job", "Expression of Interest &amp; Roster: translators", false, "")
	insert("cft", "job", "Call for Tenders – vehicle hire", false, "")
	// Jobs about tenders are jobs.
	insert("writer", "job", "RFP Writer", false, "")
	insert("officer", "job", "Procurement Officer (RFQs and tenders)", false, "")
	// A tender is where a procurement notice belongs.
	insert("tender", "tender", "Request for Quotation: Supply of ICT equipment", false, "")
	// Already hidden by a moderator: left as the moderator left it.
	insert("mod", "job", "RFQ: printing", true, "admin: spam")

	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 5, rep.ProcurementNotices)

	vis := func(id string) visibility {
		t.Helper()
		var v visibility
		require.NoError(t, g.Raw(`SELECT hidden, hidden_reason FROM opportunities WHERE canonical_id = ?`, id).Scan(&v).Error)
		return v
	}
	for _, id := range []string{"rfq", "rfp", "itb", "eoi", "cft"} {
		v := vis(id)
		require.True(t, v.Hidden, id)
		require.NotNil(t, v.HiddenReason, id)
		require.Equal(t, catalogfix.ProcurementHiddenReason, *v.HiddenReason, id)
	}
	for _, id := range []string{"writer", "officer", "tender"} {
		require.False(t, vis(id).Hidden, id)
	}
	require.Equal(t, "admin: spam", *vis("mod").HiddenReason)

	// Every hide is in the repair log, with the row as it was.
	var logged []catalogfix.RepairRecord
	require.NoError(t, g.Where("fixture = ?", catalogfix.ProcurementFixture).Order("canonical_id").Find(&logged).Error)
	require.Len(t, logged, 5)
	require.Equal(t, "cft", logged[0].CanonicalID)
	require.Equal(t, "hide", logged[0].Action)
	require.JSONEq(t, `{"kind":"job","title":"Call for Tenders – vehicle hire","hidden":false}`, string(logged[0].Before))
	require.JSONEq(t, `{"hidden":true,"hidden_reason":"`+catalogfix.ProcurementHiddenReason+`"}`, string(logged[0].After))

	// Idempotent: a second run changes nothing.
	rep, err = catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Zero(t, rep.ProcurementNotices)

	// A moderator who unhides one is not overruled by the next setup Job.
	require.NoError(t, g.Exec(`UPDATE opportunities SET hidden = false, hidden_reason = NULL WHERE canonical_id = 'rfq'`).Error)
	rep, err = catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Zero(t, rep.ProcurementNotices)
	require.False(t, vis("rfq").Hidden)
}
