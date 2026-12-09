//go:build integration

package seeds_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type SeedLoadSuite struct {
	suite.Suite
	ctx     context.Context
	g       *gorm.DB
	sources *repository.SourceRepository
	recipes *repository.RecipeRepository
}

func TestSeedLoadSuite(t *testing.T) { suite.Run(t, new(SeedLoadSuite)) }

func (s *SeedLoadSuite) SetupSuite() {
	s.ctx = context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(s.T(), s.ctx)
	testhelpers.ApplyGreenfieldSchema(s.T(), s.ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	s.Require().NoError(err)
	s.g = g
	dbFn := func(context.Context, bool) *gorm.DB { return g }
	s.sources = repository.NewSourceRepository(dbFn)
	s.recipes = repository.NewRecipeRepository(dbFn)
	s.Require().NoError(stock.LoadDir("../../definitions/stock-recipes"))
}

func (s *SeedLoadSuite) SetupTest() {
	s.Require().NoError(s.g.Exec(`TRUNCATE sources, source_recipes CASCADE`).Error)
}

// writeSeeds writes one seed file and returns its directory.
func (s *SeedLoadSuite) writeSeeds(body string) string {
	dir := s.T().TempDir()
	s.Require().NoError(os.WriteFile(filepath.Join(dir, "seeds.json"), []byte(body), 0o600))
	return dir
}

func (s *SeedLoadSuite) source(baseURL string) *domain.Source {
	src, err := s.sources.GetByTypeAndURL(s.ctx, domain.SourceGenericHTML, baseURL)
	s.Require().NoError(err)
	return src
}

const oneSeed = `[{"source_type":"generic_html","base_url":"https://board.example.com","name":"Board",
	"country":"KE","priority":"normal","crawl_interval_sec":43200,"kinds":["job"]}]`

// The repo's own seeds load into an empty database, and a second load is a
// no-op over the rows the first one inserted.
func (s *SeedLoadSuite) TestRepoSeedsLoadTwice() {
	first, err := seeds.LoadAndInsertWithRecipes(s.ctx, "../../seeds", s.sources, nil, s.recipes)
	s.Require().NoError(err)
	s.Positive(first.Entries)
	s.Positive(first.Inserted)

	second, err := seeds.LoadAndInsertWithRecipes(s.ctx, "../../seeds", s.sources, nil, s.recipes)
	s.Require().NoError(err, "reloading seeds over existing rows")
	s.Equal(first.Entries, second.Entries)
	s.Zero(second.Inserted)

	var rows int64
	s.Require().NoError(s.g.Model(&domain.Source{}).Count(&rows).Error)
	s.EqualValues(first.Inserted, rows)
	var active int64
	s.Require().NoError(s.g.Model(&repository.SourceRecipe{}).Where("status='active'").Count(&active).Error)
	s.Positive(active, "seeds naming a stock recipe get it")
}

// Operator edits to a seeded source survive every reload.
func (s *SeedLoadSuite) TestOperatorEditsSurviveReload() {
	dir := s.writeSeeds(oneSeed)
	_, err := seeds.LoadAndInsert(s.ctx, dir, s.sources, nil)
	s.Require().NoError(err)
	src := s.source("https://board.example.com")
	s.Require().NotNil(src)
	s.Require().NoError(s.sources.Update(s.ctx, src.ID, map[string]any{
		"name": "Operator name", "country": "UG", "kinds": []string{"job", "scholarship"},
		"crawl_interval_sec": 86400, "status": domain.SourceDisabled, "priority": domain.PriorityLow,
	}))

	rep, err := seeds.LoadAndInsert(s.ctx, dir, s.sources, nil)
	s.Require().NoError(err)
	s.Equal(seeds.Report{Entries: 1}, rep)
	got := s.source("https://board.example.com")
	s.Equal("Operator name", got.Name)
	s.Equal("UG", got.Country)
	s.Equal([]string{"job", "scholarship"}, []string(got.Kinds))
	s.Equal(86400, got.CrawlIntervalSec)
	s.Equal(domain.SourceDisabled, got.Status)
	s.Equal(domain.PriorityLow, got.Priority)
}

// A seed added in a later release is inserted next to the existing ones.
func (s *SeedLoadSuite) TestNewSeedIsInserted() {
	_, err := seeds.LoadAndInsert(s.ctx, s.writeSeeds(oneSeed), s.sources, nil)
	s.Require().NoError(err)
	rep, err := seeds.LoadAndInsert(s.ctx, s.writeSeeds(`[
		{"source_type":"generic_html","base_url":"https://board.example.com","name":"Board renamed in seed","priority":"normal","kinds":["job"]},
		{"source_type":"generic_html","base_url":"https://new.example.com","name":"New","priority":"hot","kinds":["job"]}]`), s.sources, nil)
	s.Require().NoError(err)
	s.Equal(seeds.Report{Entries: 2, Inserted: 1}, rep)
	s.Equal("Board", s.source("https://board.example.com").Name, "the seed's edit does not overwrite the row")
	s.Equal("New", s.source("https://new.example.com").Name)
}

// A source the operator deleted is not brought back by its seed.
func (s *SeedLoadSuite) TestDeletedSourceIsNotResurrected() {
	dir := s.writeSeeds(oneSeed)
	_, err := seeds.LoadAndInsert(s.ctx, dir, s.sources, nil)
	s.Require().NoError(err)
	s.Require().NoError(s.g.Delete(s.source("https://board.example.com")).Error)

	rep, err := seeds.LoadAndInsert(s.ctx, dir, s.sources, nil)
	s.Require().NoError(err)
	s.Zero(rep.Inserted)
	s.Nil(s.source("https://board.example.com"))
}

const remoteOKSeed = `[{"source_type":"api","base_url":"https://remoteok.com","name":"RemoteOK",
	"priority":"hot","kinds":["job"],"recipe":"remoteok"}]`

func (s *SeedLoadSuite) apiSource() *domain.Source {
	src, err := s.sources.GetByTypeAndURL(s.ctx, domain.SourceAPI, "https://remoteok.com")
	s.Require().NoError(err)
	s.Require().NotNil(src)
	return src
}

// A seeded source that never had a recipe gets its stock recipe, also on a
// later run (a retried setup Job, or a source seeded before its recipe).
func (s *SeedLoadSuite) TestStockRecipeAttachedToSourceWithoutRecipeHistory() {
	dir := s.writeSeeds(remoteOKSeed)
	_, err := seeds.LoadAndInsert(s.ctx, dir, s.sources, nil)
	s.Require().NoError(err)
	active, err := s.recipes.Active(s.ctx, s.apiSource().ID)
	s.Require().NoError(err)
	s.Require().Nil(active, "precondition: loaded without recipes")

	_, err = seeds.LoadAndInsertWithRecipes(s.ctx, dir, s.sources, nil, s.recipes)
	s.Require().NoError(err)
	active, err = s.recipes.Active(s.ctx, s.apiSource().ID)
	s.Require().NoError(err)
	s.NotNil(active)
}

// An operator who took a source's recipe off is not overridden.
func (s *SeedLoadSuite) TestDeactivatedRecipeIsNotReattached() {
	dir := s.writeSeeds(remoteOKSeed)
	_, err := seeds.LoadAndInsertWithRecipes(s.ctx, dir, s.sources, nil, s.recipes)
	s.Require().NoError(err)
	id := s.apiSource().ID
	s.Require().NoError(s.g.Exec(`UPDATE source_recipes SET status='superseded' WHERE source_id=?`, id).Error)
	s.Require().NoError(s.g.Exec(`UPDATE sources SET extraction_recipe='{}' WHERE id=?`, id).Error)

	_, err = seeds.LoadAndInsertWithRecipes(s.ctx, dir, s.sources, nil, s.recipes)
	s.Require().NoError(err)
	active, err := s.recipes.Active(s.ctx, id)
	s.Require().NoError(err)
	s.Nil(active)
	history, err := s.recipes.History(s.ctx, id)
	s.Require().NoError(err)
	s.Len(history, 1, "no new recipe version")
}

// A recipe set on the source directly (no history row) is kept.
func (s *SeedLoadSuite) TestRecipeWithoutHistoryIsKept() {
	dir := s.writeSeeds(remoteOKSeed)
	_, err := seeds.LoadAndInsert(s.ctx, dir, s.sources, nil)
	s.Require().NoError(err)
	id := s.apiSource().ID
	custom := `{"acquisition":"api","list":{"mode":"api","endpoint":"https://remoteok.com/custom"}}`
	s.Require().NoError(s.g.Exec(`UPDATE sources SET extraction_recipe=? WHERE id=?`, custom, id).Error)

	_, err = seeds.LoadAndInsertWithRecipes(s.ctx, dir, s.sources, nil, s.recipes)
	s.Require().NoError(err)
	active, err := s.recipes.Active(s.ctx, id)
	s.Require().NoError(err)
	s.Require().NotNil(active)
	s.Equal("https://remoteok.com/custom", active.List.Endpoint)
}

// Terms no longer gate crawling: a board whose terms once kept it out
// inserts with the status its seed gives, like any other.
func (s *SeedLoadSuite) TestFormerTermsBoardKeepsItsSeedStatus() {
	dir := s.writeSeeds(`[
	{"source_type":"generic_html","base_url":"https://www.jobberman.com.gh","country":"GH","priority":"hot","status":"active"},
	{"source_type":"generic_html","base_url":"https://www.brightermonday.co.ke","country":"KE","priority":"hot","status":"paused"}
]`)
	_, err := seeds.LoadAndInsert(s.ctx, dir, s.sources, nil)
	s.Require().NoError(err)
	s.Equal(domain.SourceActive, s.source("https://www.jobberman.com.gh").Status)
	s.Equal(domain.SourcePaused, s.source("https://www.brightermonday.co.ke").Status)
}
