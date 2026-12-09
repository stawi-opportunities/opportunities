//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/setupmode"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

var errRollback = errors.New("rollback")

// H1: every crawl-database call the admin surface makes runs as the api's own
// restricted role (opportunities_api_crawl) with only the grants the setup
// applies. A store call that reaches a table without a grant fails here
// (SQLSTATE 42501) before it fails in production.
func TestAdminStoreCallsRunAsTheAPIRole(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")

	// Crawl database through the crawler's real setup migrate, with the
	// role provisioned first (as the deployment does).
	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("api-role-grants"), frame.WithConfig(&cfg), frame.WithDatastore())
	defer svc.Stop(ctx)
	owner := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)
	require.NoError(t, owner.Exec(`CREATE ROLE opportunities_api_crawl NOLOGIN`).Error)
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	ownerDB := func(context.Context, bool) *gorm.DB { return owner }

	// Product database (the api's DATABASE_URL role; not restricted here).
	pg, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	productDB := func(context.Context, bool) *gorm.DB { return pg }

	// Seed as the owner: a closed source past the grace with two listings
	// (parked by a sweep), a dead reconcile, a report, a frontier row.
	now := time.Now().UTC()
	day := 24 * time.Hour
	seed := jobqueue.New(ownerDB).WithProductDB(productDB)
	require.NoError(t, owner.Create(&domain.Source{BaseModel: domain.BaseModel{ID: "closed"}, Type: domain.SourceGenericHTML,
		BaseURL: "https://closed.example.com", Status: domain.SourceActive}).Error)
	for i, seen := range []time.Duration{40 * day, 30 * day} {
		ext := "x" + string(rune('a'+i))
		body, merr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: "v-" + ext, SourceID: "closed", ExternalID: ext, HardKey: "hk-" + ext, Kind: "job",
			Title: "Engineer", ApplyURL: "https://x.test/" + ext, ScrapedAt: now}))
		require.NoError(t, merr)
		require.NoError(t, seed.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: "v-" + ext, SourceID: "closed", IdempotencyKey: "k-" + ext, Payload: body}))
		items, cerr := seed.Claim(ctx, "w", 1, time.Minute)
		require.NoError(t, cerr)
		_, cerr = seed.Complete(ctx, items[0], jobqueue.Canonical{CandidateID: "c-" + ext, HardKey: "hk-" + ext, Kind: "job",
			SourceID: "closed", ExternalID: ext, Title: "Engineer", ApplyURL: "https://x.test/" + ext,
			SeenAt: now.Add(-seen), Attributes: map[string]any{}})
		require.NoError(t, cerr)
	}
	require.NoError(t, owner.Exec(`UPDATE sources SET waiting_state = 'opted_out', waiting_since = ? WHERE id = 'closed'`, now.Add(-20*day)).Error)
	require.NoError(t, owner.Exec(`INSERT INTO crawl_runs (id, source_id, status, started_at, jobs_found, completed_at, truncated)
		VALUES (?, 'closed', 'completed', ?, 0, ?, 'opted_out')`, xid.New().String(), now.Add(-6*time.Hour), now.Add(-5*time.Hour)).Error)
	policy := jobqueue.ExpiryPolicy{ClosedGrace: 14 * day}
	_, err = seed.ExpireStale(ctx, policy, now)
	require.NoError(t, err)
	require.NoError(t, owner.Exec(`INSERT INTO catalog_commands (id, kind, source_id, status, outcome, cutoff_at)
		VALUES ('cmd-dead', 'reconcile_source', 'closed', 'dead', 'parked', now())`).Error)
	require.NoError(t, crawlsettings.NewRepository(ownerDB).Report(ctx, crawlsettings.ComponentWorker, "worker-a",
		map[string]string{crawlsettings.KeyExpiryMode: "enforce"}, now))

	// The api's view: every crawl-plane call goes through the restricted role.
	apiDB := repository.TxAware(ownerDB)
	asAPI := func(t *testing.T, name string, fn func(ctx context.Context) error) {
		t.Helper()
		err := owner.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL ROLE opportunities_api_crawl`).Error; err != nil {
				return err
			}
			if err := fn(repository.WithTx(ctx, tx)); err != nil {
				return err
			}
			return errRollback
		})
		require.ErrorIs(t, err, errRollback, "%s as opportunities_api_crawl", name)
	}

	settings := crawlsettings.NewService(crawlsettings.NewRepository(apiDB))
	audit := adminaudit.NewRepository(apiDB)
	store := jobqueue.New(apiDB).WithProductDB(productDB)
	sources := repository.NewSourceRepository(apiDB)
	recipes := repository.NewRecipeRepository(apiDB).WithProductDB(productDB)
	optOuts := optout.NewRepository(apiDB)
	require.NoError(t, stock.LoadDir("../../../definitions/stock-recipes"))

	asAPI(t, "settings list/set/reset", func(c context.Context) error {
		if _, err := settings.List(c); err != nil {
			return err
		}
		if _, err := settings.Set(c, crawlsettings.SetRequest{Key: crawlsettings.KeyCrawlOverdueBatch, Value: "30", ActorID: "op"}); err != nil {
			return err
		}
		if _, err := settings.ComponentValues(c, crawlsettings.ComponentWorker, []string{crawlsettings.KeyExpiryMode}); err != nil {
			return err
		}
		return settings.Reset(c, crawlsettings.ResetRequest{Key: crawlsettings.KeyCrawlOverdueBatch, ExpectedVersion: 1, ActorID: "op"})
	})
	asAPI(t, "audit record/list", func(c context.Context) error {
		if err := audit.Record(c, adminaudit.Change{ActorID: "op", Action: "x", ResourceType: "source"}); err != nil {
			return err
		}
		_, err := audit.List(c, adminaudit.Filter{})
		return err
	})
	asAPI(t, "opt-out list add/list/remove", func(c context.Context) error {
		e, err := optout.NewEntry("domain", "optedout.example", "the site asked", time.Time{}, "op")
		if err != nil {
			return err
		}
		if err := optOuts.Create(c, e); err != nil {
			return err
		}
		if _, err := optOuts.List(c); err != nil {
			return err
		}
		_, err = optOuts.Delete(c, e.ID)
		return err
	})
	asAPI(t, "catalog commands list/load/release", func(c context.Context) error {
		if _, err := store.ListCatalogCommands(c, "dead", "reconcile_source", 10); err != nil {
			return err
		}
		if _, err := store.CatalogCommandByID(c, "cmd-dead"); err != nil {
			return err
		}
		return store.ForceReconcile(c, "cmd-dead")
	})
	asAPI(t, "expiry preview", func(c context.Context) error {
		_, err := store.PreviewExpiry(c, policy, now)
		return err
	})
	asAPI(t, "closed parks list and release", func(c context.Context) error {
		parks, err := store.ListClosedSourceParks(c)
		if err != nil {
			return err
		}
		require.Len(t, parks, 1)
		res, err := store.ReleaseClosedSource(c, "closed", "op", policy, time.Now())
		if err != nil {
			return err
		}
		require.EqualValues(t, 2, res.Expired)
		return nil
	})
	asAPI(t, "sources and recipes", func(c context.Context) error {
		if _, _, err := sources.ListWithFilters(c, repository.ListFilter{Limit: 5}); err != nil {
			return err
		}
		if err := sources.Update(c, "closed", map[string]any{"country": "KE"}); err != nil {
			return err
		}
		if err := sources.PauseSource(c, "closed"); err != nil {
			return err
		}
		if _, err := sources.LoadSignals(c); err != nil {
			return err
		}
		if err := recipes.Activate(c, "closed", stock.Get("arbeitnow"), 1, "op", nil); err != nil {
			return err
		}
		if _, err := recipes.History(c, "closed"); err != nil {
			return err
		}
		// Create and delete (the admin's POST and DELETE /admin/sources).
		if err := sources.Create(c, &domain.Source{BaseModel: domain.BaseModel{ID: "op-new"}, Type: domain.SourceGenericHTML,
			BaseURL: "https://new.example.com", Status: domain.SourcePending}); err != nil {
			return err
		}
		if err := sources.SaveVerificationReport(c, "op-new", &domain.VerificationReport{StartedAt: now}, domain.SourceVerified, now); err != nil {
			return err
		}
		return sources.HardDelete(c, "op-new")
	})

	// Every privilege kind the role is granted is usable, and every kind it
	// is not granted is refused (42501), on each table of the list. The
	// statements plan the privilege check without touching rows.
	stmt := func(table, priv string) string {
		switch priv {
		case "SELECT":
			return `SELECT * FROM ` + table + ` LIMIT 0`
		case "INSERT":
			return `INSERT INTO ` + table + ` SELECT * FROM ` + table + ` WHERE false`
		case "UPDATE":
			var col string
			require.NoError(t, owner.Raw(`SELECT quote_ident(column_name) FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = ? ORDER BY ordinal_position LIMIT 1`, table).Scan(&col).Error)
			return `UPDATE ` + table + ` SET ` + col + ` = ` + col + ` WHERE false`
		case "DELETE":
			return `DELETE FROM ` + table + ` WHERE false`
		default: // TRUNCATE
			return `TRUNCATE ` + table
		}
	}
	kinds := []string{"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE"}
	for table, granted := range repository.APIRoleGrants() {
		var relkind string
		require.NoError(t, owner.Raw(`SELECT relkind::text FROM pg_class WHERE oid = to_regclass(?)`, "public."+table).Scan(&relkind).Error)
		require.NotEmpty(t, relkind, "%s exists", table)
		for _, priv := range kinds {
			if relkind == "m" && priv != "SELECT" {
				continue // a materialized view is never writable, granted or not
			}
			allowed := slices.Contains(granted, priv)
			if !allowed && priv == "INSERT" && !slices.Contains(granted, "SELECT") {
				continue // the INSERT probe also reads the table
			}
			q := stmt(table, priv)
			err := owner.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL ROLE opportunities_api_crawl`).Error; err != nil {
					return err
				}
				if err := tx.Exec(q).Error; err != nil {
					return err
				}
				return errRollback
			})
			if allowed {
				require.ErrorIs(t, err, errRollback, "%s granted: %s", priv, q)
			} else {
				require.ErrorContains(t, err, "42501", "%s not granted: %s", priv, q)
			}
		}
	}
	asAPI(t, "runs, health, frontier", func(c context.Context) error {
		if _, err := repository.NewCrawlRunRepository(apiDB).ListRuns(c, "closed", 5); err != nil {
			return err
		}
		if _, err := repository.SourceRunHealthByID(c, apiDB, nil); err != nil {
			return err
		}
		_, _, err := frontier.NewAdminRepository(apiDB).List(c, frontier.AdminFilter{})
		return err
	})
}
