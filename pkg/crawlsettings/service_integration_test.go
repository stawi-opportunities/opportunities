//go:build integration

package crawlsettings_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	cs "github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func setup(t *testing.T) (context.Context, func(context.Context, bool) *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	return ctx, func(context.Context, bool) *gorm.DB { return g }
}

func TestServiceSetAuditsAndHotReloads(t *testing.T) {
	ctx, db := setup(t)
	svc := cs.NewService(cs.NewRepository(db))
	audit := adminaudit.NewRepository(db)
	p := cs.NewProvider(cs.NewRepository(db), cs.WithLookupEnv(func(string) (string, bool) { return "", false }))
	require.NoError(t, p.Refresh(ctx))
	require.Equal(t, 25, p.Int(cs.KeyHowToApplyBackfillLimit))

	// Validation: out of range, wrong type, unknown key.
	_, err := svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "500", ActorID: "op1"})
	require.ErrorIs(t, err, cs.ErrInvalidValue)
	_, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "lots", ActorID: "op1"})
	require.ErrorIs(t, err, cs.ErrInvalidValue)
	_, err = svc.Set(ctx, cs.SetRequest{Key: "crawl.respect_robots", Value: "false", ActorID: "op1"})
	require.ErrorIs(t, err, cs.ErrUnknownKey, "robots handling is not a setting")
	// No actor: nothing is written (the audit row is mandatory).
	_, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "50"})
	require.ErrorIs(t, err, adminaudit.ErrNoActor)

	row, err := svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "50", ExpectedVersion: 0, ActorID: "op1", Reason: "drain"})
	require.NoError(t, err)
	require.Equal(t, 1, row.Version)

	// A stale write is refused and changes nothing.
	_, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "60", ExpectedVersion: 0, ActorID: "op2"})
	require.ErrorIs(t, err, cs.ErrVersionConflict)
	row, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "60", ExpectedVersion: 1, ActorID: "op2"})
	require.NoError(t, err)
	require.Equal(t, 2, row.Version)

	// Hot reload: the consumer sees the new value after a refresh.
	require.NoError(t, p.Refresh(ctx))
	require.Equal(t, 60, p.Int(cs.KeyHowToApplyBackfillLimit))

	// Audit trail: who, what, old -> new.
	entries, err := audit.List(ctx, adminaudit.Filter{ResourceType: "setting", ResourceID: cs.KeyHowToApplyBackfillLimit})
	require.NoError(t, err)
	require.Len(t, entries, 2)
	latest := entries[0]
	require.Equal(t, "op2", latest.ActorID)
	require.Equal(t, "setting.update", latest.Action)
	var before, after struct {
		Value   string `json:"value"`
		Version int    `json:"version"`
	}
	require.NoError(t, json.Unmarshal(latest.Before, &before))
	require.NoError(t, json.Unmarshal(latest.After, &after))
	require.Equal(t, "50", before.Value)
	require.Equal(t, "60", after.Value)
	require.Equal(t, 2, after.Version)
	require.Nil(t, entries[1].Before, "the first override had no previous value")
	require.Equal(t, "drain", entries[1].Reason)

	// Reset removes the override and is audited.
	require.NoError(t, svc.Reset(ctx, cs.ResetRequest{Key: cs.KeyHowToApplyBackfillLimit, ExpectedVersion: 2, ActorID: "op1"}))
	require.NoError(t, p.Refresh(ctx))
	require.Equal(t, 25, p.Int(cs.KeyHowToApplyBackfillLimit))
	entries, err = audit.List(ctx, adminaudit.Filter{Action: "setting.reset"})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Nil(t, entries[0].After)

	// No ABA after a reset: the version keeps rising, so a writer holding a
	// version from before the reset conflicts instead of overwriting.
	views, err := svc.List(ctx)
	require.NoError(t, err)
	for _, v := range views {
		if v.Key == cs.KeyHowToApplyBackfillLimit {
			require.Nil(t, v.Override)
			require.Equal(t, 3, v.Version)
		}
	}
	_, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "70", ExpectedVersion: 1, ActorID: "op1"})
	require.ErrorIs(t, err, cs.ErrVersionConflict)
	_, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "70", ExpectedVersion: 0, ActorID: "op1"})
	require.ErrorIs(t, err, cs.ErrVersionConflict)
	row, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "70", ExpectedVersion: 3, ActorID: "op1"})
	require.NoError(t, err)
	require.Equal(t, 4, row.Version)
	require.NoError(t, p.Refresh(ctx))
	require.Equal(t, 70, p.Int(cs.KeyHowToApplyBackfillLimit))
}

// Two first writes racing: one wins, the other gets a conflict (not a 500).
func TestServiceConcurrentFirstWrites(t *testing.T) {
	ctx, db := setup(t)
	svc := cs.NewService(cs.NewRepository(db))
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			_, err := svc.Set(ctx, cs.SetRequest{Key: cs.KeyCrawlOverdueBatch, Value: "30", ExpectedVersion: 0, ActorID: "op"})
			errs <- err
		}()
	}
	ok := 0
	for i := 0; i < 8; i++ {
		err := <-errs
		if err == nil {
			ok++
			continue
		}
		require.ErrorIs(t, err, cs.ErrVersionConflict)
	}
	require.Equal(t, 1, ok)
}

func TestServiceConfirmSwitches(t *testing.T) {
	ctx, db := setup(t)
	svc := cs.NewService(cs.NewRepository(db))
	_, err := svc.Set(ctx, cs.SetRequest{Key: cs.KeyReconcileMode, Value: "dry_run", ActorID: "op1"})
	require.ErrorIs(t, err, cs.ErrConfirmRequired)
	views, err := svc.List(ctx)
	require.NoError(t, err)
	for _, v := range views {
		if v.Key == cs.KeyReconcileMode {
			require.Nil(t, v.Override, "an unconfirmed switch writes nothing")
		}
	}
	_, err = svc.Set(ctx, cs.SetRequest{Key: cs.KeyReconcileMode, Value: "dry_run", ActorID: "op1", Confirmed: true})
	require.NoError(t, err)
	err = svc.Reset(ctx, cs.ResetRequest{Key: cs.KeyReconcileMode, ExpectedVersion: 1, ActorID: "op1"})
	require.True(t, errors.Is(err, cs.ErrConfirmRequired))
}

// A surface applying a consumer's rule uses what the consumer reports, else
// the stored override, else the default.
func TestComponentValue(t *testing.T) {
	ctx, db := setup(t)
	repo := cs.NewRepository(db)
	require.Equal(t, "0.8", repo.ComponentValue(ctx, cs.ComponentCrawler, cs.KeyRecipePassThreshold))
	_, err := cs.NewService(repo).Set(ctx, cs.SetRequest{Key: cs.KeyRecipePassThreshold, Value: "0.9", ActorID: "op"})
	require.NoError(t, err)
	require.Equal(t, "0.9", repo.ComponentValue(ctx, cs.ComponentCrawler, cs.KeyRecipePassThreshold))
	require.NoError(t, repo.Report(ctx, cs.ComponentCrawler, "pod-1", map[string]string{cs.KeyRecipePassThreshold: "0.7"}, time.Now()))
	require.Equal(t, "0.7", repo.ComponentValue(ctx, cs.ComponentCrawler, cs.KeyRecipePassThreshold),
		"the crawler runs 0.7 (its env, read at start-up) until it restarts")
}

// Concurrent updates based on the same version: one wins, the rest get a
// version conflict instead of silently overwriting each other.
func TestServiceConcurrentUpdatesVersionCompareAndSet(t *testing.T) {
	ctx, db := setup(t)
	svc := cs.NewService(cs.NewRepository(db))
	_, err := svc.Set(ctx, cs.SetRequest{Key: cs.KeyHowToApplyBackfillLimit, Value: "25", ActorID: "seed"})
	require.NoError(t, err)

	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := svc.Set(ctx, cs.SetRequest{
				Key: cs.KeyHowToApplyBackfillLimit, Value: fmt.Sprintf("%d", 30+i),
				ExpectedVersion: 1, ActorID: fmt.Sprintf("op%d", i),
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	ok, conflicts := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, cs.ErrVersionConflict):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	require.Equal(t, 1, ok)
	require.Equal(t, callers-1, conflicts)
	rows, err := cs.NewRepository(db).All(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 2, rows[0].Version)
}
