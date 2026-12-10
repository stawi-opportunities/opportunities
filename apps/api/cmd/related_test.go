package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestRelatedTerms(t *testing.T) {
	cases := []struct {
		name, title, entity string
		want                []string
	}{
		{
			name:  "role tokens without stop and seniority words",
			title: "Senior Backend Engineer (Remote) — Go / PostgreSQL", entity: "Acme",
			want: []string{"backend", "engineer", "postgresql"},
		},
		{
			name:  "at most five tokens",
			title: "Nurse Midwife Pharmacist Surgeon Dentist Radiologist", entity: "",
			want: []string{"nurse", "midwife", "pharmacist", "surgeon", "dentist"},
		},
		{
			name:  "entity phrase when the title has no token",
			title: "II - of", entity: "  World Health Org ",
			want: []string{"World Health Org"},
		},
		{
			name:  "entity query syntax is neutralised",
			title: "II - of", entity: `Acme OR -evil "x" (y)`,
			want: []string{"Acme OR evil x y"},
		},
		{name: "entity with no words", title: "", entity: `"- -"`, want: []string{}},
		{name: "nothing to match", title: "", entity: "", want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := relatedTerms(tc.title, tc.entity)
			if len(tc.want) == 0 {
				require.Empty(t, got)
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// relatedStub serves one live source listing; the embedded nil interface
// panics on any call the related handler should not make.
type relatedStub struct {
	JobsBackend
	searchErr error
}

func (relatedStub) GetBySlug(context.Context, string) (*job, error) {
	return &job{Slug: "src", Title: "Backend Engineer", Kind: "job", Visibility: visibilityLive}, nil
}

func (relatedStub) Related(context.Context, string, relatedQuery) (relatedRows, error) {
	return relatedRows{
		Source:      &job{Slug: "src", Title: "Backend Engineer", Kind: "job", Visibility: visibilityLive},
		CompanyKey:  "",
		SameCompany: nil,
	}, nil
}

func (s relatedStub) SearchPage(context.Context, searchRequest) (searchPage, error) {
	return searchPage{Hits: []job{{Slug: "other", Title: "Backend Dev"}}}, s.searchErr
}

func (relatedStub) SearchFiltered(context.Context, []map[string]any, int, string) ([]job, error) {
	return []job{{Slug: "recent"}}, nil
}

func TestRelatedDegradedAnswerIsNotCached(t *testing.T) {
	serve := func(b JobsBackend) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/opportunities/{id}/related", publicCache(detailCache, relatedHandler(b)))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities/src/related", nil))
		return rec
	}
	ok := serve(relatedStub{})
	require.Equal(t, http.StatusOK, ok.Code)
	require.Equal(t, detailCache.header(true), ok.Header().Get("Cache-Control"))

	bad := serve(relatedStub{searchErr: errors.New("search down")})
	require.Equal(t, http.StatusOK, bad.Code, "recent listings still answer")
	require.Equal(t, cacheControlNoStore, bad.Header().Get("Cache-Control"))
}

func TestFirstRootCause(t *testing.T) {
	root := errors.New("count failed")
	require.Equal(t, root, firstRootCause(context.Canceled, root))
	require.Equal(t, root, firstRootCause(root, context.Canceled))
	require.ErrorIs(t, firstRootCause(context.Canceled, nil), context.Canceled)
	require.NoError(t, firstRootCause(nil, nil))
}

func nb(slug, title, company, category string, sim float64) relatedNeighbour {
	return relatedNeighbour{
		Job:      job{Slug: slug, CanonicalID: "c-" + slug, Title: title, IssuingEntity: company, Category: category, Kind: "job"},
		Distance: 1 - sim,
	}
}

func TestCategoryCompat(t *testing.T) {
	cases := []struct {
		a, b                string
		compatible, vouched bool
	}{
		{"finance", "finance", true, true},
		{"Finance", " finance ", true, true},
		{"programming", "data", true, true},
		{"design", "programming", true, true},
		{"sales", "marketing", true, true},
		{"finance", "programming", false, false},
		{"sales", "programming", false, false},
		{"healthcare", "education", false, false},
		{"", "finance", true, false},
		{"management", "finance", true, false},
		{"operations", "operations", true, false},
		{"", "", true, false},
		{"domestic-work", "cleaning", true, true},
		{"construction", "trades", true, true},
		{"engineering", "construction", true, true},
		{"security", "domestic-work", false, false},
		{"driving", "logistics", true, true},
		{"aviation", "maritime", false, false},
		{"energy", "engineering", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.a+"/"+tc.b, func(t *testing.T) {
			c, v := categoryCompat(tc.a, tc.b)
			require.Equal(t, tc.compatible, c, "compatible")
			require.Equal(t, tc.vouched, v, "vouched")
		})
	}
}

func TestRankRelated(t *testing.T) {
	src := job{Slug: "src", CanonicalID: "c-src", Title: "Senior Accountant", IssuingEntity: "Lendable Ltd", Category: "finance"}
	cases := []struct {
		name string
		in   []relatedNeighbour
		want []string
	}{
		{"closest first", []relatedNeighbour{
			nb("b", "Finance Analyst", "B", "finance", 0.7), nb("a", "Auditor", "A", "finance", 0.8)}, []string{"a", "b"}},
		{"under the floor", []relatedNeighbour{nb("a", "Auditor", "A", "finance", 0.54), nb("b", "Analyst", "B", "finance", 0.56)}, []string{"b"}},
		{"unvouched pair needs the margin", []relatedNeighbour{
			nb("a", "Auditor", "A", "", 0.58), nb("b", "Analyst", "B", "management", 0.61)}, []string{"b"}},
		{"incompatible category", []relatedNeighbour{nb("a", "Engineer", "A", "programming", 0.95)}, nil},
		{"same employer in any spelling", []relatedNeighbour{
			nb("a", "Designer", "Lendable", "finance", 0.99), nb("b", "Clerk", "THE LENDABLE PLC", "finance", 0.98)}, nil},
		{"the source itself", []relatedNeighbour{nb("src", "Senior Accountant", "X", "finance", 1), {
			Job: job{Slug: "other", CanonicalID: "c-src", Title: "Same canonical", Category: "finance"}, Distance: 0}}, nil},
		{"same canonical twice", []relatedNeighbour{
			{Job: job{Slug: "a", CanonicalID: "c-a", Title: "A", IssuingEntity: "A", Category: "finance"}, Distance: 0.2},
			{Job: job{Slug: "a2", CanonicalID: "c-a", Title: "A2", IssuingEntity: "A2", Category: "finance"}, Distance: 0.25}}, []string{"a"}},
		{"near-identical postings collapse to the closest", []relatedNeighbour{
			nb("x2", "Auditor (m/w/d)", "Acme GmbH", "finance", 0.7),
			nb("x1", "Auditor", "Acme", "finance", 0.8),
			nb("y", "Auditor", "Other", "finance", 0.75)}, []string{"x1", "y"}},
		{"cosine above one or below zero is clamped", []relatedNeighbour{{Job: job{Slug: "a", CanonicalID: "c-a", Title: "A", Category: "finance"}, Distance: -0.01}}, []string{"a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := rankRelated(src, tc.in, 0.55, 8)
			slugs := make([]string, 0, len(got))
			for _, g := range got {
				slugs = append(slugs, g.Slug)
				require.NotNil(t, g.Similarity)
				require.GreaterOrEqual(t, *g.Similarity, 0.0)
				require.LessOrEqual(t, *g.Similarity, 1.0)
			}
			require.Equal(t, tc.want, append([]string(nil), slugs...))
		})
	}

	t.Run("limit", func(t *testing.T) {
		var in []relatedNeighbour
		for i := range 5 {
			in = append(in, nb(string(rune('a'+i)), string(rune('A'+i))+" Accountant", string(rune('A'+i)), "finance", 0.9-float64(i)*0.01))
		}
		require.Len(t, rankRelated(src, in, 0.55, 3), 3)
	})
	t.Run("placeholder employer is not a same-employer match", func(t *testing.T) {
		conf := job{Slug: "src", CanonicalID: "c-src", Title: "Accountant", IssuingEntity: "Confidential", Category: "finance"}
		got := rankRelated(conf, []relatedNeighbour{nb("a", "Auditor", "Confidential", "finance", 0.8)}, 0.55, 8)
		require.Len(t, got, 1)
	})
	t.Run("similarity is cosine rounded, not the boosted score", func(t *testing.T) {
		s := job{Slug: "s", CanonicalID: "c-s", Title: "T", Category: "finance", Seniority: "senior", Country: "KE", City: "Nairobi"}
		n := relatedNeighbour{Job: job{Slug: "a", CanonicalID: "c-a", Title: "A", Category: "finance", Seniority: "senior", Country: "KE", City: "Nairobi"}, Distance: 1 - 0.71234}
		got := rankRelated(s, []relatedNeighbour{n}, 0.55, 8)
		require.InDelta(t, 0.712, *got[0].Similarity, 1e-9)
	})
}

func TestRelatedBoost(t *testing.T) {
	base := job{Category: "finance", Seniority: "senior", Country: "KE", City: "Nairobi", Remote: false}
	cases := []struct {
		name string
		c    job
		want float64
	}{
		{"nothing in common", job{Category: "legal", Seniority: "intern", Country: "DE", City: "Berlin"}, 0},
		{"same category", job{Category: "FINANCE"}, 0.03},
		{"same seniority", job{Seniority: "Senior"}, 0.02},
		{"adjacent seniority", job{Seniority: "lead"}, 0.01},
		{"two rungs apart", job{Seniority: "head"}, 0},
		{"same country", job{Country: "ke", City: "Mombasa"}, 0.02},
		{"same city", job{Country: "KE", City: "nairobi"}, 0.03},
		{"same city name other country", job{Country: "UG", City: "Nairobi"}, 0},
		{"everything", job{Category: "finance", Seniority: "senior", Country: "KE", City: "Nairobi"}, 0.08},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.InDelta(t, tc.want, relatedBoost(base, tc.c), 1e-9)
		})
	}
	require.InDelta(t, 0.02, relatedBoost(job{Remote: true}, job{Remote: true}), 1e-9, "both remote")
	require.Zero(t, relatedBoost(job{Remote: true}, job{}), "one remote")
}

func TestSameCompanyBlock(t *testing.T) {
	src := job{Slug: "src", CanonicalID: "c-src", IssuingEntity: "Safaricom &amp; Co PLC"}
	mk := func(slug, title, city string) job {
		return job{Slug: slug, CanonicalID: "c-" + slug, Title: title, City: city, Country: "KE", IssuingEntity: "Safaricom"}
	}
	rows := []job{
		mk("a", "Teller", "Nairobi"), mk("b", "Teller", "Nairobi"), mk("c", "Teller", "Mombasa"),
		mk("src", "Self", ""), {Slug: "x", CanonicalID: "c-src", Title: "Same canonical"}, mk("d", "Driver", ""),
	}
	t.Run("employer listings", func(t *testing.T) {
		got := sameCompanyBlock(src, "safaricom and", rows, 3)
		require.NotNil(t, got.Name)
		require.Equal(t, "Safaricom & Co PLC", *got.Name)
		require.Equal(t, []string{"a", "c", "d"}, relSlugsU(got.Results), "one Teller per office; no self; capped")
		require.Len(t, sameCompanyBlock(src, "safaricom and", rows, 2).Results, 2)
	})
	for _, name := range []string{"Confidential", "Our Client Ltd", "", "  "} {
		t.Run("no list for "+name, func(t *testing.T) {
			got := sameCompanyBlock(job{Slug: "src", IssuingEntity: name}, domain.EmployerKey(name), rows, 6)
			require.Nil(t, got.Name)
			require.NotNil(t, got.Results)
			require.Empty(t, got.Results)
		})
	}
}

func relSlugsU(rs []searchResult) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Slug)
	}
	return out
}

// relatedFake serves a canned database answer.
type relatedFake struct {
	JobsBackend
	rows relatedRows
	err  error
	got  relatedQuery
}

func (f *relatedFake) Related(_ context.Context, _ string, q relatedQuery) (relatedRows, error) {
	f.got = q
	return f.rows, f.err
}

func (f *relatedFake) SearchPage(context.Context, searchRequest) (searchPage, error) {
	return searchPage{Hits: []job{{Slug: "text", CanonicalID: "c-text", Title: "Text Hit", IssuingEntity: "T"}}}, nil
}

func (f *relatedFake) SearchFiltered(context.Context, []map[string]any, int, string) ([]job, error) {
	return nil, nil
}

func TestRelatedHandlerContract(t *testing.T) {
	live := job{Slug: "src", CanonicalID: "c-src", Kind: "job", Title: "Accountant", IssuingEntity: "Acme Ltd", Visibility: visibilityLive, Category: "finance"}
	fake := &relatedFake{rows: relatedRows{
		Source: &live, HasEmbedding: true, CompanyKey: "acme",
		Neighbours:  []relatedNeighbour{nb("n1", "Auditor", "Beta", "finance", 0.8)},
		SameCompany: []job{{Slug: "co1", CanonicalID: "c-co1", Title: "Clerk", IssuingEntity: "Acme"}},
	}}
	do := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/src/related"+query, nil)
		req.SetPathValue("id", "src")
		rec := httptest.NewRecorder()
		relatedHandler(fake)(rec, req)
		return rec
	}

	rec := do("?limit=3&company_limit=2")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	require.ElementsMatch(t, []string{"source_slug", "similar", "same_company", "count", "results"}, wireKeys(raw))
	require.Equal(t, "src", raw["source_slug"])
	require.EqualValues(t, 1, raw["count"])
	require.Equal(t, raw["similar"], raw["results"], "results repeats similar")
	sim := raw["similar"].([]any)[0].(map[string]any)
	require.Equal(t, "n1", sim["slug"])
	require.InDelta(t, 0.8, sim["similarity"], 1e-9)
	require.Equal(t, "Beta", sim["company"], "a similar item is a search result plus similarity")
	co := raw["same_company"].(map[string]any)
	require.Equal(t, "Acme Ltd", co["name"])
	require.Equal(t, "co1", co["results"].([]any)[0].(map[string]any)["slug"])
	require.Equal(t, relatedQuery{NeighbourFetch: relatedMinFetch, CompanyLimit: 6, CategoryFetch: 6}, fake.got, "company over-fetch is 3x limit, category 2x")

	// Bounds on the query parameters.
	do("?limit=9999&company_limit=9999")
	require.Equal(t, relatedMaxLimit*4, fake.got.NeighbourFetch, "over-fetch is 4x the largest limit")
	require.LessOrEqual(t, fake.got.NeighbourFetch, relatedMaxFetch)
	require.Equal(t, relatedMaxCompanyLimit*3, fake.got.CompanyLimit)
	require.Equal(t, relatedMaxLimit*2, fake.got.CategoryFetch)

	// Nothing close: empty arrays, never null.
	fake.rows.Neighbours, fake.rows.SameCompany, fake.rows.CompanyKey = nil, nil, "confidential"
	fake.rows.Source = &job{Slug: "src", CanonicalID: "c-src", Kind: "job", IssuingEntity: "Confidential", Visibility: visibilityLive}
	rec = do("")
	require.JSONEq(t, `{"source_slug":"src","similar":[],"same_company":{"name":null,"results":[]},"count":0,"results":[]}`, rec.Body.String())

	// Without a vector the similar list is the text fallback, with no similarity.
	fake.rows.HasEmbedding = false
	rec = do("")
	require.Contains(t, rec.Body.String(), `"slug":"text"`)
	require.NotContains(t, rec.Body.String(), "similarity")

	// Not found / gone / backend failure.
	fake.rows.Source = nil
	require.Equal(t, http.StatusNotFound, do("").Code)
	fake.rows.Source = &job{Slug: "src", Visibility: visibilityClosed}
	require.Equal(t, http.StatusGone, do("").Code)
	fake.err = errors.New("boom")
	require.GreaterOrEqual(t, do("").Code, 500)
}

func wireKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// The floor that ships (config default) is the one the quality test and the
// docs are calibrated on.
func TestRelatedFloorDefaultsAgree(t *testing.T) {
	f, ok := reflect.TypeOf(apiConfig{}).FieldByName("RelatedMinSimilarity")
	require.True(t, ok)
	def, err := strconv.ParseFloat(f.Tag.Get("envDefault"), 64)
	require.NoError(t, err)
	require.Equal(t, defaultRelatedMinSimilarity, def, "apiConfig envDefault vs defaultRelatedMinSimilarity")
}

// catRow is a candidate the category probe found (same kind and category),
// with its cosine similarity to the source, or none (sim < 0).
func catRow(slug, title, company, category, country string, sim float64) relatedNeighbour {
	n := relatedNeighbour{
		Job:        job{Slug: slug, CanonicalID: "c-" + slug, Title: title, IssuingEntity: company, Category: category, Country: country, Kind: "job"},
		ByCategory: true,
	}
	if sim < 0 {
		n.NoDistance = true
	} else {
		n.Distance = 1 - sim
	}
	return n
}

func nbIn(slug, title, company, category, country string, sim float64) relatedNeighbour {
	n := nb(slug, title, company, category, sim)
	n.Job.Country = country
	return n
}

// An informal listing's embedding can be dominated by a board's or an
// employer's boilerplate (a cook posted with an NGO's template sits next to
// that NGO's director jobs). Similar jobs rank by what the work is and where
// first: same category and country, then same category elsewhere, then
// listings the category cannot vouch for, those sharing a word of the
// occupation first.
func TestRankRelated_CategoryAndCountryFirst(t *testing.T) {
	cook := job{Slug: "src", CanonicalID: "c-src", Title: "Cook", IssuingEntity: "St. Mary School", Category: "hospitality", Country: "KE"}
	cases := []struct {
		name string
		src  job
		in   []relatedNeighbour
		want []string
	}{
		{"same category and country, then same category elsewhere, then unvouched", cook, []relatedNeighbour{
			nbIn("director", "Country Director", "Relief NGO", "management", "YE", 0.78),
			nbIn("coord", "Field Coordinator", "Relief NGO 2", "", "YE", 0.77),
			nbIn("chef-ng", "Chef", "Hotel NG", "hospitality", "NG", 0.70),
			catRow("chef-ke", "Head Chef", "Hotel KE", "hospitality", "KE", 0.62),
		}, []string{"chef-ke", "chef-ng", "director", "coord"}},
		{"a category row has a lower floor", cook, []relatedNeighbour{
			catRow("waiter", "Waiter", "Cafe KE", "hospitality", "KE", 0.41),
			catRow("manager", "Hotel General Manager", "Hotel KE", "hospitality", "KE", 0.39),
			nbIn("director", "Country Director", "Relief NGO", "management", "YE", 0.78),
		}, []string{"waiter", "director"}},
		{"only an exact category is vouched for by the probe", job{Slug: "src", CanonicalID: "c-src", Title: "Backend Developer", IssuingEntity: "S", Category: "programming", Country: "KE"}, []relatedNeighbour{
			catRow("designer", "Product Designer", "D", "design", "KE", 0.45),
			catRow("dev", "Go Developer", "G", "programming", "KE", 0.45),
		}, []string{"dev"}},
		{"a category row without a vector follows the measured ones of its tier", cook, []relatedNeighbour{
			catRow("novec", "Kitchen Assistant", "Lodge", "hospitality", "KE", -1),
			catRow("vec", "Cateress", "School 2", "hospitality", "KE", 0.50),
		}, []string{"vec", "novec"}},
		{"category rows keep the guards: other field and same employer", cook, []relatedNeighbour{
			catRow("guard", "Watchman", "Farm", "security", "KE", 0.9),
			catRow("colleague", "Matron", "St Mary School", "hospitality", "KE", 0.9),
			catRow("ok", "Cook", "Other School", "hospitality", "KE", 0.45),
		}, []string{"ok"}},
		{"a neighbour found twice keeps the category rule", cook, []relatedNeighbour{
			nbIn("both", "Chef", "Hotel KE", "hospitality", "KE", 0.45),
			catRow("both", "Chef", "Hotel KE", "hospitality", "KE", 0.45),
		}, []string{"both"}},
		{"an unvouched listing sharing a word of the occupation comes first", cook, []relatedNeighbour{
			nbIn("director", "Country Director", "Relief NGO", "management", "YE", 0.80),
			nbIn("headcook", "Head Cook", "Camp", "", "UG", 0.62),
		}, []string{"headcook", "director"}},
		{"at most two from any one other employer", cook, []relatedNeighbour{
			nbIn("d1", "Country Director", "Relief NGO", "management", "YE", 0.80),
			nbIn("d2", "Deputy Director", "Relief NGO", "management", "CD", 0.79),
			nbIn("d3", "Finance Controller", "Relief NGO", "operations", "FR", 0.78),
			nbIn("x", "Programme Officer", "Other NGO", "", "NG", 0.70),
		}, []string{"d1", "d2", "x"}},
		{"an uncategorised source ranks by closeness", job{Slug: "src", CanonicalID: "c-src", Title: "Helper", IssuingEntity: "Home", Country: "KE"}, []relatedNeighbour{
			nbIn("b", "Cleaner", "B", "cleaning", "KE", 0.70),
			nbIn("a", "House Help", "A", "domestic-work", "UG", 0.80),
		}, []string{"a", "b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := rankRelated(tc.src, tc.in, 0.55, 8)
			slugs := make([]string, 0, len(got))
			for _, g := range got {
				slugs = append(slugs, g.Slug)
			}
			require.Equal(t, tc.want, slugs)
		})
	}
}

func TestRankRelated_SimilarityOmittedWithoutAVector(t *testing.T) {
	cook := job{Slug: "src", CanonicalID: "c-src", Title: "Cook", IssuingEntity: "S", Category: "hospitality", Country: "KE"}
	got := rankRelated(cook, []relatedNeighbour{catRow("a", "Chef", "H", "hospitality", "KE", -1)}, 0.55, 8)
	require.Len(t, got, 1)
	require.Nil(t, got[0].Similarity, "no vector, no similarity claimed")
}

func TestOccupationOverlap(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"Cook", "Head Cook", true},
		{"Cook", "Country Director", false},
		{"Senior Accountant", "Accountant II", true},
		{"Senior Accountant", "Senior Designer", false}, // seniority words are not the occupation
		{"Driver", "Driver/Messenger", true},
		{"", "Cook", false},
	}
	for _, tc := range cases {
		t.Run(tc.a+"/"+tc.b, func(t *testing.T) {
			require.Equal(t, tc.want, occupationOverlap(tc.a, tc.b))
		})
	}
}
