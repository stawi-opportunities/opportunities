package stock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// runTenant crawls one tenant of a multi-tenant ATS recipe against its
// recorded board and returns what the Africa filter keeps.
func runTenant(t *testing.T, name, tenant, file, pathPrefix string) []domain.ExternalOpportunity {
	t.Helper()
	body, err := os.ReadFile("testdata/" + file)
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != pathPrefix+tenant && r.URL.Path != pathPrefix+tenant+"/jobs" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, LoadDir(repoDir))
	rec := *Get(name)
	require.Contains(t, rec.List.Tenants, tenant)
	u := rec.List.Endpoint
	u = srv.URL + u[strings.Index(u[len("https://"):], "/")+len("https://"):]
	rec.List.Endpoint = u
	rec.List.Tenants = []string{tenant}
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	require.True(t, done)
	assert.Empty(t, e.Truncation())
	return items
}

func places(items []domain.ExternalOpportunity) []string {
	var out []string
	for _, it := range items {
		c := ""
		if it.AnchorLocation != nil {
			c = it.AnchorLocation.Country
		}
		out = append(out, it.LocationText+"|"+c)
	}
	sort.Strings(out)
	return out
}

// The Ashby and Greenhouse tenants added in batch 4, on their real boards
// (2026-11-30, some boards cut to a few postings): the Africa filter keeps
// the East African, Egyptian, Moroccan, Ivorian and Nigerian roles and
// drops Riyadh, Sofia, London, Barcelona, Singapore and the rest. Talent
// Safari's "Anywhere" community post and Taptap Send's "Global" role are
// open to Africa.
func TestBatch4ATSTenantsKeepTheirAfricanRoles(t *testing.T) {
	cases := []struct {
		recipe, tenant, file, prefix string
		want                         []string
	}{
		{"ashby-africa", "talentsafari", "ashby-talentsafari.json", "/posting-api/job-board/", []string{
			"Anywhere|", "Kampala|UG", "Kampala|UG", "Kampala|UG", "Kampala|UG", "Kenya|KE", "Kigali|RW",
			"Nairobi|KE", "Nairobi|KE", "Nairobi|KE", "Nairobi|KE", "Nairobi|KE", "Nairobi|KE", "Nairobi|KE", "Nairobi|KE", "Nairobi|KE",
		}},
		{"ashby-africa", "thndr", "ashby-thndr.json", "/posting-api/job-board/", []string{
			"Cairo Office|EG", "Cairo Office|EG", "Cairo Office|EG", "Cairo Office|EG",
		}},
		{"ashby-africa", "taptapsend", "ashby-taptapsend.json", "/posting-api/job-board/", []string{"Casablanca|MA", "Global|"}},
		{"greenhouse-africa", "thunes", "greenhouse-thunes.json", "/v1/boards/", []string{"Cote d'Ivoire|CI", "Nairobi, Nairobi, Kenya|KE"}},
		{"greenhouse-africa", "newglobesandbox", "greenhouse-newglobesandbox.json", "/v1/boards/", []string{
			"Katsina, Katsina, Nigeria|NG", "Katsina, Katsina, Nigeria|NG", "Lagos, Nigeria|NG", "Lagos, Nigeria|NG",
		}},
		// Educate! (education NGO, 2026-12-04): "East Africa" and
		// "Global" are kept as an African employer's unrecognised places;
		// the US West Coast philanthropy role is dropped.
		{"greenhouse-africa", "educate", "greenhouse-educate.json", "/v1/boards/", []string{
			"East Africa|", "Global|", "Kampala - Uganda|UG", "Tanzania|TZ", "Uganda|UG",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.tenant, func(t *testing.T) {
			items := runTenant(t, tc.recipe, tc.tenant, tc.file, tc.prefix)
			assert.Equal(t, tc.want, places(items))
			for _, it := range items {
				assert.NotEmpty(t, it.Title)
				assert.NotEmpty(t, it.IssuingEntity)
				assert.True(t, strings.HasPrefix(it.ApplyURL, "https://"), it.ApplyURL)
			}
		})
	}
}

// Teach For All (2026-12-04) posts remote roles open to a list of
// countries: a role whose list names an African country is kept (five of
// eight); the Asia-Pacific, Americas and Europe roles are dropped.
func TestTeachForAllKeepsRemoteRolesOpenToAfrica(t *testing.T) {
	items := runTenant(t, "greenhouse-africa", "teachforall", "greenhouse-teachforall.json", "/v1/boards/")

	require.Len(t, items, 5)
	for _, it := range items {
		assert.Contains(t, it.LocationText, "Kenya", it.Title)
		assert.NotContains(t, it.Title, "Asia Pacific")
		assert.NotContains(t, it.Title, "Americas")
		assert.NotContains(t, it.Title, "(Europe)")
		assert.Equal(t, "Teach For All", it.IssuingEntity)
	}
}
