//go:build integration

package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// queryCounter counts the statements pgx sends: the related endpoint's
// database budget is asserted on it.
type queryCounter struct {
	mu   sync.Mutex
	sqls []string
}

func (c *queryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	c.mu.Lock()
	c.sqls = append(c.sqls, d.SQL)
	c.mu.Unlock()
	return ctx
}

func (*queryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (c *queryCounter) reset() {
	c.mu.Lock()
	c.sqls = nil
	c.mu.Unlock()
}

func (c *queryCounter) statements() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sqls...)
}

// relatedEnv is a migrated pgvector database whose every statement is counted.
func relatedEnv(t *testing.T, ctx context.Context) (*jobsPostgres, *sql.DB, *queryCounter) {
	t.Helper()
	return relatedEnvIn(t, ctx, "")
}

// relatedEnvIn is relatedEnv in a database created with the given locale
// ("" keeps the image's default).
func relatedEnvIn(t *testing.T, ctx context.Context, locale string) (*jobsPostgres, *sql.DB, *queryCounter) {
	t.Helper()
	dsn := testhelpers.PostgresDSN(t, ctx)
	if locale != "" {
		admin, err := sql.Open("pgx", dsn)
		require.NoError(t, err)
		_, err = admin.ExecContext(ctx, `CREATE DATABASE localetest TEMPLATE template0 ENCODING 'UTF8' LOCALE '`+locale+`'`)
		require.NoError(t, err)
		require.NoError(t, admin.Close())
		dsn = strings.Replace(dsn, "/opportunities_test", "/localetest", 1)
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	counter := &queryCounter{}
	cfg.Tracer = counter
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	require.Eventually(t, func() bool { return db.PingContext(ctx) == nil }, 60*time.Second, 250*time.Millisecond)
	_, err = db.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS vector`)
	require.NoError(t, err)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	return newJobsPostgres(func(context.Context, bool) *gorm.DB { return g }), db, counter
}

// vec builds a unit vector literal from sparse components.
func vec(parts map[int]float64) string {
	v := make([]float64, 1024)
	var norm float64
	for i, x := range parts {
		v[i] = x
		norm += x * x
	}
	norm = math.Sqrt(norm)
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%.6f", x/norm)
	}
	b.WriteByte(']')
	return b.String()
}

// atAngle is a vector at the given cosine similarity to axis, off in a
// private direction (noise): similarity to the bare axis is exactly sim.
func atAngle(axis, noise int, sim float64) string {
	return vec(map[int]float64{axis: sim, noise: math.Sqrt(1 - sim*sim)})
}

type relListing struct {
	id, kind, title, company, country, city, category, seniority string
	remote                                                       bool
	embedding                                                    string // "" stores NULL
	status                                                       string // default active
	hidden                                                       bool
	deadlineIn                                                   time.Duration // 0: none
	postedDaysAgo                                                int
}

func seedRelated(t *testing.T, ctx context.Context, db *sql.DB, rows ...relListing) {
	t.Helper()
	for _, r := range rows {
		if r.kind == "" {
			r.kind = "job"
		}
		if r.status == "" {
			r.status = "active"
		}
		attrs := map[string]any{}
		if r.category != "" {
			attrs["categories"] = []string{r.category}
		}
		if r.seniority != "" {
			attrs["seniority"] = r.seniority
		}
		raw, err := json.Marshal(attrs)
		require.NoError(t, err)
		var deadline any
		if r.deadlineIn != 0 {
			deadline = time.Now().Add(r.deadlineIn)
		}
		var emb any
		if r.embedding != "" {
			emb = r.embedding
		}
		_, err = db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, issuing_entity, country, city, remote, apply_url,
			 posted_at, deadline, status, hidden, attributes, embedding)
			VALUES ($1::text, $1::text, $2, $3, NULLIF($4,''), NULLIF($5,''), NULLIF($6,''), $7,
			 'https://x.test/'||$1::text, now() - make_interval(days => $8::int), $9, $10, $11, $12::jsonb, $13::vector)`,
			r.id, r.kind, r.title, r.company, r.country, r.city, r.remote,
			r.postedDaysAgo, deadline, r.status, r.hidden, string(raw), emb)
		require.NoError(t, err, r.id)
	}
}

func relatedGet(t *testing.T, h http.HandlerFunc, id, query string) (int, relatedWire) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id+"/related"+query, nil)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	h(rec, req)
	var out relatedWire
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	}
	return rec.Code, out
}

// relatedWire is the response as the SPA decodes it.
type relatedWire struct {
	SourceSlug string `json:"source_slug"`
	Similar    []struct {
		searchResult
		Similarity float64 `json:"similarity"`
	} `json:"similar"`
	SameCompany struct {
		Name    *string        `json:"name"`
		Results []searchResult `json:"results"`
	} `json:"same_company"`
	Count   int            `json:"count"`
	Results []searchResult `json:"results"`
}

func (w relatedWire) similarSlugs() []string {
	out := make([]string, 0, len(w.Similar))
	for _, s := range w.Similar {
		out = append(out, s.Slug)
	}
	return out
}

func relSlugs(rs []searchResult) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Slug)
	}
	return out
}

func TestRelated_SimilarMeansNearestLiveSameKind(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	src := atAngle(0, 500, 1)
	seedRelated(t, ctx, db,
		relListing{id: "src", title: "Staff Nurse", company: "City Hospital", embedding: src, category: "healthcare"},
		relListing{id: "near1", category: "healthcare", title: "Registered Nurse", company: "A Clinic", embedding: atAngle(0, 501, 0.95)},
		relListing{id: "near2", category: "healthcare", title: "Ward Nurse", company: "B Clinic", embedding: atAngle(0, 502, 0.90)},
		relListing{id: "mid", category: "healthcare", title: "Care Assistant", company: "C Care", embedding: atAngle(0, 503, 0.75)},
		relListing{id: "far", title: "Backend Engineer", company: "D Tech", embedding: atAngle(0, 504, 0.30)},
		relListing{id: "otherkind", kind: "scholarship", title: "Nursing Scholarship", company: "E Fund", embedding: atAngle(0, 505, 0.99)},
		relListing{id: "hidden", title: "Nurse Hidden", company: "F", embedding: atAngle(0, 506, 0.98), hidden: true},
		relListing{id: "closed", title: "Nurse Closed", company: "G", embedding: atAngle(0, 507, 0.98), status: "closed"},
		relListing{id: "expired", title: "Nurse Expired", company: "H", embedding: atAngle(0, 508, 0.98), deadlineIn: -time.Hour},
		relListing{id: "noemb", title: "Nurse No Vector", company: "I"},
		relListing{id: "dupe1", category: "healthcare", title: "Theatre Nurse", company: "J Ltd", embedding: atAngle(0, 509, 0.93)},
		relListing{id: "dupe2", category: "healthcare", title: "Theatre  Nurse", company: "J Limited", embedding: atAngle(0, 510, 0.92)},
	)
	h := relatedHandler(jm, withRelatedMinSimilarity(0.6))

	code, got := relatedGet(t, h, "src", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "src", got.SourceSlug)
	require.Equal(t, []string{"near1", "dupe1", "near2", "mid"}, got.similarSlugs(),
		"closest first; no self, other kind, hidden, closed, expired, unembedded, far, or duplicate posting")
	require.Equal(t, got.similarSlugs(), relSlugs(got.Results), "results repeats similar for older clients")
	require.Equal(t, len(got.Similar), got.Count)
	require.InDelta(t, 0.95, got.Similar[0].Similarity, 0.001)
	require.InDelta(t, 0.75, got.Similar[3].Similarity, 0.001)

	// Floor: a stricter floor shows fewer rather than weaker.
	_, strict := relatedGet(t, relatedHandler(jm, withRelatedMinSimilarity(0.91)), "src", "")
	require.Equal(t, []string{"near1", "dupe1"}, strict.similarSlugs())
	_, none := relatedGet(t, relatedHandler(jm, withRelatedMinSimilarity(0.99)), "src", "")
	require.Empty(t, none.Similar)
	require.NotNil(t, none.Similar, "an empty list encodes as [] not null")

	// limit
	_, one := relatedGet(t, h, "src", "?limit=2")
	require.Equal(t, []string{"near1", "dupe1"}, one.similarSlugs())
}

func TestRelated_GuardsAgainstConfusableNeighbours(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	seedRelated(t, ctx, db,
		relListing{id: "src", title: "Senior Accountant", company: "Lendable", category: "finance", embedding: atAngle(0, 500, 1)},
		// An employer's boilerplate makes its listings look alike: 0.99 to a designer.
		relListing{id: "colleague", title: "Senior Product Designer", company: "Lendable Ltd", category: "design", embedding: atAngle(0, 501, 0.99)},
		relListing{id: "wrongfield", title: "Backend Engineer", company: "Other", category: "programming", embedding: atAngle(0, 502, 0.90)},
		relListing{id: "good", title: "Finance Analyst", company: "Bank", category: "finance", embedding: atAngle(0, 503, 0.70)},
		relListing{id: "generic", title: "Finance Manager", company: "Bank 2", category: "management", embedding: atAngle(0, 504, 0.60)},
		relListing{id: "generic-close", title: "Finance Lead", company: "Bank 3", category: "management", embedding: atAngle(0, 505, 0.80)},
		relListing{id: "nocat", title: "Accounts Clerk", company: "Bank 4", embedding: atAngle(0, 506, 0.57)},
	)
	_, got := relatedGet(t, relatedHandler(jm, withRelatedMinSimilarity(0.55)), "src", "")
	require.Equal(t, []string{"good", "generic-close", "generic"}, got.similarSlugs(),
		"no same-employer, no other-field category; a generic or missing category needs 0.05 more cosine similarity and follows the same category")
	// The colleague is still found, in the employer's own list.
	require.Contains(t, relSlugs(got.SameCompany.Results), "colleague")
}

func TestRelated_RerankBoostsCategorySeniorityPlace(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	seedRelated(t, ctx, db,
		relListing{id: "src", title: "Backend Engineer", company: "Src Co", embedding: atAngle(0, 500, 1),
			category: "programming", seniority: "senior", country: "KE", city: "Nairobi"},
		// Slightly closer, but another field, level and place.
		relListing{id: "plain", title: "Platform Engineer", company: "P Co", embedding: atAngle(0, 501, 0.86),
			category: "devops", seniority: "intern", country: "DE", city: "Berlin"},
		relListing{id: "fit", title: "API Engineer", company: "F Co", embedding: atAngle(0, 502, 0.84),
			category: "programming", seniority: "senior", country: "KE", city: "Nairobi"},
	)
	_, got := relatedGet(t, relatedHandler(jm, withRelatedMinSimilarity(0.5)), "src", "")
	require.Equal(t, []string{"fit", "plain"}, got.similarSlugs(), "boosts reorder near-ties")
	require.InDelta(t, 0.84, got.Similar[0].Similarity, 0.001, "similarity reports cosine, not the boosted score")
}

func TestRelated_SameCompany(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	rows := []relListing{
		{id: "src", title: "Accountant", company: "Safaricom PLC", embedding: atAngle(0, 500, 1)},
		{id: "c-old", title: "Engineer", company: "safaricom", postedDaysAgo: 30},
		{id: "c-new", title: "Analyst", company: "SAFARICOM Limited.", postedDaysAgo: 1},
		{id: "c-the", title: "Driver", company: "The Safaricom", postedDaysAgo: 5},
		{id: "c-dup-a", title: "Teller", company: "Safaricom", city: "Nairobi", postedDaysAgo: 6},
		{id: "c-dup-b", title: "Teller ", company: "Safaricom", city: "Nairobi", postedDaysAgo: 7},
		{id: "c-hidden", title: "Hidden", company: "Safaricom", hidden: true},
		{id: "c-expired", title: "Expired", company: "Safaricom", deadlineIn: -time.Hour},
		{id: "c-closed", title: "Closed", company: "Safaricom", status: "closed"},
		{id: "c-other", title: "Other", company: "Safaricom Kenya"},
		{id: "c-otherkind", kind: "scholarship", title: "Safaricom Scholarship", company: "Safaricom"},
	}
	seedRelated(t, ctx, db, rows...)
	h := relatedHandler(jm)

	_, got := relatedGet(t, h, "src", "")
	require.NotNil(t, got.SameCompany.Name)
	require.Equal(t, "Safaricom PLC", *got.SameCompany.Name, "display name is the source's own")
	require.Equal(t, []string{"c-otherkind", "c-new", "c-the", "c-dup-a", "c-old"}, relSlugs(got.SameCompany.Results),
		"newest first, any kind; case, punctuation, Ltd/PLC/The ignored; live only; the same role at one office once; no self")

	_, capped := relatedGet(t, h, "src", "?company_limit=2")
	require.Equal(t, []string{"c-otherkind", "c-new"}, relSlugs(capped.SameCompany.Results))
	_, huge := relatedGet(t, h, "src", "?company_limit=500")
	require.LessOrEqual(t, len(huge.SameCompany.Results), relatedMaxCompanyLimit)
	// The other listing's own list holds the source and not itself.
	_, back := relatedGet(t, h, "c-new", "")
	require.Contains(t, relSlugs(back.SameCompany.Results), "src")
	require.NotContains(t, relSlugs(back.SameCompany.Results), "c-new")
}

func TestRelated_PlaceholderEmployersGetNoList(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	seedRelated(t, ctx, db,
		relListing{id: "p1", title: "Accountant", company: "Confidential"},
		relListing{id: "p2", title: "Driver", company: "confidential"},
		relListing{id: "p3", title: "Nurse", company: "Our Client"},
		relListing{id: "p4", title: "Cook", company: "Our client Ltd"},
		relListing{id: "p5", title: "Clerk", company: "Confidential Employer - Banking"},
		relListing{id: "p6", title: "Tutor", company: "Recruitment Agency"},
		relListing{id: "p7", title: "Guard", company: "Recruitment Agency"},
		relListing{id: "n1", title: "Engineer"},
		relListing{id: "n2", title: "Engineer II"},
	)
	h := relatedHandler(jm)
	for _, id := range []string{"p1", "p3", "p5", "p6", "n1"} {
		code, got := relatedGet(t, h, id, "")
		require.Equal(t, http.StatusOK, code, id)
		require.Nil(t, got.SameCompany.Name, id)
		require.NotNil(t, got.SameCompany.Results, id)
		require.Empty(t, got.SameCompany.Results, id)
	}
}

func TestRelated_NoEmbeddingFallsBackToTextButKeepsEmployer(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	seedRelated(t, ctx, db,
		relListing{id: "src", title: "Warehouse Supervisor", company: "Acme"},
		relListing{id: "text1", title: "Warehouse Operative", company: "Other Co"},
		relListing{id: "colleague", title: "Cleaner", company: "Acme Inc"},
	)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/opportunities/src/related", nil)
	req.SetPathValue("id", "src")
	publicCache(detailCache, relatedHandler(jm))(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got relatedWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Contains(t, got.similarSlugs(), "text1", "text search finds the shared title word")
	require.Zero(t, got.Similar[0].Similarity, "no similarity is claimed without vectors")
	require.NotContains(t, rec.Body.String(), `"similarity"`)
	require.Equal(t, []string{"colleague"}, relSlugs(got.SameCompany.Results))
}

func TestRelated_NotLiveSourcesAnswerLikeDetail(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	e := atAngle(0, 500, 1)
	seedRelated(t, ctx, db,
		relListing{id: "live", title: "A", company: "Acme", embedding: e},
		relListing{id: "peer", title: "B", company: "Acme", embedding: atAngle(0, 501, 0.9)},
		relListing{id: "hidden", title: "A", company: "Acme", embedding: e, hidden: true},
		relListing{id: "expired", title: "A", company: "Acme", embedding: e, deadlineIn: -time.Hour},
	)
	for id, want := range map[string]int{"live": 200, "hidden": 404, "expired": 410, "nope": 404} {
		code, _ := relatedGet(t, relatedHandler(jm), id, "")
		require.Equal(t, want, code, id)
	}
}

// The endpoint's database budget: one statement for a listing with a vector
// (source, neighbours and employer together), and the same when it has none
// and the fallback text search is not needed.
// An informal listing posted with an NGO's template sits, by embedding, next
// to that NGO's director jobs. Similar jobs rank by the work and the place:
// the same category in the same country first, then elsewhere, and what
// the category cannot vouch for last; the employer's own listings stay in
// their own list.
func TestRelated_InformalListingRanksByCategoryAndCountry(t *testing.T) {
	ctx := context.Background()
	jm, db, counter := relatedEnv(t, ctx)
	seedRelated(t, ctx, db,
		relListing{id: "cook", title: "Cook", company: "St. Martin's School", country: "KE", category: "hospitality", embedding: atAngle(0, 500, 1)},
		// The template's organisation: close by embedding, nothing alike.
		relListing{id: "ngo-dir", title: "Country Director", company: "Relief International", country: "YE", category: "management", embedding: atAngle(0, 501, 0.80)},
		relListing{id: "ngo-dep", title: "Deputy Country Director", company: "Relief International", country: "CD", category: "operations", embedding: atAngle(0, 502, 0.79)},
		relListing{id: "ngo-fin", title: "Finance Controller", company: "Relief International", country: "FR", embedding: atAngle(0, 503, 0.78)},
		// Same work in Kenya: one measured below the floor, one with no vector yet.
		relListing{id: "ke-chef", title: "Chef", company: "Lake Hotel", country: "KE", category: "hospitality", embedding: atAngle(0, 504, 0.45), postedDaysAgo: 2},
		relListing{id: "ke-kitchen", title: "Kitchen Assistant", company: "Safari Lodge", country: "KE", category: "hospitality"},
		// Same work elsewhere, found by embedding.
		relListing{id: "ng-cook", title: "Cook", company: "Mulligan Hotel", country: "NG", category: "hospitality", embedding: atAngle(0, 505, 0.62)},
		// The employer's own listings: their own list, never similar.
		relListing{id: "nurse", title: "Nurse", company: "St. Martin's School", country: "KE", category: "healthcare", embedding: atAngle(0, 506, 0.95)},
		relListing{id: "baker", title: "Baker", company: "St. Martin's School", country: "KE", category: "hospitality", embedding: atAngle(0, 507, 0.90)},
		// Other kinds, other fields, not live: never.
		relListing{id: "ke-guard", title: "Watchman", company: "Farm", country: "KE", category: "security", embedding: atAngle(0, 508, 0.7)},
		relListing{id: "ke-closed", title: "Cook", company: "Cafe", country: "KE", category: "hospitality", status: "closed"},
		relListing{id: "ke-schol", kind: "scholarship", title: "Culinary Scholarship", company: "Fund", country: "KE", category: "hospitality"},
	)
	h := relatedHandler(jm)

	counter.reset()
	code, got := relatedGet(t, h, "cook", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []string{"ke-chef", "ke-kitchen", "ng-cook", "ngo-dir", "ngo-dep"}, got.similarSlugs(),
		"same category here, then elsewhere, then unvouched (at most two of one employer); no employer, guard, closed or other kind")
	require.InDelta(t, 0.45, got.Similar[0].Similarity, 0.001, "a category row reports its measured similarity")
	require.Zero(t, got.Similar[1].Similarity, "no vector: no similarity")
	require.ElementsMatch(t, []string{"nurse", "baker"}, relSlugs(got.SameCompany.Results))
	require.Len(t, counter.statements(), 1, "still one query")

	// A generic-category source has no category probe: neighbours only.
	seedRelated(t, ctx, db,
		relListing{id: "mgr", title: "Programme Manager", company: "Aid Org", country: "KE", category: "management", embedding: atAngle(0, 509, 0.81)})
	_, gen := relatedGet(t, h, "mgr", "")
	require.NotContains(t, gen.similarSlugs(), "ke-kitchen", "a generic category vouches for nothing")
}

func TestRelated_QueryBudget(t *testing.T) {
	ctx := context.Background()
	jm, db, counter := relatedEnv(t, ctx)
	seedRelated(t, ctx, db,
		relListing{id: "src", title: "Nurse", company: "Acme", embedding: atAngle(0, 500, 1)},
		relListing{id: "n1", title: "Nurse II", company: "Acme", embedding: atAngle(0, 501, 0.9)},
		relListing{id: "n2", title: "Staff Nurse", company: "Beta", embedding: atAngle(0, 502, 0.8)},
	)
	h := relatedHandler(jm)

	counter.reset()
	code, got := relatedGet(t, h, "src", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []string{"n2"}, got.similarSlugs())
	require.Equal(t, []string{"n1"}, relSlugs(got.SameCompany.Results))
	stmts := counter.statements()
	require.Lenf(t, stmts, 1, "related must be one query, got:\n%s", strings.Join(stmts, "\n---\n"))

	counter.reset()
	code, _ = relatedGet(t, h, "missing", "")
	require.Equal(t, http.StatusNotFound, code)
	require.Len(t, counter.statements(), 1)
}

// seedPool loads the real-embedding fixture. kindOf may reassign a row's kind.
func seedPool(t *testing.T, ctx context.Context, db *sql.DB, kindOf func(poolRow) string) []poolRow {
	t.Helper()
	pool := loadPool(t)
	for _, r := range pool {
		kind := r.Kind
		if kindOf != nil {
			kind = kindOf(r)
		}
		seedRelated(t, ctx, db, relListing{
			id: r.ID, kind: kind, title: r.Title, company: r.Company, country: r.Country, city: r.City,
			category: r.Category, remote: r.Remote, embedding: r.vector(t),
		})
	}
	_, err := db.ExecContext(ctx, `ANALYZE opportunities`)
	require.NoError(t, err)
	return pool
}

// The HNSW index must serve the neighbour search and the company index the
// employer probe. The alternatives are switched off so a toy-sized table
// shows which index the planner takes at catalogue size.
func TestRelated_PlanUsesIndexes(t *testing.T) {
	ctx := context.Background()
	_, db, _ := relatedEnv(t, ctx)
	seedPool(t, ctx, db, nil)

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	for _, set := range []string{"enable_seqscan", "enable_bitmapscan", "enable_sort"} {
		_, err = tx.ExecContext(ctx, `SET LOCAL `+set+` = off`)
		require.NoError(t, err)
	}
	var src string
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT canonical_id FROM opportunities
		WHERE country IS NOT NULL AND attributes->'categories'->>0 NOT IN ('management', 'operations')
		ORDER BY canonical_id LIMIT 1`).Scan(&src))
	rows, err := tx.QueryContext(ctx, `EXPLAIN `+relatedSQL, src, 40, 18, 16)
	require.NoError(t, err)
	var plan strings.Builder
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan.WriteString(line + "\n")
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Contains(t, plan.String(), "Index Scan using opportunities_embedding_hnsw", "nearest neighbours use the HNSW index:\n%s", plan.String())
	require.Contains(t, plan.String(), "opportunities_company_idx", "same-employer probe uses the company index:\n%s", plan.String())
	require.Contains(t, plan.String(), "opportunities_kind_country_idx", "same-country category probe uses the kind/country index:\n%s", plan.String())
	require.Regexp(t, `Index Scan( Backward)? using (idx_opportunities_last_seen_at|opportunities_active_recent_idx) on opportunities r`, plan.String(), "other-country category probe reads the newest live listings by index:\n%s", plan.String())
	require.NotRegexp(t, `Seq Scan on opportunities (o|o_\d+|r|e)\s`, plan.String(), "no probe scans the table")
}

// With one listing in twelve made another kind, the first ef_search index
// candidates of any listing hold only a few of that kind: only the iterative
// scan reaches the full neighbour list the kind filter leaves.
func TestRelated_IterativeScanFindsFilteredNeighbours(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	n := 0
	seedPool(t, ctx, db, func(r poolRow) string {
		n++
		if n%12 == 0 {
			return "scholarship"
		}
		return r.Kind
	})
	var src string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT canonical_id FROM opportunities WHERE kind='scholarship' ORDER BY canonical_id LIMIT 1`).Scan(&src))

	got, err := jm.Related(ctx, src, relatedQuery{NeighbourFetch: 30, CompanyLimit: 3})
	require.NoError(t, err)
	require.Len(t, got.Neighbours, 30, "iterative scan keeps going past the other kinds' candidates")
	for _, n := range got.Neighbours {
		require.Equal(t, "scholarship", n.Job.Kind)
	}

	// Control: the same filtered HNSW scan without it starves.
	var plain int
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `SET LOCAL hnsw.iterative_scan = off`)
	require.NoError(t, err)
	for _, set := range []string{"enable_seqscan", "enable_bitmapscan", "enable_sort"} {
		_, err = tx.ExecContext(ctx, `SET LOCAL `+set+` = off`)
		require.NoError(t, err)
	}
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT count(*) FROM (
		SELECT 1 FROM opportunities o WHERE o.embedding IS NOT NULL AND o.hidden=false AND o.status='active' AND o.kind='scholarship' AND o.canonical_id <> $1
		ORDER BY o.embedding <=> (SELECT embedding FROM opportunities WHERE canonical_id=$1) LIMIT 30) x`, src).Scan(&plain))
	require.Less(t, plain, 30, "control: a plain filtered HNSW scan returns too few")
}

// company_key (SQL) and domain.EmployerKey (Go) must agree, or the shared
// normaliser would drift from the index. They must also agree whatever
// locale the database runs in: production is C, where regexp classes and
// lower() know nothing of accents.
func TestCompanyKeyColumnMatchesEmployerKey(t *testing.T) {
	names := []string{
		"Safaricom PLC", "  SAFARICOM  plc. ", "Safaricom", "The Coca-Cola Company", "The Co", "Acme Ltd.",
		"Acme Limited Ltd", "Acme, Inc.", "Smith & Sons LLC", "Smith &amp; Sons L.L.C", "O&#39;Brien &amp; Co",
		"Ltd", "the", "AT&T Inc", "Johnson & Johnson", "GmbH Bau", "Bank of Africa SA", "  ", "---",
		"Health Care B.V.", "Acme  Group   Holdings Corp",
		"Société Générale", "SOCIÉTÉ GÉNÉRALE", "Nestlé S.A.", "Müller GmbH", "Ålands Bank Ltd", "ÅLANDS BANK",
		"Zürich Insurance Group AG", "Crédit Agricole", "Safaricom\u00a0PLC", "Acme – Kenya", "Ünal & Söhne KG",
		"東京 Holdings Co", "Банк Москвы", "Café “Bon” Ltd",
	}
	for _, locale := range []string{"", "C"} {
		t.Run("locale="+locale, func(t *testing.T) {
			ctx := context.Background()
			_, db, _ := relatedEnvIn(t, ctx, locale)
			if locale != "" {
				var ctype string
				require.NoError(t, db.QueryRowContext(ctx, `SELECT datctype FROM pg_database WHERE datname = current_database()`).Scan(&ctype))
				require.Equal(t, locale, ctype)
			}
			for i, n := range names {
				seedRelated(t, ctx, db, relListing{id: fmt.Sprintf("k%02d", i), title: "T", company: n})
			}
			rows, err := db.QueryContext(ctx, `SELECT canonical_id, coalesce(issuing_entity,''), company_key FROM opportunities ORDER BY canonical_id`)
			require.NoError(t, err)
			defer func() { _ = rows.Close() }()
			n := 0
			for rows.Next() {
				var id, name string
				var key sql.NullString
				require.NoError(t, rows.Scan(&id, &name, &key))
				require.Equal(t, domain.EmployerKey(name), key.String, "%q", name)
				require.Equal(t, domain.EmployerKey(name) != "", key.Valid, "%q: blank name is NULL", name)
				n++
			}
			require.NoError(t, rows.Err())
			require.Equal(t, len(names), n)
		})
	}
}

// gormSQLLog records every statement gorm runs.
type gormSQLLog struct {
	logger.Interface
	mu   sync.Mutex
	stmt []string
}

func (l *gormSQLLog) LogMode(logger.LogLevel) logger.Interface { return l }
func (l *gormSQLLog) Info(context.Context, string, ...any)     {}
func (l *gormSQLLog) Warn(context.Context, string, ...any)     {}
func (l *gormSQLLog) Error(context.Context, string, ...any)    {}
func (l *gormSQLLog) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	q, _ := fc()
	l.mu.Lock()
	l.stmt = append(l.stmt, q)
	l.mu.Unlock()
}

// The setup Job runs AutoMigrate on every release. Once company_key and
// search_tsv exist, a second run must not alter them (altering a STORED
// generated column rewrites the table under an ACCESS EXCLUSIVE lock). Gorm's
// unrelated per-run `attributes SET DEFAULT` is metadata-only and ignored.
func TestAutoMigrateLeavesGeneratedColumnsAlone(t *testing.T) {
	ctx := context.Background()
	_, db, _ := relatedEnv(t, ctx) // ApplyGreenfieldSchema ran AutoMigrate once
	rec := &gormSQLLog{}
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{Logger: rec})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.OpportunityRecord{}))
	require.NoError(t, g.AutoMigrate(&jobqueue.OpportunityRecord{}))

	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, q := range rec.stmt {
		head := strings.ToUpper(strings.TrimSpace(q))
		if !strings.HasPrefix(head, "ALTER") && !strings.HasPrefix(head, "CREATE") && !strings.HasPrefix(head, "DROP") {
			continue // catalog reads
		}
		if strings.Contains(q, "company_key") || strings.Contains(q, "search_tsv") || strings.Contains(q, "opportunities_company_idx") {
			t.Errorf("a repeat AutoMigrate touched a generated column or its index: %s", q)
		}
		if strings.Contains(strings.ToUpper(q), "DROP ") {
			t.Errorf("a repeat AutoMigrate dropped something: %s", q)
		}
	}
}

// --- quality on real embeddings -------------------------------------------

type poolRow struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Company  string `json:"company"`
	Kind     string `json:"kind"`
	Category string `json:"category"`
	Country  string `json:"country"`
	City     string `json:"city"`
	Remote   bool   `json:"remote"`
	Field    string `json:"field"`
	Emb      string `json:"emb"`
}

// loadPool reads the public-listing fixture: titles, employers, places and
// the stored Qwen3-Embedding vectors of a labelled catalogue sample (see
// testdata/related/fixture_query.sql for how fields are labelled).
// Embeddings are int16-quantised (x * 32767 / 0.2) and renormalised here.
func loadPool(t *testing.T) []poolRow {
	t.Helper()
	f, err := os.Open("testdata/related/pool.json.gz")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	require.NoError(t, err)
	var rows []poolRow
	require.NoError(t, json.NewDecoder(zr).Decode(&rows))
	return rows
}

func (r poolRow) vector(t *testing.T) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(r.Emb)
	require.NoError(t, err)
	require.Len(t, raw, 2048)
	v := make([]float64, 1024)
	var norm float64
	for i := range v {
		v[i] = float64(int16(binary.LittleEndian.Uint16(raw[2*i:]))) * 0.2 / 32767
		norm += v[i] * v[i]
	}
	norm = math.Sqrt(norm)
	var b bytes.Buffer
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%.6f", x/norm)
	}
	b.WriteByte(']')
	return b.String()
}

type fieldStats struct{ queries, shown, hits int }

// qualityRun asks every pooled listing for its similar list at the floor and
// scores it against the field labels. A returned listing is a hit when it is
// in the query's field.
func qualityRun(t *testing.T, jm *jobsPostgres, pool []poolRow, floor float64, k int) (map[string]*fieldStats, *fieldStats, []string) {
	t.Helper()
	field := map[string]string{}
	for _, r := range pool {
		field[r.ID] = r.Field
	}
	h := relatedHandler(jm, withRelatedMinSimilarity(floor))
	per := map[string]*fieldStats{}
	all := &fieldStats{}
	var bad []string
	for _, r := range pool {
		_, got := relatedGet(t, h, r.ID, fmt.Sprintf("?limit=%d", k))
		s := per[r.Field]
		if s == nil {
			s = &fieldStats{}
			per[r.Field] = s
		}
		s.queries++
		all.queries++
		for _, sim := range got.Similar {
			s.shown++
			all.shown++
			if field[sim.Slug] == r.Field {
				s.hits++
				all.hits++
			} else {
				bad = append(bad, fmt.Sprintf("%s (%s) -> %s (%s) sim=%.3f", r.Title, r.Field, sim.Title, field[sim.Slug], sim.Similarity))
			}
		}
	}
	return per, all, bad
}

func (s fieldStats) precision() float64 {
	if s.shown == 0 {
		return 1
	}
	return float64(s.hits) / float64(s.shown)
}

func TestRelatedQuality_SimilarStaysInTheSameField(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	pool := seedPool(t, ctx, db, nil)

	const k = 8
	// Calibration table: what each floor shows and how precise it is.
	t.Log("floor  precision@8  avg-shown  empty-lists")
	for _, floor := range []float64{0.0, 0.5, 0.55, 0.6, 0.62, 0.65, 0.7, 0.75} {
		_, all, _ := qualityRun(t, jm, pool, floor, k)
		t.Logf("%.2f   %.3f        %.2f", floor, all.precision(), float64(all.shown)/float64(all.queries))
	}

	per, all, bad := qualityRun(t, jm, pool, defaultRelatedMinSimilarity, k)
	fields := make([]string, 0, len(per))
	for f := range per {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	t.Logf("floor %.2f: overall precision@%d = %.3f (%d/%d shown over %d queries)", defaultRelatedMinSimilarity, k,
		all.precision(), all.hits, all.shown, all.queries)
	for _, f := range fields {
		s := per[f]
		t.Logf("  %-12s precision@%d = %.3f  (%d/%d over %d queries)", f, k, s.precision(), s.hits, s.shown, s.queries)
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		n := min(len(bad), 40)
		t.Logf("off-field results (%d), first %d:\n  %s", len(bad), n, strings.Join(bad[:n], "\n  "))
	}

	require.GreaterOrEqual(t, all.precision(), 0.90, "overall precision@%d", k)
	for _, f := range fields {
		if per[f].shown < 30 {
			continue // too few results for a rate to mean much; logged above
		}
		require.GreaterOrEqualf(t, per[f].precision(), 0.80, "field %s precision@%d", f, k)
	}
	require.Greater(t, float64(all.shown)/float64(all.queries), 2.0, "the floor must not empty the lists (the fixture is a sparse sample: production lists are fuller)")
}
