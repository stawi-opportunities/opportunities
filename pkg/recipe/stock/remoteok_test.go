package stock

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// RemoteOK's API (remoteok.com/api, read 2026-12-10) serves its JSON as
// UTF-8, but 91 of the 100 descriptions were decoded as Latin-1 and encoded
// again before they reached the feed: "Weâ\u0080\u0099re", "acquiringÂ and".
// The fixture is a real response trimmed to the legal notice, three such
// listings and one clean one (descriptions cut to 1,200 characters). The
// recipe repairs the descriptions where it reads them. Titles keep the
// feed's text here: they are part of the listing's identity (its hard key),
// and crawlaccept repairs them after that is built.
func TestRemoteOKRecipeRepairsTheFeedsDoubleEncodedText(t *testing.T) {
	body, err := os.ReadFile("testdata/remoteok-api.json")
	require.NoError(t, err)
	require.Contains(t, string(body), "Â ", "the fixture holds the feed's broken text")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	rec := Get("remoteok")
	require.NotNil(t, rec)
	rec.List.Endpoint = srv.URL + "/api"

	items, _ := runPass(t, *rec, domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}})

	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		if it.Title == "" {
			continue // the feed's legal notice: no listing, refused at accept
		}
		by[it.Attributes["external_id"].(string)] = it
		assert.Falsef(t, domain.HasMojibake(it.Description), "%s: still double-encoded: %q", it.Title, it.Description)
		for _, broken := range []string{"Â\u00a0", "â\u0080", "â€", "Ã©"} {
			assert.NotContainsf(t, it.Description, broken, "%s", it.Title)
		}
	}
	require.Len(t, by, 4)
	valsoft := by["remote-payroll-compliance-coordinator-valsoft-corporation-1138805"]
	assert.Contains(t, valsoft.Description, "acquiring and developing vertical market software")
	assert.Contains(t, by["remote-senior-accountant-valsoft-corporation-1138804"].Description, "We’re a growing software organization")
	clean := by["remote-account-manager-local-lead-generation-bad-marketing-1138775"]
	assert.False(t, strings.ContainsAny(clean.Description, "Ãâ"), "a clean listing passes through")
	assert.NotEmpty(t, clean.Description)
}
