//go:build integration

package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// A verification never un-pauses or re-enables a source, and never
// touches a board whose terms forbid crawling.
func TestSaveVerificationReport_KeepsStopsAndSkipsTermsForbiddenBoards(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	mk := func(url string, st domain.SourceStatus) *domain.Source {
		s := &domain.Source{Type: domain.SourceGenericHTML, BaseURL: url, Status: st, Kinds: pq.StringArray{"job"}}
		inserted, err := repo.InsertIfAbsent(ctx, s)
		require.NoError(t, err)
		require.True(t, inserted)
		row, err := repo.GetByTypeAndURL(ctx, domain.SourceGenericHTML, url)
		require.NoError(t, err)
		return row
	}
	pending := mk("https://pending.example.com", domain.SourcePending)
	paused := mk("https://paused.example.com", domain.SourcePaused)
	disabled := mk("https://disabled.example.com", domain.SourceDisabled)
	jobberman := mk("https://www.jobberman.com", domain.SourcePaused)

	report := &domain.VerificationReport{URLValid: true}
	at := time.Now().UTC()
	for _, s := range []*domain.Source{pending, paused, disabled, jobberman} {
		require.NoError(t, repo.SaveVerificationReport(ctx, s.ID, report, domain.SourceActive, at))
	}

	for id, want := range map[string]domain.SourceStatus{
		pending.ID: domain.SourceActive, paused.ID: domain.SourcePaused,
		disabled.ID: domain.SourceDisabled, jobberman.ID: domain.SourcePaused,
	} {
		row, err := repo.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, want, row.Status, row.BaseURL)
	}
	row, err := repo.GetByID(ctx, jobberman.ID)
	require.NoError(t, err)
	require.Nil(t, row.LastVerifiedAt, "a terms-forbidden board is not touched at all")
}
