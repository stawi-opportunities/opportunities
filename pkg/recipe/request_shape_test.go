package recipe

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// postFetcher records every POST and answers from pages by the request
// body; a GET is refused, so a POST recipe never silently falls back.
type postFetcher struct {
	pages   map[string]string
	bodies  []string
	headers []map[string]string
}

func (f *postFetcher) Get(context.Context, string) ([]byte, int, error) {
	return nil, 0, errors.New("unexpected GET")
}

func (f *postFetcher) PostH(_ context.Context, _ string, body []byte, headers map[string]string) ([]byte, int, error) {
	f.bodies = append(f.bodies, string(body))
	f.headers = append(f.headers, headers)
	page, ok := f.pages[string(body)]
	if !ok {
		return []byte(`{"data":[]}`), 200, nil
	}
	return []byte(page), 200, nil
}

func postRecipe(list ListRule) *Recipe {
	rec := func(path string) FieldExtractor { return FieldExtractor{From: []string{"record"}, JSONPath: path} }
	list.Mode = "api"
	if list.Endpoint == "" {
		list.Endpoint = "/api/jobs"
	}
	return &Recipe{
		Acquisition: "api",
		Kind:        KindRule{Mode: "fixed", Fixed: "job"},
		List:        list,
		Detail: DetailRule{
			RecordSource:  "record",
			Title:         rec("$.title"),
			Description:   rec("$.description"),
			IssuingEntity: rec("$.employer"),
			ApplyURL:      FieldExtractor{From: []string{"record"}, JSONPath: "$.id", Prefix: "https://board.example/jobs/"},
		},
	}
}

func jobsJSON(ids ...string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf(`{"id":%q,"title":"Cook %s","description":"Cook meals for a school of 400 pupils.","employer":"Acme"}`, id, id))
	}
	return `{"data":[` + strings.Join(parts, ",") + `]}`
}

func drainAll(t *testing.T, e *Executor, src domain.Source) []domain.ExternalOpportunity {
	t.Helper()
	var all []domain.ExternalOpportunity
	st := PageState{}
	for range 50 {
		items, _, _, next, done, err := e.Page(context.Background(), src, st)
		require.NoError(t, err)
		all = append(all, items...)
		if done {
			return all
		}
		st = next
	}
	t.Fatal("never done")
	return nil
}

func TestPostBodyPagesWithThePageNumberInTheBody(t *testing.T) {
	f := &postFetcher{pages: map[string]string{
		`{"page":0,"size":2}`: jobsJSON("1", "2"),
		`{"page":1,"size":2}`: jobsJSON("3"),
	}}
	r := postRecipe(ListRule{
		Method:     "POST",
		Body:       `{"page":{page},"size":2}`,
		ItemsPath:  "$.data",
		Headers:    map[string]string{"Accept": "application/json", "Content-Type": "application/json; charset=utf-8"},
		Pagination: Pagination{Mode: "page_param", FirstPage: new(int)},
	})
	require.NoError(t, r.Validate())
	e := NewExecutor(r, f)
	src := jobSource()
	src.BaseURL = "https://board.example"
	items := drainAll(t, e, src)

	require.Len(t, items, 3)
	assert.Equal(t, []string{`{"page":0,"size":2}`, `{"page":1,"size":2}`, `{"page":2,"size":2}`}, f.bodies)
	assert.Equal(t, TruncatedAmbiguousEnd, e.Truncation(), "an empty page past the first ends the crawl, as for GET")
	for _, h := range f.headers {
		assert.Equal(t, "application/json; charset=utf-8", h["Content-Type"], "the recipe's own content type wins")
		assert.Equal(t, "application/json", h["Accept"])
	}
}

func TestPostBodyNeedsAFetcherThatCanPost(t *testing.T) {
	r := postRecipe(ListRule{Method: "POST", Body: `{"q":1}`, ItemsPath: "$.data", Pagination: Pagination{Mode: "none"}})
	e := NewExecutor(r, &recordingFetcher{})
	_, _, _, _, _, err := e.Page(context.Background(), jobSource(), PageState{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "POST")
}

func TestHTTPFetcherPostsThroughAGetterThatCanPost(t *testing.T) {
	_, _, err := NewHTTPFetcher(getOnly{}).PostH(context.Background(), "https://x.example/", []byte(`{}`), nil)
	require.Error(t, err, "a getter that cannot POST is refused, never sent as a GET")
}

type getOnly struct{}

func (getOnly) Get(context.Context, string, map[string]string) ([]byte, int, error) {
	return nil, 200, nil
}

func TestCompleteResponse(t *testing.T) {
	cases := []struct {
		name      string
		complete  bool
		response  string
		wantItems int
		wantTrunc string
	}{
		{"an unpaginated feed is never complete", false, jobsJSON("1", "2"), 2, TruncatedUnpaginated},
		{"the whole board in one response is complete", true, jobsJSON("1", "2"), 2, ""},
		{"an empty whole board observes nothing and stays complete", true, `{"data":[]}`, 0, ""},
		{"errors beside the data are partial", true, `{"errors":[{"message":"x"}],"data":` + strings.TrimPrefix(strings.TrimSuffix(jobsJSON("1"), "}"), `{"data":`) + `}`, 1, TruncatedResponseErrors},
		{"an empty errors list is no error", true, `{"errors":[],"data":[]}`, 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &postFetcher{pages: map[string]string{`{"q":1}`: tc.response}}
			r := postRecipe(ListRule{Method: "POST", Body: `{"q":1}`, ItemsPath: "$.data", CompleteResponse: tc.complete, Pagination: Pagination{Mode: "none"}})
			require.NoError(t, r.Validate())
			e := NewExecutor(r, f)
			items, _, _, _, done, err := e.Page(context.Background(), jobSource(), PageState{})
			require.NoError(t, err)
			assert.True(t, done)
			assert.Len(t, items, tc.wantItems)
			assert.Equal(t, tc.wantTrunc, e.Truncation())
		})
	}
}

func TestExcludeRecords(t *testing.T) {
	resp := `{"data":[
		{"id":"1","title":"Cook","description":"Cook for a school.","employer":"Acme","closed":false},
		{"id":"2","title":"Test Position2","description":"x","employer":"TEST SYSTEM EMPLOYER","closed":false},
		{"id":"3","title":"Driver","description":"Drive a lorry.","employer":"Acme","closed":true},
		{"id":"4","title":"Guard","description":"Guard a gate.","employer":"Acme"}
	]}`
	r := postRecipe(ListRule{
		Method: "POST", Body: `{}`, ItemsPath: "$.data", Pagination: Pagination{Mode: "none"},
		ExcludeRecords: map[string]string{"$.employer": `(?i)\btest\b`, "$.closed": `^true$`},
	})
	require.NoError(t, r.Validate())
	e := NewExecutor(r, &postFetcher{pages: map[string]string{`{}`: resp}})
	items, _, _, _, _, err := e.Page(context.Background(), jobSource(), PageState{})
	require.NoError(t, err)
	var titles []string
	for _, it := range items {
		titles = append(titles, it.Title)
	}
	assert.Equal(t, []string{"Cook", "Guard"}, titles, "test postings and closed adverts are not listings; a missing field excludes nothing")
}

const advertTable = `<html><body><table id="ads">
<tr><td>##</td><td>Advert</td><td>Position</td><td>Close</td><td></td></tr>
<tr><td>1</td><td>82/2025</td><td>Driver[2]</td><td>08-07-2025</td><td><a title="Details" href="javascript:x()">Details</a></td></tr>
<tr><td>2</td><td>83/2025</td><td> Clerical  Officer </td><td>09-07-2025</td><td><a title="Details" href="javascript:x()">Details</a></td></tr>
<tr><td>3</td><td>83/2025</td><td>Clerical Officer copy</td><td>09-07-2025</td><td><a title="Details" href="javascript:x()">Details</a></td></tr>
<tr><td>4</td><td>84/2025</td><td></td><td>09-07-2025</td><td><a title="Details" href="javascript:x()">Details</a></td></tr>
</table></body></html>`

// fullAdvertTable is advertTable with a title and its own advert number
// in every row.
func fullAdvertTable() string {
	t := strings.Replace(advertTable, `<tr><td>4</td><td>84/2025</td><td></td>`, `<tr><td>4</td><td>84/2025</td><td>Cook</td>`, 1)
	return strings.Replace(t, `<tr><td>3</td><td>83/2025</td>`, `<tr><td>3</td><td>85/2025</td>`, 1)
}

type staticFetcher struct {
	body  string
	calls int
}

func (f *staticFetcher) Get(context.Context, string) ([]byte, int, error) {
	f.calls++
	return []byte(f.body), 200, nil
}

func inlineRecipe() *Recipe {
	xp := func(x string, tr ...string) FieldExtractor {
		return FieldExtractor{From: []string{"xpath"}, XPath: x, Transform: tr}
	}
	apply := xp("//tr/td[2]", "collapse_ws", "absolute_url")
	apply.Prefix = "/ads.aspx#advert-"
	desc := xp("//tr/td[position()=2 or position()=3]", "collapse_ws")
	desc.Join = "; "
	return &Recipe{
		Acquisition: "selectors",
		Kind:        KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{
			Mode: "selector", Endpoint: "/ads.aspx", ItemSelector: "table#ads tr:has(a[title='Details'])",
			InlineItems: true, Pagination: Pagination{Mode: "none"},
		},
		Detail: DetailRule{
			RecordSource:  "html",
			Title:         xp("//tr/td[3]", "collapse_ws", "strip_index_suffix"),
			Description:   desc,
			IssuingEntity: FieldExtractor{From: []string{"const"}, Const: "PSC"},
			ApplyURL:      apply,
			Deadline:      xp("//tr/td[4]", "parse_date"),
		},
	}
}

func TestInlineItemsReadEveryTableRowAsAListing(t *testing.T) {
	r := inlineRecipe()
	require.NoError(t, r.Validate())
	f := &staticFetcher{body: advertTable}
	e := NewExecutor(r, f)
	src := jobSource()
	src.BaseURL = "https://psc.example"
	items, _, _, _, done, err := e.Page(context.Background(), src, PageState{})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, 1, f.calls, "no detail page is fetched")
	assert.Equal(t, TruncatedInlineUnusable, e.Truncation(), "a row that gives no listing cannot be vouched for")

	require.Len(t, items, 2, "the header row has no details link, a repeated advert is one listing, a row with no title is skipped")
	assert.Equal(t, "Driver", items[0].Title)
	assert.Equal(t, "https://psc.example/ads.aspx#advert-82/2025", items[0].ApplyURL)
	assert.Equal(t, items[0].ApplyURL, items[0].ExternalID)
	assert.Equal(t, "https://psc.example/ads.aspx", items[0].SourceURL)
	assert.Equal(t, "82/2025; Driver[2]", items[0].Description)
	require.NotNil(t, items[0].Deadline)
	assert.Equal(t, time.Date(2025, 7, 8, 0, 0, 0, 0, time.UTC), *items[0].Deadline)
	assert.Equal(t, "Clerical Officer", items[1].Title)
}

func TestInlineItemsUnpaginatedTableIsNotComplete(t *testing.T) {
	e := NewExecutor(inlineRecipe(), &staticFetcher{body: fullAdvertTable()})
	src := jobSource()
	src.BaseURL = "https://psc.example"
	items, _, _, _, _, err := e.Page(context.Background(), src, PageState{})
	require.NoError(t, err)
	assert.Len(t, items, 4)
	assert.Equal(t, TruncatedUnpaginated, e.Truncation(), "one listing page with no pagination rule")
}

func TestInlineItemsRepeatedPageEndsTheCrawl(t *testing.T) {
	r := inlineRecipe()
	r.List.Pagination = Pagination{Mode: "page_param", Param: "p"}
	f := &staticFetcher{body: fullAdvertTable()}
	e := NewExecutor(r, f)
	src := jobSource()
	src.BaseURL = "https://psc.example"
	items := drainAll(t, e, src)
	assert.Len(t, items, 4, "the second page repeats the first and adds nothing")
	assert.Equal(t, 2, f.calls)
	assert.Equal(t, TruncatedAmbiguousEnd, e.Truncation())
}

func TestValidateRequestShape(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(r *Recipe)
		wantErr string
	}{
		{"post body", func(r *Recipe) { r.List.Method, r.List.Body = "POST", `{"q":1}` }, ""},
		{"body without POST", func(r *Recipe) { r.List.Body = `{"q":1}` }, "needs list.method POST"},
		{"body that is not JSON", func(r *Recipe) { r.List.Method, r.List.Body = "post", `{q}` }, "not valid JSON"},
		{"page_param body without the page", func(r *Recipe) {
			r.List.Method, r.List.Body = "POST", `{"q":1}`
			r.List.Pagination.Mode = "page_param"
		}, "needs {page}"},
		{"page_param body with the page", func(r *Recipe) {
			r.List.Method, r.List.Body = "POST", `{"page":{page}}`
			r.List.Pagination.Mode = "page_param"
		}, ""},
		{"cursor body", func(r *Recipe) {
			r.List.Method, r.List.Body = "POST", `{"q":1}`
			r.List.Pagination.Mode = "cursor"
		}, "cursor pagination"},
		{"body with tenants", func(r *Recipe) {
			r.List.Method, r.List.Body = "POST", `{"q":1}`
			r.List.Tenants = []string{"a"}
		}, "not with list.tenants"},
		{"body outside api", func(r *Recipe) {
			r.Acquisition = "selectors"
			r.List.Method, r.List.Body = "POST", `{"q":1}`
		}, "only in api acquisition"},
		{"a POST method alone is ignored, as before", func(r *Recipe) { r.List.Method = "POST" }, ""},
		{"complete response", func(r *Recipe) { r.List.CompleteResponse = true }, ""},
		{"complete response that pages", func(r *Recipe) {
			r.List.CompleteResponse = true
			r.List.Pagination.Mode = "page_param"
		}, "complete_response"},
		{"complete response on a window feed", func(r *Recipe) {
			r.List.CompleteResponse, r.List.Window = true, true
		}, "complete_response"},
		{"exclude records", func(r *Recipe) { r.List.ExcludeRecords = map[string]string{"$.x": "^a$"} }, ""},
		{"exclude records bad pattern", func(r *Recipe) { r.List.ExcludeRecords = map[string]string{"$.x": "("} }, "exclude_records"},
		{"exclude records empty path", func(r *Recipe) { r.List.ExcludeRecords = map[string]string{" ": "a"} }, "empty path"},
		{"inline items in api mode", func(r *Recipe) {
			r.List.InlineItems, r.List.ItemSelector = true, "tr"
		}, "only in selector mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := postRecipe(ListRule{ItemsPath: "$.data", Pagination: Pagination{Mode: "none"}})
			tc.mutate(r)
			err := r.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestValidateInlineItems(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(r *Recipe)
		wantErr string
	}{
		{"valid", func(*Recipe) {}, ""},
		{"no item selector", func(r *Recipe) { r.List.ItemSelector = "" }, "needs list.item_selector"},
		{"bad item selector", func(r *Recipe) { r.List.ItemSelector = "tr:(" }, "list.item_selector"},
		{"with a link pattern", func(r *Recipe) { r.List.LinkPattern = "/job/" }, "not with list.link_pattern"},
		{"exclude records outside api", func(r *Recipe) { r.List.ExcludeRecords = map[string]string{"$.x": "a"} }, "only in api acquisition"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := inlineRecipe()
			tc.mutate(r)
			err := r.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestXPathJoinReadsEveryMatch(t *testing.T) {
	pc, err := NewPageContext("https://x.example/", `<table><tr><td> a </td><td></td><td>b  c</td></tr></table>`, nil)
	require.NoError(t, err)
	got, err := Evaluate(FieldExtractor{From: []string{"xpath"}, XPath: "//td", Join: " | "}, pc)
	require.NoError(t, err)
	assert.Equal(t, "a | b c", got, "empty cells are skipped, whitespace collapsed")
	got, err = Evaluate(FieldExtractor{From: []string{"xpath"}, XPath: "//td"}, pc)
	require.NoError(t, err)
	assert.Equal(t, "a", got, "without join only the first match, as before")
	got, err = Evaluate(FieldExtractor{From: []string{"xpath"}, XPath: "//p", Join: ","}, pc)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestRecordJoinReadsAUnionOfFields(t *testing.T) {
	pc, err := NewPageContext("https://x.example/", "", map[string]any{
		"summary": "<p>S</p>", "description": nil, "requirements": "<p>R</p>", "city": "Doha", "country": "Qatar",
	})
	require.NoError(t, err)
	got, err := Evaluate(FieldExtractor{From: []string{"record"}, JSONPath: `$["summary","description","requirements"]`, Join: "\n"}, pc)
	require.NoError(t, err)
	assert.Equal(t, "<p>S</p>\n<p>R</p>", got, "a null field is skipped")
	got, err = Evaluate(FieldExtractor{From: []string{"record"}, JSONPath: `$["city","country"]`, Join: ", "}, pc)
	require.NoError(t, err)
	assert.Equal(t, "Doha, Qatar", got)
}

func TestListProbeCountsInlineItems(t *testing.T) {
	e := NewExecutor(inlineRecipe(), &staticFetcher{body: advertTable})
	src := jobSource()
	src.BaseURL = "https://psc.example"
	n, err := e.ListProbe(context.Background(), src)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
}

func TestListProbePostsTheBody(t *testing.T) {
	f := &postFetcher{pages: map[string]string{`{"page":1}`: jobsJSON("1", "2", "3")}}
	r := postRecipe(ListRule{Method: "POST", Body: `{"page":{page}}`, ItemsPath: "$.data", Pagination: Pagination{Mode: "page_param"}})
	n, err := NewExecutor(r, f).ListProbe(context.Background(), jobSource())
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, []string{`{"page":1}`}, f.bodies)
}

func TestInlineItemsThatCannotBeToldApartTruncate(t *testing.T) {
	cases := []struct {
		name  string
		table string
		want  int
	}{
		{"every row its own advert", fullAdvertTable(), 4},
		{"two rows with one advert number", strings.Replace(fullAdvertTable(), "85/2025", "83/2025", 1), 3},
		{"a row with no advert number", strings.Replace(fullAdvertTable(), "<td>85/2025</td>", "<td></td>", 1), 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := inlineRecipe()
			r.List.Pagination = Pagination{Mode: "next_link", Next: FieldExtractor{From: []string{"selector"}, Selector: "a.next", Attr: "href"}}
			e := NewExecutor(r, &staticFetcher{body: tc.table})
			src := jobSource()
			src.BaseURL = "https://psc.example"
			items := drainAll(t, e, src)
			assert.Len(t, items, tc.want)
			if tc.want == 4 {
				assert.Empty(t, e.Truncation(), "a paginated table read to its end is complete")
				return
			}
			assert.Equal(t, TruncatedInlineUnusable, e.Truncation())
		})
	}
}

func TestPageParamGoesOnPastAPageOfExcludedRecords(t *testing.T) {
	excluded := `{"data":[{"id":"9","title":"Test Position","description":"x","employer":"TEST SYSTEM EMPLOYER"}]}`
	f := &postFetcher{pages: map[string]string{
		`{"page":0}`: jobsJSON("1"),
		`{"page":1}`: excluded,
		`{"page":2}`: jobsJSON("3"),
	}}
	r := postRecipe(ListRule{
		Method: "POST", Body: `{"page":{page}}`, ItemsPath: "$.data",
		ExcludeRecords: map[string]string{"$.employer": `(?i)\btest system\b`},
		Pagination:     Pagination{Mode: "page_param", FirstPage: new(int)},
	})
	e := NewExecutor(r, f)
	items := drainAll(t, e, jobSource())
	assert.Len(t, items, 2)
	assert.Equal(t, []string{`{"page":0}`, `{"page":1}`, `{"page":2}`, `{"page":3}`}, f.bodies)
}

func TestPageParamEndsWhenAnExcludedPageRepeats(t *testing.T) {
	excluded := `{"data":[{"id":"9","title":"Test Position","description":"x","employer":"TEST SYSTEM EMPLOYER"}]}`
	f := &postFetcher{pages: map[string]string{`{"page":1}`: excluded, `{"page":2}`: excluded}}
	r := postRecipe(ListRule{
		Method: "POST", Body: `{"page":{page}}`, ItemsPath: "$.data",
		ExcludeRecords: map[string]string{"$.employer": `(?i)\btest system\b`},
		Pagination:     Pagination{Mode: "page_param"},
	})
	e := NewExecutor(r, f)
	assert.Empty(t, drainAll(t, e, jobSource()))
	assert.Len(t, f.bodies, 2, "the endpoint ignores the page: the second page repeats the first")
	assert.Equal(t, TruncatedAmbiguousEnd, e.Truncation())
}

func TestPostHeadersAndBodyLiterals(t *testing.T) {
	body := `{"query":"{ page { id } } {page}"}`
	f := &postFetcher{pages: map[string]string{body: jobsJSON("1")}}
	r := postRecipe(ListRule{
		Method: "POST", Body: body, ItemsPath: "$.data", Pagination: Pagination{Mode: "none"},
		Headers: map[string]string{"content-type": "application/graphql+json"},
	})
	require.NoError(t, r.Validate())
	items, _, _, _, _, err := NewExecutor(r, f).Page(context.Background(), jobSource(), PageState{})
	require.NoError(t, err)
	assert.Len(t, items, 1)
	assert.Equal(t, []string{body}, f.bodies, "{page} is a page number only in page_param mode")
	assert.Equal(t, map[string]string{"content-type": "application/graphql+json"}, f.headers[0], "one content type, the recipe's")
}
