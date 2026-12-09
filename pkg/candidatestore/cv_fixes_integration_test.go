//go:build integration

package candidatestore_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
)

func cvFixesRepo(t *testing.T) (candidatestore.CVFixesRepository, context.Context) {
	t.Helper()
	db, ctx := setupDB(t)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	return candidatestore.NewCVFixesRepository(func(context.Context, bool) *gorm.DB { return g }), ctx
}

func fix(id string) candidatestore.CVFix {
	return candidatestore.CVFix{ID: id, Title: "title " + id, Impact: "high", Category: "ats", Why: "why " + id}
}

func TestCVFixes_LatestIsNilBeforeAnyFixes(t *testing.T) {
	repo, ctx := cvFixesRepo(t)
	got, err := repo.Latest(ctx, "cand-none")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestCVFixes_SaveKeepsTheNewestCVVersion(t *testing.T) {
	type save struct {
		version int
		fixes   []candidatestore.CVFix
		stored  bool
	}
	cases := []struct {
		name        string
		saves       []save
		wantVersion int
		wantIDs     []string
	}{
		{
			name:        "first save is stored with every field",
			saves:       []save{{1, []candidatestore.CVFix{fix("a"), fix("b")}, true}},
			wantVersion: 1, wantIDs: []string{"a", "b"},
		},
		{
			name:        "a newer CV replaces the fixes",
			saves:       []save{{1, []candidatestore.CVFix{fix("a")}, true}, {2, []candidatestore.CVFix{fix("c")}, true}},
			wantVersion: 2, wantIDs: []string{"c"},
		},
		{
			name:        "a late older event is ignored",
			saves:       []save{{3, []candidatestore.CVFix{fix("new")}, true}, {2, []candidatestore.CVFix{fix("old")}, false}},
			wantVersion: 3, wantIDs: []string{"new"},
		},
		{
			name:        "redelivery of the same version is idempotent",
			saves:       []save{{2, []candidatestore.CVFix{fix("a")}, true}, {2, []candidatestore.CVFix{fix("a")}, true}},
			wantVersion: 2, wantIDs: []string{"a"},
		},
		{
			name: "an empty redelivery (generator outage) does not wipe the same version's fixes",
			saves: []save{
				{2, []candidatestore.CVFix{fix("a")}, true},
				{2, nil, false},
			},
			wantVersion: 2, wantIDs: []string{"a"},
		},
		{
			name: "a newer CV with no fixes clears the old CV's fixes",
			saves: []save{
				{1, []candidatestore.CVFix{fix("a")}, true},
				{2, nil, true},
			},
			wantVersion: 2, wantIDs: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, ctx := cvFixesRepo(t)
			for i, s := range tc.saves {
				stored, err := repo.Save(ctx, "cand-1", s.version, s.fixes, "model-x")
				require.NoError(t, err, "save %d", i)
				require.Equal(t, s.stored, stored, "save %d stored", i)
			}
			got, err := repo.Latest(ctx, "cand-1")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, tc.wantVersion, got.CVVersion)
			ids := []string{}
			for _, f := range got.Fixes {
				ids = append(ids, f.ID)
			}
			require.Equal(t, tc.wantIDs, ids)
			require.Equal(t, len(tc.wantIDs), got.FixCount)
		})
	}
}

func TestCVFixes_RoundTripsEveryFieldAndIsolatesCandidates(t *testing.T) {
	repo, ctx := cvFixesRepo(t)
	full := candidatestore.CVFix{
		ID: "add-keywords", Title: "Add missing keywords: triage", Impact: "medium", Category: "keywords",
		Why: "Employers search for these words.", Rewrite: "Triage nurse with eight years on surgical wards.",
		Suggestions: []string{"triage", "wound care"},
	}
	_, err := repo.Save(ctx, "cand-a", 4, []candidatestore.CVFix{full}, "model-x")
	require.NoError(t, err)
	_, err = repo.Save(ctx, "cand-b", 1, []candidatestore.CVFix{fix("b")}, "model-y")
	require.NoError(t, err)

	a, err := repo.Latest(ctx, "cand-a")
	require.NoError(t, err)
	require.Equal(t, []candidatestore.CVFix{full}, a.Fixes)
	require.Equal(t, "model-x", a.ModelVersion)

	b, err := repo.Latest(ctx, "cand-b")
	require.NoError(t, err)
	require.Equal(t, "b", b.Fixes[0].ID)
	require.Equal(t, 1, b.CVVersion)
}

func TestCVFixes_RejectsAMissingCandidate(t *testing.T) {
	repo, ctx := cvFixesRepo(t)
	_, err := repo.Save(ctx, "", 1, []candidatestore.CVFix{fix("a")}, "")
	require.Error(t, err)
}

func TestCVFixes_ASoftDeletedRowComesBackWithNewFixes(t *testing.T) {
	db, ctx := setupDB(t)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	repo := candidatestore.NewCVFixesRepository(func(context.Context, bool) *gorm.DB { return g })
	_, err = repo.Save(ctx, "cand-del", 5, []candidatestore.CVFix{fix("old")}, "")
	require.NoError(t, err)
	require.NoError(t, g.Where("candidate_id = ?", "cand-del").Delete(&candidatestore.CVFixesRecord{}).Error)

	stored, err := repo.Save(ctx, "cand-del", 1, []candidatestore.CVFix{fix("new")}, "")
	require.NoError(t, err)
	require.True(t, stored)
	got, err := repo.Latest(ctx, "cand-del")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "new", got.Fixes[0].ID)
	require.Equal(t, 1, got.CVVersion)
}
