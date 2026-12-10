//go:build integration

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// A reviewed release re-queues the parked reconcile it names with the
// breaker bypassed, once, with an audit row; anything that is not a parked
// reconcile of the listed source is left alone.
func TestApplyReleasedReconciles_ReleasesAReviewedParkedReconcileOnce(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	audit := adminaudit.NewRepository(db)

	cutoff := time.Date(2026, 12, 7, 1, 51, 39, 0, time.UTC)
	note := "parked: would deactivate 10 of 22 active listings"
	cmd := func(id, source, status, outcome string) *jobqueue.CatalogCommandRecord {
		return &jobqueue.CatalogCommandRecord{ID: id, Kind: jobqueue.CommandReconcileSource, SourceID: source,
			CutoffAt: &cutoff, RunID: "run", Status: status, Outcome: outcome, LastError: &note, Attempt: 1}
	}
	for _, c := range []*jobqueue.CatalogCommandRecord{
		cmd("parked-listed", "src-sasol", "dead", string(jobqueue.CommandParked)),
		cmd("parked-other-src", "src-other", "dead", string(jobqueue.CommandParked)),
		cmd("superseded-listed", "src-sasol", "superseded", string(jobqueue.CommandParked)),
		cmd("parked-unlisted", "src-sasol", "dead", string(jobqueue.CommandParked)),
		cmd("dead-not-parked", "src-sasol", "dead", ""), // retries exhausted, not the breaker
	} {
		require.NoError(t, g.Create(c).Error)
	}
	list := []jobqueue.ReleasedReconcile{
		{CommandID: "parked-listed", SourceID: "src-sasol", ReviewedAt: "2026-12-10", Reason: "filled at the origin"},
		{CommandID: "parked-other-src", SourceID: "src-sasol", ReviewedAt: "2026-12-10", Reason: "wrong source"},
		{CommandID: "superseded-listed", SourceID: "src-sasol", ReviewedAt: "2026-12-10", Reason: "no longer parked"},
		{CommandID: "missing", SourceID: "src-sasol", ReviewedAt: "2026-12-10", Reason: "no such command"},
		{CommandID: "dead-not-parked", SourceID: "src-sasol", ReviewedAt: "2026-12-10", Reason: "not parked"},
	}

	n, err := ApplyReleasedReconciles(ctx, db, list)
	require.NoError(t, err)
	require.Equal(t, 1, n)

	get := func(id string) jobqueue.CatalogCommandRecord {
		var r jobqueue.CatalogCommandRecord
		require.NoError(t, g.Where("id = ?", id).First(&r).Error)
		return r
	}
	rel := get("parked-listed")
	require.Equal(t, "pending", rel.Status)
	require.True(t, rel.Force, "breaker bypassed")
	require.Nil(t, rel.LastError)
	for id, want := range map[string]string{"parked-other-src": "dead", "superseded-listed": "superseded", "parked-unlisted": "dead", "dead-not-parked": "dead"} {
		r := get(id)
		require.Equal(t, want, r.Status, id)
		require.False(t, r.Force, id)
	}
	entries, err := audit.List(ctx, adminaudit.Filter{ActorID: ReconcileReleaseActor})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, ReconcileReleaseActor, entries[0].ActorID)
	require.Equal(t, "catalog_command.release", entries[0].Action)
	var before, after jobqueue.CatalogCommandView
	require.NoError(t, json.Unmarshal(entries[0].Before, &before))
	require.NoError(t, json.Unmarshal(entries[0].After, &after))
	require.Equal(t, "dead", before.Status)
	require.False(t, before.Force)
	require.Equal(t, "pending", after.Status)
	require.True(t, after.Force)
	require.Equal(t, "parked-listed", entries[0].ResourceID)
	require.Contains(t, entries[0].Reason, "filled at the origin")

	// Parked again later (say a later failure kills it): the release is not
	// applied a second time.
	require.NoError(t, g.Model(&jobqueue.CatalogCommandRecord{}).Where("id = ?", "parked-listed").
		Updates(map[string]any{"status": "dead", "force": false}).Error)
	n, err = ApplyReleasedReconciles(ctx, db, list)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, "dead", get("parked-listed").Status)
}
