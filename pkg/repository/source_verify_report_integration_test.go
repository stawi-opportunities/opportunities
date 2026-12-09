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

// A verification never un-pauses or re-enables a source. A board whose terms
// once kept it out (Jobberman) is verified like any other: its report is
// stored, and its pause is kept.
func TestSaveVerificationReport_KeepsStops(t *testing.T) {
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
	require.NotNil(t, row.LastVerifiedAt, "terms no longer gate crawling: the report is stored")
}

// A status change by an operator (pause, resume, stop, start) clears the
// waiting state, so a stale wait never counts toward parking; the
// crawler's own active/degraded moves keep it.
func TestStatusTransitionsClearTheWait(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	s := &domain.Source{Type: domain.SourceGenericHTML, BaseURL: "https://wait.example.com", Status: domain.SourceActive, Kinds: pq.StringArray{"job"}}
	_, err := repo.InsertIfAbsent(ctx, s)
	require.NoError(t, err)
	row, err := repo.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://wait.example.com")
	require.NoError(t, err)
	since := time.Now().Add(-20 * 24 * time.Hour)
	wait := func() { require.NoError(t, repo.SetWaiting(ctx, row.ID, &since, "opted_out")) }
	waiting := func() bool {
		got, err := repo.GetByID(ctx, row.ID)
		require.NoError(t, err)
		return got.WaitingSince != nil || got.WaitingState != ""
	}

	wait()
	moved, err := repo.TransitionStatus(ctx, row.ID, []domain.SourceStatus{domain.SourceActive}, domain.SourceDegraded)
	require.NoError(t, err)
	require.True(t, moved)
	require.True(t, waiting(), "the crawler's degrade keeps the wait")

	steps := []struct {
		name   string
		change func() error
	}{
		{"pause", func() error { return repo.PauseSource(ctx, row.ID) }},
		{"resume", func() error {
			_, err := repo.TransitionStatus(ctx, row.ID, []domain.SourceStatus{domain.SourcePaused}, domain.SourceActive)
			return err
		}},
		{"stop", func() error { return repo.StopSource(ctx, row.ID, "op", time.Now()) }},
		{"start", func() error { return repo.StartSource(ctx, row.ID) }},
		{"set", func() error { return repo.SetStatus(ctx, row.ID, domain.SourcePaused) }},
		{"enable", func() error { return repo.EnableSource(ctx, row.ID) }},
	}
	for _, st := range steps {
		name, change := st.name, st.change
		wait()
		require.NoError(t, change(), name)
		require.False(t, waiting(), "%s must clear the wait", name)
	}
}

// BumpUnproductive counts each crawl.page.completed event once: a
// redelivery of the same event changes nothing.
func TestBumpUnproductiveIsIdempotentPerEvent(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	inserted, err := repo.InsertIfAbsent(ctx, &domain.Source{Type: domain.SourceGenericHTML,
		BaseURL: "https://bump.example.com", Status: domain.SourceActive, Kinds: pq.StringArray{"job"}})
	require.NoError(t, err)
	require.True(t, inserted)
	row, err := repo.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://bump.example.com")
	require.NoError(t, err)

	for _, step := range []struct {
		event  string
		bumped bool
		runs   int
	}{{"ev-1", true, 1}, {"ev-1", false, 1}, {"ev-2", true, 2}, {"ev-2", false, 2}} {
		bumped, err := repo.BumpUnproductive(ctx, row.ID, step.event)
		require.NoError(t, err)
		require.Equal(t, step.bumped, bumped, step.event)
		got, err := repo.GetByID(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, step.runs, got.UnproductiveRuns, step.event)
	}
}
