package stock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// KEMRI's e-recruitment portal (erecruitment.kemri.go.ke:7070, 2026-12-02):
// its landing page is a table of the 30 open vacancies (contract posts and
// internships), each linking to /Home/SingleJobView/{ref}. The list and
// two vacancy pages are real. Dates are month first, two-digit years
// ("12/06/26 12:00:00 PM"), East Africa Time. The one unpaginated list is read as a window:
// a pass never takes listings down (an empty list between recruitment
// rounds expires nothing); vacancies leave by their closing date.
func TestKEMRIRecipeOnRealPages(t *testing.T) {
	list, err := os.ReadFile("testdata/kemri-list.html")
	require.NoError(t, err)
	contract, err := os.ReadFile("testdata/kemri-detail-VN01029.html")
	require.NoError(t, err)
	internship, err := os.ReadFile("testdata/kemri-detail-VN01047.html")
	require.NoError(t, err)
	emptyList := regexp.MustCompile(`(?s)<tbody>.*?</tbody>`).ReplaceAll(list, []byte("<tbody></tbody>"))
	require.NotContains(t, string(emptyList), "SingleJobView")

	cases := []struct {
		name      string
		list      []byte
		failing   string
		wantItems int
	}{
		{"30 open vacancies", list, "", 30},
		{"a vacancy page that fails is skipped", list, "/Home/SingleJobView/VN01040", 29},
		{"no vacancies: nothing listed, nothing taken down", emptyList, "", 0},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/":
					_, _ = w.Write(tc.list)
				case r.URL.Path == tc.failing:
					http.Error(w, "boom", http.StatusInternalServerError)
				case r.URL.Path == "/Home/SingleJobView/VN01047":
					_, _ = w.Write(internship)
				case strings.HasPrefix(r.URL.Path, "/Home/SingleJobView/"):
					_, _ = w.Write(contract)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			rec := *Get("kemri-erecruitment")
			require.Equal(t, 3000, rec.List.Pagination.DelayMs)
			rec.List.Pagination.DelayMs = 0
			e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
			var items []domain.ExternalOpportunity
			st := recipe.PageState{}
			for range 20 {
				got, _, _, next, done, err := e.Page(context.Background(),
					domain.Source{BaseURL: srv.URL, Country: "KE", Kinds: []string{"job"}}, st)
				require.NoError(t, err)
				items = append(items, got...)
				if done {
					break
				}
				st = next
			}
			assert.Equal(t, recipe.TruncatedFeedWindow, e.Truncation(), "never a complete pass")
			require.Len(t, items, tc.wantItems)
			for _, it := range items {
				assert.Equal(t, "Kenya Medical Research Institute (KEMRI)", it.IssuingEntity)
				assert.Equal(t, "KE", it.AnchorLocation.Country)
				require.NotNil(t, it.Deadline, it.ApplyURL)
				require.NotNil(t, it.PostedAt, it.ApplyURL)
				if strings.HasSuffix(it.ApplyURL, "/VN01047") {
					assert.Equal(t, "BSc Information Technology/Computer Science/Computer Engineering Internship - Nairobi", it.Title)
					assert.Equal(t, "2026-12-12T14:00:00Z", it.Deadline.UTC().Format(time.RFC3339))
					assert.Equal(t, "Internship", it.Attributes["employment_type"])
					continue
				}
				assert.Equal(t, "Laboratory Technologists - Kilifi", it.Title)
				assert.Equal(t, "KEMRI Wellcome Trust Research Programme - Kilifi", it.LocationText)
				assert.Equal(t, "2026-12-06T09:00:00Z", it.Deadline.UTC().Format(time.RFC3339))
				assert.Equal(t, "2026-11-15T21:00:00Z", it.PostedAt.UTC().Format(time.RFC3339), "midnight in Nairobi")
				assert.Equal(t, "Contract", it.Attributes["employment_type"])
				assert.Contains(t, it.Description, "KMLTTB")
			}
		})
	}
}
