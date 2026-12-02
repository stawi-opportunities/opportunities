//go:build integration

package chatfix_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/migrate"
	"github.com/stawi-opportunities/opportunities/pkg/chatfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The fixture runs where the setup Job runs it: on the matching service's
// Frame pool after migrate.Run, under the system principal, in a secure
// tenancy mode that refuses claimless statements.
func TestRun_RepairsSideChatResidueOnTheSetupJobPool(t *testing.T) {
	t.Setenv("FRAME_TENANCY_SECURITY_MODE", "hybrid")
	ctx := context.Background()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)

	var cfg candidatesconfig.CandidatesConfig
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join(filepath.Dir(file), "..", "..", "apps", "matching", "migrations", "0001")
	cfg.DoSetup = true

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("chatfix-setup-test"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)
	require.NoError(t, migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	fixCtx := migrate.SystemScope(ctx, "chat data fixture")
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(fixCtx, false)

	polluted, _ := json.Marshal(map[string]any{
		"step":   1,
		"fields": map[string]any{"extra_info": listing, "target_job_title": "Analyst"},
		"messages": []map[string]any{
			{"role": "assistant", "content": "You're viewing Job 1 at A."},
			{"role": "assistant", "content": "You're viewing Job 2 at B."},
			{"role": "assistant", "content": "You're viewing Job 3 at C."},
			{"role": "user", "content": "Analyst roles please"},
		},
	})
	clean := `{"step": 1, "fields": {"extra_info": "CURRICULUM VITAE\nJane"}}`
	for id, draft := range map[string]string{"cand_polluted": string(polluted), "cand_clean": clean} {
		require.NoError(t, db.Exec(`INSERT INTO candidate_profiles (id, profile_id, onboarding_draft)
			VALUES (?, ?, ?::jsonb)`, id, "p_"+id, draft).Error)
	}
	qual := "## Qualifications\n" + listing
	require.NoError(t, db.Exec(`INSERT INTO candidate_placement_profiles (candidate_id, summary_text, qualifications_text)
		VALUES ('cand_polluted', ?, ?), ('cand_clean', 'keep', '## Qualifications\nCURRICULUM VITAE')`,
		"# Matching persona v1\n\n"+qual, qual).Error)

	rep, err := chatfix.Run(fixCtx, db)
	require.NoError(t, err)
	require.Equal(t, chatfix.Report{Drafts: 1, Placements: 1}, rep)

	var draft string
	require.NoError(t, db.Raw(`SELECT onboarding_draft::text FROM candidate_profiles WHERE id = 'cand_polluted'`).Scan(&draft).Error)
	require.NotContains(t, draft, "CURRENT LISTING")
	require.NotContains(t, draft, "You're viewing")
	require.Contains(t, draft, "Analyst roles please")
	require.Contains(t, draft, `"target_job_title": "Analyst"`)

	var q, s string
	require.NoError(t, db.Raw(`SELECT qualifications_text FROM candidate_placement_profiles WHERE candidate_id = 'cand_polluted'`).Scan(&q).Error)
	require.NoError(t, db.Raw(`SELECT summary_text FROM candidate_placement_profiles WHERE candidate_id = 'cand_polluted'`).Scan(&s).Error)
	require.Equal(t, "## Qualifications\n(CV not yet provided)", q)
	require.NotContains(t, s, "CURRENT LISTING")

	var cleanDraft string
	require.NoError(t, db.Raw(`SELECT onboarding_draft::text FROM candidate_profiles WHERE id = 'cand_clean'`).Scan(&cleanDraft).Error)
	require.Contains(t, cleanDraft, "CURRICULUM VITAE")

	var queued []string
	require.NoError(t, db.Raw(`SELECT candidate_id FROM placement_reembed_outbox WHERE status = 'pending'`).Scan(&queued).Error)
	require.Equal(t, []string{"cand_polluted"}, queued, "the reset persona's vector is queued for a rebuild")

	rep, err = chatfix.Run(fixCtx, db)
	require.NoError(t, err)
	require.Equal(t, chatfix.Report{}, rep, "a second run changes nothing")
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM placement_reembed_outbox`).Scan(&n).Error)
	require.EqualValues(t, 1, n, "and queues nothing more")
}
