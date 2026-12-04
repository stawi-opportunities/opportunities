package stock

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Rotana Hotels (careers.rotana.com, 2026-12-04) publishes its board on
// Workable; the public widget feed lists every published job in one
// response (360 on the day: UAE, Jordan, Qatar, Saudi Arabia, Iraq,
// Bahrain, Egypt, Turkey, Lebanon, Tanzania). A Gulf group hiring
// internationally, so the board is read worldwide (no market filter) and
// a pass is complete. The fixture is four real records of that response.
func TestRotanaWorkableRecipeReadsTheWholeBoard(t *testing.T) {
	body, err := os.ReadFile("testdata/workable-rotana-hotels.json")
	require.NoError(t, err)
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/widget/accounts/rotana-hotels" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	require.NoError(t, LoadDir(repoDir))
	got := Get("rotana-workable")
	require.NotNil(t, got, "rotana-workable stock recipe")
	rec := *got
	rec.List.Pagination.DelayMs = 0

	items := runPages(t, newTestExecutor(&rec), domain.Source{BaseURL: srv.URL + "/rotana-hotels", Kinds: []string{"job"}})

	assert.Equal(t, "details=true", query, "descriptions come with the list")
	require.Len(t, items, 4, "every location kept: the board is read worldwide")
	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.ApplyURL] = it
		assert.Equal(t, "Rotana Hotels", it.IssuingEntity)
		assert.NotContains(t, it.Description, "<p>", "the HTML body is read as text")
		assert.Greater(t, len(it.Description), 500)
		assert.Equal(t, "Full-time", it.Attributes["employment_type"])
	}
	cases := []struct {
		url, title, country, location, posted, hotel string
	}{
		{"https://apply.workable.com/j/57A8E075DD", "Chief Accountant", "TZ", "Dar es Salaam, Tanzania, United Republic of", "2026-11-12", "Johari Rotana"},
		{"https://apply.workable.com/j/257C3C2227", "Audiovisual Technician", "EG", "Sharm El-Sheikh, Egypt", "2026-12-02", "Grand Rotana Resort & Spa"},
		{"https://apply.workable.com/j/7AAC05513E", "A/C Technician", "AE", "Dubai, United Arab Emirates", "2026-11-06", "Amwaj Rotana JBR"},
		{"https://apply.workable.com/j/0BF6CE756B", "A/C Supervisor", "LB", "Beirut, Lebanon", "2026-11-06", "Raouche Arjaan by Rotana"},
	}
	for _, tc := range cases {
		t.Run(tc.title, func(t *testing.T) {
			it, ok := by[tc.url]
			require.True(t, ok, "listed under its Workable job page")
			assert.Equal(t, tc.title, it.Title)
			assert.Equal(t, tc.country, it.AnchorLocation.Country)
			assert.Equal(t, tc.location, it.LocationText)
			require.NotNil(t, it.PostedAt)
			assert.Equal(t, tc.posted, it.PostedAt.Format("2006-01-02"))
			assert.Equal(t, tc.hotel, it.Attributes["department"])
			assert.False(t, it.Remote)
			assert.Nil(t, it.Deadline, "the widget carries no closing date")
		})
	}
}
