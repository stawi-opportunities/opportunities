//go:build integration

package repository_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func setupCandidateDB(t *testing.T) (*gorm.DB, *sql.DB, context.Context) {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	return g, sqlDB, ctx
}

// insertCandidate inserts a minimal candidate row using raw SQL.
func insertCandidate(t *testing.T, ctx context.Context, db *sql.DB, id string) {
	t.Helper()
	_, err := db.ExecContext(ctx,
		`INSERT INTO candidate_profiles (id) VALUES ($1)`,
		id,
	)
	require.NoError(t, err)
}

func TestCandidateRepository_OnboardingDraft_RoundTrip(t *testing.T) {
	g, sqlDB, ctx := setupCandidateDB(t)
	repo := repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })

	insertCandidate(t, ctx, sqlDB, "cand_draft_a")

	// Fresh candidate has an empty draft.
	got, err := repo.GetOnboardingDraft(ctx, "cand_draft_a")
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(got))

	// Write a draft, read it back identically.
	draft := json.RawMessage(`{"step":2,"fields":{"target_job_title":"Backend Engineer"}}`)
	require.NoError(t, repo.SetOnboardingDraft(ctx, "cand_draft_a", draft))
	got, err = repo.GetOnboardingDraft(ctx, "cand_draft_a")
	require.NoError(t, err)
	require.JSONEq(t, string(draft), string(got))

	// Clear resets to {}.
	require.NoError(t, repo.ClearOnboardingDraft(ctx, "cand_draft_a"))
	got, err = repo.GetOnboardingDraft(ctx, "cand_draft_a")
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(got))
}

func TestCandidateRepository_OnboardingDraft_UnknownCandidateReturnsEmpty(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })

	got, err := repo.GetOnboardingDraft(ctx, "cand_nonexistent")
	require.NoError(t, err, "GetOnboardingDraft must not 500 on unknown candidate; the wizard treats that as 'fresh user'")
	require.JSONEq(t, `{}`, string(got))
}

func TestCandidateRepository_OnboardingDraft_LazyCreate(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })

	// SetOnboardingDraft on a non-existent candidate must lazy-create the row
	// and store the draft rather than silently dropping it.
	draft := json.RawMessage(`{"step":1,"fields":{"target_job_title":"DevOps Engineer"}}`)
	require.NoError(t, repo.SetOnboardingDraft(ctx, "cand_lazy", draft))

	got, err := repo.GetOnboardingDraft(ctx, "cand_lazy")
	require.NoError(t, err)
	require.JSONEq(t, string(draft), string(got))
}

func TestCandidateRepository_Transaction_DraftClearedOnCommit(t *testing.T) {
	g, sqlDB, ctx := setupCandidateDB(t)
	repo := repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })

	insertCandidate(t, ctx, sqlDB, "cand_txn")
	require.NoError(t, repo.SetOnboardingDraft(ctx, "cand_txn", json.RawMessage(`{"step":3,"fields":{"plan":"pro"}}`)))

	err := repo.Transaction(ctx, func(tx *repository.CandidateRepository) error {
		return tx.ClearOnboardingDraft(ctx, "cand_txn")
	})
	require.NoError(t, err)

	got, err := repo.GetOnboardingDraft(ctx, "cand_txn")
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(got))
}

func TestCandidateRepository_Transaction_DraftSurvivesOnRollback(t *testing.T) {
	g, sqlDB, ctx := setupCandidateDB(t)
	repo := repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })

	insertCandidate(t, ctx, sqlDB, "cand_txn2")
	require.NoError(t, repo.SetOnboardingDraft(ctx, "cand_txn2", json.RawMessage(`{"step":2,"fields":{"target_job_title":"PM"}}`)))

	_ = repo.Transaction(ctx, func(tx *repository.CandidateRepository) error {
		require.NoError(t, tx.ClearOnboardingDraft(ctx, "cand_txn2"))
		return errors.New("force rollback")
	})

	got, err := repo.GetOnboardingDraft(ctx, "cand_txn2")
	require.NoError(t, err)
	require.JSONEq(t, `{"step":2,"fields":{"target_job_title":"PM"}}`, string(got))
}

// The primary read and the compare-and-set address the same row as
// GetOnboardingDraft: the live row whose profile_id matches, ahead of a
// legacy row whose id is that value, and never a soft-deleted row.
func TestCandidateRepository_DraftPrimaryAndCASPickTheSameRow(t *testing.T) {
	g, sqlDB, ctx := setupCandidateDB(t)
	repo := repository.NewCandidateRepository(func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) })
	const pid = "prof_1"
	// A legacy row keyed by the profile id itself, a soft-deleted row with
	// the profile_id, and the live row with the profile_id.
	_, err := sqlDB.ExecContext(ctx, `
		INSERT INTO candidate_profiles (id, profile_id, onboarding_draft) VALUES ($1, '', '{"who":"legacy"}');
	`, pid)
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `
		INSERT INTO candidate_profiles (id, profile_id, onboarding_draft, deleted_at)
		VALUES ('cand_deleted', $1, '{"who":"deleted"}', now());
	`, pid)
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `
		INSERT INTO candidate_profiles (id, profile_id, onboarding_draft) VALUES ('cand_live', $1, '{"who":"live"}');
	`, pid)
	require.NoError(t, err)

	replica, err := repo.GetOnboardingDraft(ctx, pid)
	require.NoError(t, err)
	primary, err := repo.GetOnboardingDraftPrimary(ctx, pid)
	require.NoError(t, err)
	require.JSONEq(t, `{"who":"live"}`, string(replica))
	require.JSONEq(t, string(replica), string(primary))

	ok, err := repo.CompareAndSetOnboardingDraft(ctx, pid, primary, []byte(`{"who":"live","n":2}`))
	require.NoError(t, err)
	require.True(t, ok)
	for id, want := range map[string]string{
		"cand_live":    `{"who":"live","n":2}`,
		pid:            `{"who":"legacy"}`,
		"cand_deleted": `{"who":"deleted"}`,
	} {
		var got string
		require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT onboarding_draft::text FROM candidate_profiles WHERE id = $1`, id).Scan(&got))
		require.JSONEq(t, want, got, "row %s", id)
	}
}
