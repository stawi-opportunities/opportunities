package recipe

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// TestMultiTenantAPI: one source crawls every tenant in turn, skipping a
// dead board, and maps fields from the JSON records.
func TestMultiTenantAPI(t *testing.T) {
	mux := http.NewServeMux()
	board := func(company string) string {
		return fmt.Sprintf(`{"jobs":[{"title":"Engineer","content":"We build great distributed systems here for the whole team daily.","company_name":%q,"absolute_url":"https://x/job/1"}]}`, company)
	}
	mux.HandleFunc("/boards/airbnb/jobs", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, board("Airbnb")) })
	mux.HandleFunc("/boards/stripe/jobs", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, board("Stripe")) })
	mux.HandleFunc("/boards/dead/jobs", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	rec := &Recipe{
		Acquisition: "api",
		Kind:        KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{
			Mode:       "api",
			Endpoint:   srv.URL + "/boards/{tenant}/jobs",
			Tenants:    []string{"airbnb", "dead", "stripe"},
			ItemsPath:  "$.jobs",
			Pagination: Pagination{Mode: "none"},
		},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"record"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"record"}, JSONPath: "$.content"},
			IssuingEntity: FieldExtractor{From: []string{"record"}, JSONPath: "$.company_name"},
			ApplyURL:      FieldExtractor{From: []string{"record"}, JSONPath: "$.absolute_url"},
		},
	}
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}
	ex := NewExecutor(rec, httptestFetcher{client: srv.Client()})

	companies := map[string]bool{}
	st := PageState{}
	for i := 0; i < 10; i++ {
		items, _, _, next, done, err := ex.Page(context.Background(), src, st)
		if err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
		for _, it := range items {
			companies[it.IssuingEntity] = true
		}
		if done {
			break
		}
		st = next
	}
	if !companies["Airbnb"] || !companies["Stripe"] {
		t.Fatalf("expected Airbnb + Stripe across tenants, got %v", companies)
	}
}

// A multi-tenant pass whose tenant list changes between slices (a stock
// recipe refreshed mid-run adds or reorders tenants) may skip a board, so it
// is truncated, not complete; an unchanged list resumes complete.
func TestMultiTenantListChangedMidRunIsTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/boards/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"jobs":[{"title":"Engineer","content":"We build great distributed systems here for the whole team daily.","company_name":%q,"absolute_url":"https://x/job/%s"}]}`, r.URL.Path, r.URL.Path)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mk := func(tenants ...string) *Recipe {
		return &Recipe{
			Acquisition: "api",
			Kind:        KindRule{Mode: "fixed", Fixed: "job"},
			List: ListRule{Mode: "api", Endpoint: srv.URL + "/boards/{tenant}/jobs", Tenants: tenants,
				ItemsPath: "$.jobs", Pagination: Pagination{Mode: "none"}},
			Detail: DetailRule{
				Title:         FieldExtractor{From: []string{"record"}, JSONPath: "$.title"},
				Description:   FieldExtractor{From: []string{"record"}, JSONPath: "$.content"},
				IssuingEntity: FieldExtractor{From: []string{"record"}, JSONPath: "$.company_name"},
				ApplyURL:      FieldExtractor{From: []string{"record"}, JSONPath: "$.absolute_url"},
			},
		}
	}
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}
	run := func(second *Recipe) string {
		first := NewExecutor(mk("a", "b", "c"), httptestFetcher{client: srv.Client()})
		_, _, _, st, done, err := first.Page(context.Background(), src, PageState{})
		if err != nil || done {
			t.Fatalf("first slice: done=%v err=%v", done, err)
		}
		// The next slice resumes from the marshalled state, as the crawl does.
		raw, err := MarshalState(st)
		if err != nil {
			t.Fatal(err)
		}
		st, err = UnmarshalState(raw)
		if err != nil {
			t.Fatal(err)
		}
		ex := NewExecutor(second, httptestFetcher{client: srv.Client()})
		for range 10 {
			_, _, _, next, done, err := ex.Page(context.Background(), src, st)
			if err != nil {
				t.Fatal(err)
			}
			if done {
				return ex.Truncation()
			}
			st = next
		}
		t.Fatal("did not end")
		return ""
	}
	if got := run(mk("a", "b", "c")); got != "" {
		t.Fatalf("unchanged list: truncation %q, want complete", got)
	}
	if got := run(mk("new", "a", "b", "c")); got != TruncatedTenantsChanged {
		t.Fatalf("changed list: truncation %q, want %q", got, TruncatedTenantsChanged)
	}
}

// recordingFetcher answers every URL with one Greenhouse job naming the
// requested path, and records what was asked for. A board in optedOut is
// refused as the crawler's client refuses an opted-out site, unrecorded.
type recordingFetcher struct {
	urls     []string
	optedOut []string
}

func (f *recordingFetcher) Get(_ context.Context, url string) ([]byte, int, error) {
	for _, b := range f.optedOut {
		if strings.Contains(strings.ToLower(url), "/boards/"+b+"/") {
			return nil, 0, fmt.Errorf("%s: %w", url, crawlpolicy.ErrOptedOut)
		}
	}
	f.urls = append(f.urls, url)
	return fmt.Appendf(nil, `{"jobs":[{"title":"Engineer","content":"We build great distributed systems here for the whole team daily.","company_name":%q,"absolute_url":%q}]}`, url, url+"/1"), 200, nil
}

// A tenant on the opt-out list is skipped, wherever it sits in the list, and
// leaving it out does not truncate the pass: the other boards are still
// vouched for, so listings taken from the opted-out board earlier age out.
// A board whose terms once excluded it (One Acre Fund) is read like any
// other.
func TestMultiTenantSkipsOptedOutTenant(t *testing.T) {
	cases := []struct {
		name    string
		tenants []string
		want    []string
	}{
		{"first", []string{"acme", "jumia", "branch"}, []string{"jumia", "branch"}},
		{"middle", []string{"jumia", "optedout", "branch"}, []string{"jumia", "branch"}},
		{"last", []string{"jumia", "branch", "Acme"}, []string{"jumia", "branch"}},
		{"only", []string{"optedout", "acme"}, nil},
		{"terms no longer gate", []string{"oneacrefund", "oafkenya"}, []string{"oneacrefund", "oafkenya"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &Recipe{
				Acquisition: "api",
				Kind:        KindRule{Mode: "fixed", Fixed: "job"},
				List: ListRule{Mode: "api", Endpoint: "https://boards-api.greenhouse.io/v1/boards/{tenant}/jobs?content=true",
					Tenants: tc.tenants, ItemsPath: "$.jobs", Pagination: Pagination{Mode: "none"}},
				Detail: DetailRule{
					Title:         FieldExtractor{From: []string{"record"}, JSONPath: "$.title"},
					Description:   FieldExtractor{From: []string{"record"}, JSONPath: "$.content"},
					IssuingEntity: FieldExtractor{From: []string{"record"}, JSONPath: "$.company_name"},
					ApplyURL:      FieldExtractor{From: []string{"record"}, JSONPath: "$.absolute_url"},
				},
			}
			f := &recordingFetcher{optedOut: []string{"acme", "optedout"}}
			ex := NewExecutor(rec, f)
			src := domain.Source{BaseURL: "https://boards-api.greenhouse.io", Kinds: []string{"job"}}
			var items int
			st := PageState{}
			done := false
			for range len(tc.tenants) + 1 {
				var got []domain.ExternalOpportunity
				var err error
				got, _, _, st, done, err = ex.Page(context.Background(), src, st)
				if err != nil {
					t.Fatal(err)
				}
				items += len(got)
				if done {
					break
				}
			}
			if !done {
				t.Fatal("pass did not end")
			}
			var want []string
			for _, b := range tc.want {
				want = append(want, "https://boards-api.greenhouse.io/v1/boards/"+b+"/jobs?content=true")
			}
			if fmt.Sprint(f.urls) != fmt.Sprint(want) {
				t.Fatalf("fetched %v, want %v", f.urls, want)
			}
			if items != len(tc.want) {
				t.Fatalf("items %d, want %d", items, len(tc.want))
			}
			if got := ex.Truncation(); got != "" {
				t.Fatalf("truncation %q, want a complete pass", got)
			}
		})
	}
}

// The activation probe reads the first tenant the crawl may read, never an
// opted-out one, and refuses a list with none.
func TestListProbeSkipsOptedOutTenant(t *testing.T) {
	mk := func(tenants ...string) *Recipe {
		return &Recipe{
			Acquisition: "api",
			Kind:        KindRule{Mode: "fixed", Fixed: "job"},
			List: ListRule{Mode: "api", Endpoint: "https://boards-api.greenhouse.io/v1/boards/{tenant}/jobs",
				Tenants: tenants, ItemsPath: "$.jobs", Pagination: Pagination{Mode: "none"}},
		}
	}
	src := domain.Source{BaseURL: "https://boards-api.greenhouse.io", Kinds: []string{"job"}}

	f := &recordingFetcher{optedOut: []string{"acme", "optedout"}}
	n, err := NewExecutor(mk("acme", "optedout", "jumia"), f).ListProbe(context.Background(), src)
	if err != nil || n != 1 {
		t.Fatalf("probe = %d, %v; want 1, nil", n, err)
	}
	if want := "[https://boards-api.greenhouse.io/v1/boards/jumia/jobs]"; fmt.Sprint(f.urls) != want {
		t.Fatalf("probed %v, want %s", f.urls, want)
	}

	f = &recordingFetcher{optedOut: []string{"acme", "optedout"}}
	_, err = NewExecutor(mk("acme", "optedout"), f).ListProbe(context.Background(), src)
	if !errors.Is(err, crawlpolicy.ErrOptedOut) {
		t.Fatalf("probe err = %v, want ErrOptedOut", err)
	}
	if len(f.urls) != 0 {
		t.Fatalf("probed %v, want nothing fetched", f.urls)
	}
}
