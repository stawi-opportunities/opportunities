package stock

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Rwanda's public service recruitment portal (MIFOTRA, 2026-11-30): its
// open-advertisements API answers the bytes of a zlib stream keyed by
// index, which the portal's own page inflates. The real response holds 28
// open adverts. Each listing links to the portal's own deep link for the
// advert (/?q= base64 of its id). One unpaginated response is not vouched
// for as the whole board: listings expire by their closing date.
func TestMifotraRecipeOnTheRealEncodedResponse(t *testing.T) {
	body, err := os.ReadFile("testdata/mifotra-open-advertisements.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/recruitment/open-advertisements" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := *Get("mifotra-rw")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(),
		domain.Source{BaseURL: srv.URL, Country: "RW", Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, recipe.TruncatedUnpaginated, e.Truncation())
	require.Len(t, items, 28)

	ids := map[string]bool{}
	for _, it := range items {
		assert.Equal(t, "RW", it.AnchorLocation.Country)
		assert.NotEmpty(t, it.IssuingEntity)
		assert.Greater(t, len(it.Description), 100, it.Title)
		require.NotNil(t, it.Deadline, it.Title)
		require.NotNil(t, it.PostedAt, it.Title)
		u, err := url.Parse(it.ApplyURL)
		require.NoError(t, err)
		assert.Equal(t, "/", u.Path)
		raw, err := base64.StdEncoding.DecodeString(u.Query().Get("q"))
		require.NoError(t, err)
		var q struct{ ID string }
		require.NoError(t, json.Unmarshal(raw, &q))
		ids[q.ID] = true
	}
	assert.Len(t, ids, 28, "one deep link per advert")

	first := items[0]
	assert.Equal(t, "Senior Civil Engineer", first.Title)
	assert.Equal(t, "Ministry in charge of Emergency Management", first.IssuingEntity)
	assert.Equal(t, "2026-12-08", first.Deadline.Format("2006-01-02"))
	assert.True(t, ids["2611000331"])
}

// A response that is not the encoded payload (an error page, a changed
// API) fails the page rather than yielding nothing.
func TestMifotraRecipeFailsOnAPlainResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"1","positionName":"x"}]`))
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("mifotra-rw")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	_, _, _, _, _, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, recipe.PageState{})
	require.ErrorContains(t, err, "zlib byte object")
}
