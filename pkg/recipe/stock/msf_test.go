package stock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// MSF Eastern Africa's careers portal (careers.msf.or.ke, 2026-12-02): its
// own page reads every published vacancy from /api/bc/job-vacancies (no
// login), each posting's body base64-encoded HTML. The fixture is the real
// response (five vacancies, three past their deadline) with the staff
// names it carries blanked. One unpaginated response is never vouched for
// as the whole board; vacancies leave by their deadline. An internal
// advert is refused.
func TestMSFEasternAfricaRecipeOnTheRealAPI(t *testing.T) {
	body, err := os.ReadFile("testdata/msf-ea-job-vacancies.json")
	require.NoError(t, err)
	var query map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/bc/job-vacancies" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.Query()
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("msf-eastern-africa")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(),
		domain.Source{BaseURL: srv.URL, Country: "KE", Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, recipe.TruncatedUnpaginated, e.Truncation(), "never a complete pass")
	assert.Equal(t, []string{"startDate desc"}, query["$orderby"])
	require.Len(t, items, 5)
	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.ApplyURL] = it
		assert.Equal(t, "Médecins Sans Frontières (MSF) Eastern Africa", it.IssuingEntity)
		assert.Equal(t, "KE", it.AnchorLocation.Country)
		assert.NotContains(t, it.Description, "<span", "the HTML body is decoded to text")
		assert.Greater(t, len(it.Description), 500)
	}
	// "(Internal Advert)": only staff may apply, so the posting has no
	// title and the accept gate refuses it.
	assert.Empty(t, by[srv.URL+"/jobs/JOB0328"].Title)
	assert.Equal(t, "DEPLOYMENT OFFICER, SDE", by[srv.URL+"/jobs/JOB0318"].Title)
	it, ok := by[srv.URL+"/jobs/JOB0341"]
	require.True(t, ok, "listed under the portal's own job page")
	assert.Equal(t, "Procurement Team Leader", it.Title)
	assert.Equal(t, "Nairobi, Kenya", it.LocationText)
	assert.Contains(t, it.Description, "MSF Eastern Africa is looking for a Procurement")
	require.NotNil(t, it.Deadline)
	assert.Equal(t, "2026-12-11", it.Deadline.Format("2006-01-02"))
	require.NotNil(t, it.PostedAt)
	assert.Equal(t, "2026-11-26", it.PostedAt.Format("2006-01-02"))
	assert.Equal(t, "FIXED", it.Attributes["employment_type"])
}

// The Recruitee boards of MSF (2026-12-02), on their real API responses:
// the West and Central Africa section's Abidjan post is kept; the
// international office's Paris and Brussels posts are not.
func TestRecruiteeAfricaRecipeOnRealBoards(t *testing.T) {
	boards := map[string]string{
		"medecinssansfrontiereswaca": "testdata/recruitee-medecinssansfrontiereswaca.json",
		"msf":                        "testdata/recruitee-msf.json",
		// Julius Berger (2026-12-04), trimmed: two Abuja roles, one in
		// Germany and its standing open application for Nigeria.
		"juliusbergerinternationalgmbh": "testdata/recruitee-juliusbergerinternationalgmbh.json",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant, ok := strings.CutPrefix(r.URL.Path, "/t/")
		tenant, ok2 := strings.CutSuffix(tenant, "/api/offers/")
		file, known := boards[tenant]
		if !ok || !ok2 || !known {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile(file) //nolint:gosec // repo fixture
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("recruitee-africa")
	require.Equal(t, "https://{tenant}.recruitee.com/api/offers/", rec.List.Endpoint)
	require.ElementsMatch(t, []string{"medecinssansfrontiereswaca", "msf", "juliusbergerinternationalgmbh"}, rec.List.Tenants)
	rec.List.Endpoint = srv.URL + "/t/{tenant}/api/offers/"
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	var items []domain.ExternalOpportunity
	st := recipe.PageState{}
	for range 5 {
		got, _, _, next, done, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, st)
		require.NoError(t, err)
		items = append(items, got...)
		if done {
			break
		}
		st = next
	}
	assert.Empty(t, e.Truncation(), "every tenant's whole board read")
	// MSF's one African offer and Julius Berger's two Abuja roles; the
	// German role is filtered out and the open application
	// ("Initiativbewerbung") is not a listing (exclude_records).
	require.Len(t, items, 3)
	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.Title] = it
		assert.NotContains(t, it.Title, "Initiativbewerbung")
	}
	for _, title := range []string{"Maschinenführer und Einbaumeister (m/w/d)", "(Senior) Accountant (m/f/x)"} {
		jb, ok := by[title]
		require.True(t, ok, title)
		require.NotNil(t, jb.AnchorLocation, title)
		assert.Equal(t, "NG", jb.AnchorLocation.Country, title)
	}
	it := by["LE/LA SPÉCIALISTE RH/ RÉFÉRENT(E) HOMÈRE"]
	assert.Equal(t, "LE/LA SPÉCIALISTE RH/ RÉFÉRENT(E) HOMÈRE", it.Title)
	assert.Equal(t, "Medecins Sans Frontières-WaCA", it.IssuingEntity)
	assert.Equal(t, "CI", it.AnchorLocation.Country)
	assert.Equal(t, "https://medecinssansfrontiereswaca.recruitee.com/o/lela-specialiste-rh-referente-homere", it.ApplyURL)
	require.NotNil(t, it.Deadline)
	assert.Equal(t, "2026-12-18", it.Deadline.Format("2006-01-02"))
	require.NotNil(t, it.PostedAt)
	assert.Contains(t, it.Description, "Médecins Sans Frontières")
}
