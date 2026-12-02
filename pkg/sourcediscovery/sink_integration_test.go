//go:build integration

package sourcediscovery

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func setupDB(t *testing.T) (func(context.Context, bool) *gorm.DB, context.Context) {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	return func(context.Context, bool) *gorm.DB { return g }, ctx
}

// A proposal lands paused and pending review with its evidence and its own
// board recipe; proposing it again, or after an operator rejected it,
// changes nothing; KnownBoards built from the table then skips it.
func TestRepoSinkProposesPausedSourcesWithTheirRecipe(t *testing.T) {
	db, ctx := setupDB(t)
	sources := repository.NewSourceRepository(db)
	recipes := repository.NewRecipeRepository(db)
	sink := RepoSink{Sources: sources, Recipes: recipes, Now: func() time.Time { return time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC) }}

	p, _ := PlatformByName("workable")
	prop, err := p.Propose("acme-farms")
	require.NoError(t, err)
	c := Candidate{
		Method: MethodATS, Platform: "workable", Tenant: "acme-farms", FoundVia: "commoncrawl:CC-MAIN-2026-47",
		Proposal: prop, RobotsAllowed: true, TermsVerdict: TermsNotFound,
		Sample: Summarize([]Job{{Title: "Farm hand", Country: "KE", URL: "https://apply.workable.com/j/1"}, {Title: "Cook", Country: "UG"}}),
	}
	ok, err := sink.Propose(ctx, c)
	require.NoError(t, err)
	require.True(t, ok)

	row, err := sources.GetByTypeAndURL(ctx, domain.SourceAPI, "https://apply.workable.com/acme-farms")
	require.NoError(t, err)
	require.Equal(t, domain.SourcePaused, row.Status)
	require.Equal(t, domain.DiscoveryReviewPending, row.DiscoveryReview)
	require.Equal(t, "ats:workable", row.DiscoveredBy)
	require.Equal(t, map[string]int{"KE": 1, "UG": 1}, row.DiscoveryEvidence.Countries)
	require.Equal(t, []string{"https://apply.workable.com/j/1"}, row.DiscoveryEvidence.SampleURLs)

	active, err := recipes.Active(ctx, row.ID)
	require.NoError(t, err)
	require.NotNil(t, active)
	require.Contains(t, active.List.Endpoint, "/accounts/acme-farms")
	require.Equal(t, "africa", active.List.LocationFilter)
	hist, err := recipes.History(ctx, row.ID)
	require.NoError(t, err)
	require.Equal(t, "discovery:workable", hist[0].Model)

	require.NoError(t, sources.Reject(ctx, row.ID, "not relevant"))
	ok, err = sink.Propose(ctx, c)
	require.NoError(t, err)
	require.False(t, ok, "a rejected proposal is never re-inserted")
	row, err = sources.GetByID(ctx, row.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SourceRejected, row.Status)
	require.Equal(t, domain.DiscoveryReviewDismissed, row.DiscoveryReview)

	all, err := sources.ListAll(ctx)
	require.NoError(t, err)
	require.True(t, KnownBoards(all, nil)("workable", "acme-farms", prop.BaseURL))
}
