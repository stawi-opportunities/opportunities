package recipe

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

type httptestFetcher struct{ client *http.Client }

func (f httptestFetcher) Get(ctx context.Context, url string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if rerr != nil {
			break
		}
	}
	return buf, resp.StatusCode, nil
}

func TestExecutor_APIPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[
			{"title":"Go Eng","description":"A description that is definitely longer than fifty characters for sure.","company":"ACME","apply":"https://x.io/j/1","country":"KE"},
			{"title":"Py Eng","description":"Another description that is also longer than fifty characters total.","company":"BETA","apply":"https://x.io/j/2","country":"NG"}
		]}`))
	}))
	defer srv.Close()

	rec := func(path string) FieldExtractor { return FieldExtractor{From: []string{"record"}, JSONPath: path} }
	r := &Recipe{
		Acquisition: "api",
		Kind:        KindRule{Mode: "source_default"},
		List:        ListRule{Mode: "api", Endpoint: "/api/jobs", ItemsPath: "$.jobs", Pagination: Pagination{Mode: "none"}},
		Detail: DetailRule{
			RecordSource:  "record",
			Title:         rec("$.title"),
			Description:   rec("$.description"),
			IssuingEntity: rec("$.company"),
			ApplyURL:      rec("$.apply"),
			AnchorCountry: rec("$.country"),
		},
	}
	e := NewExecutor(r, httptestFetcher{client: srv.Client()})
	src := jobSource()
	src.BaseURL = srv.URL

	items, raw, status, _, err := e.apiPage(context.Background(), src, srv.URL+"/api/jobs", "")
	require.NoError(t, err)
	assert.Equal(t, 200, status)
	assert.NotEmpty(t, raw)
	require.Len(t, items, 2)
	assert.Equal(t, "Go Eng", items[0].Title)
	assert.Equal(t, "ACME", items[0].IssuingEntity)
	assert.Equal(t, "KE", items[0].AnchorLocation.Country)
	assert.Equal(t, "Py Eng", items[1].Title)
}

// An api page refused for its credential is "authorisation pending":
// any 401, and a 403 whose body names the key or appname (ReliefWeb's
// unapproved appname). A WAF or block-page 403 is an ordinary failure.
func TestAPIPageAuthorizationPending(t *testing.T) {
	rec := &Recipe{Acquisition: "api", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List:   ListRule{Mode: "api", Endpoint: "https://api.example.org/v2/jobs", ItemsPath: "$.data", Pagination: Pagination{Mode: "none"}},
		Detail: DetailRule{RecordSource: "record"}}
	cases := []struct {
		name    string
		status  int
		body    string
		pending bool
	}{
		{"reliefweb unapproved appname", 403, `{"status":403,"time":13,"error":{"type":"AccessDeniedHttpException","message":"You are not using an approved appname. Kindly request an appname from ReliefWeb here: https:\/\/apidoc.reliefweb.int\/#appname"}}`, true},
		{"401 without body", 401, "", true},
		{"403 invalid api key", 403, `{"error":"Invalid API key"}`, true},
		{"403 waf block page", 403, `<html><title>Attention Required! | Cloudflare</title>Sorry, you have been blocked</html>`, false},
		{"403 empty", 403, "", false},
		{"500", 500, "oops", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := NewExecutor(rec, statusFetcher{status: tc.status, body: tc.body})
			_, _, got, _, _, err := ex.Page(context.Background(), domain.Source{BaseURL: "https://api.example.org"}, PageState{})
			require.Error(t, err)
			assert.Equal(t, tc.status, got)
			assert.Equal(t, tc.pending, errors.Is(err, ErrAuthorizationPending), "err = %v", err)
		})
	}
}

type statusFetcher struct {
	status int
	body   string
}

func (f statusFetcher) Get(context.Context, string) ([]byte, int, error) {
	return []byte(f.body), f.status, nil
}
