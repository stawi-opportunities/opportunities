package business

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

func TestMatchingClientPortfolio(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		wantErr   error
		wantLinks []string
		wantPhoto int
	}{
		{
			name:   "keeps only http(s) links and photo URLs",
			status: http.StatusOK,
			body: `{"photos":[{"id":"a","url":"https://m/p/a/full?sig=1","thumb_url":"https://m/p/a/thumb?sig=1"},
			                 {"id":"b","url":"javascript:alert(1)","thumb_url":"https://m/p/b/thumb"}],
			        "work":[{"title":"Mason"}],
			        "links":[{"url":"https://ok.example/x"},{"url":"data:text/html,x"}]}`,
			wantLinks: []string{"https://ok.example/x"},
			wantPhoto: 1,
		},
		{name: "matching down", status: http.StatusBadGateway, body: `{}`, wantErr: models.ErrUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/_internal/portfolio", r.URL.Path)
				require.Equal(t, "prof-1", r.URL.Query().Get("profile_id"))
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p, err := MatchingClient{HTTP: srv.Client(), BaseURL: srv.URL}.Portfolio(t.Context(), "prof-1")
			if tc.wantErr != nil {
				require.True(t, errors.Is(err, tc.wantErr), "got %v", err)
				return
			}
			require.NoError(t, err)
			require.Len(t, p.Photos, tc.wantPhoto)
			var links []string
			for _, l := range p.Links {
				links = append(links, l.URL)
			}
			require.Equal(t, tc.wantLinks, links)
			require.Equal(t, "Mason", p.Work[0].Title)
		})
	}
}
