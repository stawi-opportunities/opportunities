package repository_test

import (
	"fmt"
	"testing"

	"github.com/pitabwire/frame/v3/tenancy"

	productmigrate "github.com/stawi-opportunities/opportunities/apps/matching/service/migrate"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// Frame installs a fail-closed RLS policy on every migrated model that is
// tenancy.Tenanted (embeds data.BaseModel). The crawl and product catalogs
// are shared by all tenants and are read and written by claimless background
// processes (crawler, worker, frontier-worker, matching consumers) and by
// raw SQL. A tenanted model here would hide its rows from those paths, so it
// needs a SystemPrincipal scope on every such path before it may be added.
//
// tenantedByDesign lists the partition-owned models that are tenanted on
// purpose, each with the scope every claimless reader uses.
var tenantedByDesign = map[string]string{
	// A partition's moderation alert contacts: written by the api under the
	// caller's claims; the held-post alert drain reads them with
	// moderation.AlertContactRepository.ContactIDsFor under matching's
	// migrate.SystemScope.
	"*moderation.AlertContact": "api claims; matching migrate.SystemScope",
}

func TestSharedCatalogModelsAreNotTenanted(t *testing.T) {
	sets := map[string][]any{
		"crawl":   repository.Models(),
		"product": productmigrate.Models(),
	}
	for name, models := range sets {
		for _, m := range models {
			t.Run(fmt.Sprintf("%s/%T", name, m), func(t *testing.T) {
				if _, ok := tenantedByDesign[fmt.Sprintf("%T", m)]; ok {
					return
				}
				if _, ok := m.(tenancy.Tenanted); ok {
					t.Fatalf("%T is tenanted: Frame would install a fail-closed RLS policy on its table", m)
				}
			})
		}
	}
}
