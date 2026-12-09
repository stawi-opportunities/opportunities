package recipe

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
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

	items, raw, status, _, err := e.apiPage(context.Background(), src, srv.URL+"/api/jobs", "", nil)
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
		{"403 bare unauthorized (no credential named)", 403, `<h1>Unauthorized</h1><p>You are not authorized to view this page</p>`, false},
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

// pageFetcher answers page 1 with records and closes page 2 (opt-out list).
type pageFetcher struct{}

func (pageFetcher) Get(_ context.Context, u string) ([]byte, int, error) {
	if strings.Contains(u, "page=2") {
		return nil, 0, fmt.Errorf("get: %w", crawlpolicy.ErrOptedOut)
	}
	return []byte(`{"data":[{"t":"Engineer","d":"A long enough description for the role to pass.","e":"Acme","u":"https://x/1"}]}`), 200, nil
}

// A later page on the opt-out list ends the pass there (truncated); the
// source is not closed. A closed first page is still the source's closure.
func TestAPIPaging_LaterClosedPageTruncates(t *testing.T) {
	rec := &Recipe{Acquisition: "api", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "api", Endpoint: "https://api.example.org/jobs", ItemsPath: "$.data",
			Pagination: Pagination{Mode: "page_param", Param: "page"}},
		Detail: DetailRule{RecordSource: "record",
			Title:         FieldExtractor{From: []string{"record"}, JSONPath: "$.t"},
			Description:   FieldExtractor{From: []string{"record"}, JSONPath: "$.d"},
			IssuingEntity: FieldExtractor{From: []string{"record"}, JSONPath: "$.e"},
			ApplyURL:      FieldExtractor{From: []string{"record"}, JSONPath: "$.u"}}}
	src := domain.Source{BaseURL: "https://api.example.org"}
	ex := NewExecutor(rec, pageFetcher{})
	items, _, _, next, done, err := ex.Page(context.Background(), src, PageState{})
	require.NoError(t, err)
	require.False(t, done)
	require.Len(t, items, 1)
	_, _, _, _, done, err = ex.Page(context.Background(), src, next)
	require.NoError(t, err, "a later closed page does not close the source")
	require.True(t, done)
	require.Equal(t, TruncatedPageClosed, ex.Truncation())
}

type htmlPageFetcher struct{}

func (htmlPageFetcher) Get(_ context.Context, u string) ([]byte, int, error) {
	switch {
	case strings.Contains(u, "page=2"):
		return nil, 0, fmt.Errorf("get: %w", crawlpolicy.ErrOptedOut)
	case strings.Contains(u, "/job/"):
		return []byte(`<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Engineer","description":"A long enough description for the role to pass.","hiringOrganization":{"name":"Acme"}}</script></head></html>`), 200, nil
	}
	return []byte(`<html><body><a href="/job/1">one</a></body></html>`), 200, nil
}

// HTML paging: a later listing page on the opt-out list truncates the pass.
func TestHTMLPaging_LaterClosedPageTruncates(t *testing.T) {
	rec := &Recipe{Acquisition: "structured_data", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "selector", Endpoint: "/jobs", LinkPattern: "/job/",
			Pagination: Pagination{Mode: "page_param", Param: "page"}},
		Detail: DetailRule{RecordSource: "json_ld",
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}}}}
	src := domain.Source{BaseURL: "https://board.example"}
	ex := NewExecutor(rec, htmlPageFetcher{})
	_, _, _, next, done, err := ex.Page(context.Background(), src, PageState{})
	require.NoError(t, err)
	require.False(t, done)
	_, _, _, _, done, err = ex.Page(context.Background(), src, next)
	require.NoError(t, err)
	require.True(t, done)
	require.Equal(t, TruncatedPageClosed, ex.Truncation())
}
