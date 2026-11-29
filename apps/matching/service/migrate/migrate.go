// Package migrate owns the matching service's setup-Job schema migration.
package migrate

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
)

// SystemPrincipalService is the service name of the product-schema system
// principal; cmd/main.go allowlists it with frame.WithSystemPrincipalAllowGlobal.
const SystemPrincipalService = "opportunities-matching"

// SystemScope marks ctx for match-all setup work (Run's extension step).
func SystemScope(ctx context.Context, reason string) context.Context {
	return tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{
		ServiceName: SystemPrincipalService,
		Reason:      reason,
		AllowGlobal: true,
	})
}

// Models is the product schema GORM AutoMigrates before the capability SQL:
// catalog serving tables plus candidate, matching and billing state. Crawl
// queue tables stay on the crawl database and are not migrated here.
func Models() []any {
	models := []any{
		&domain.CandidateProfile{},
		&domain.CandidateApplication{},
		&domain.OpportunityFlag{},
		&jobqueue.OpportunityRecord{},
		&jobqueue.OpportunityIdentityRecord{},
		&jobqueue.OpportunityDedupeKeyRecord{},
		&jobqueue.OpportunitySourceRecord{},
		&jobqueue.EmployerListingRecord{},
	}
	models = append(models, matching.Schema()...)
	models = append(models, applications.Schema()...)
	models = append(models, savedjobs.Schema()...)
	models = append(models, billing.Schema()...)
	models = append(models, candidatestore.Schema()...)
	return models
}

// Run applies the product schema: GORM AutoMigrate builds every table,
// column and index from Models(), then the capability SQL files in
// migrationPath add what gorm cannot express (triggers, the optional
// lakebase BM25 index). Setup Job only, on Frame's migration pool.
func Run(ctx context.Context, dbManager datastore.Manager, migrationPath string) error {
	pool := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if pool == nil {
		return errors.New("matching migrate: migration pool is not initialised " +
			"(process is not in setup/migrate mode; see pkg/setupmode)")
	}
	// The vector columns in the models need the pgvector type before
	// AutoMigrate runs, and gorm cannot create an extension. This runs on the
	// raw handle outside pool.Migrate, so it is scoped as match-all setup
	// work (it also runs under a secure tenancy mode).
	if err := pool.DB(SystemScope(ctx, "product schema extensions"), false).
		Exec(`CREATE EXTENSION IF NOT EXISTS vector`).Error; err != nil {
		return fmt.Errorf("matching migrate: create extension vector: %w", err)
	}
	if err := pool.Migrate(ctx, migrationPath, Models()...); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	return nil
}
