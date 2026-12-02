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
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// TestSitemapMode_EnumeratesAndExtracts: a sitemap-index → job-sitemap →
// schema.org detail flow. The list rule enumerates all job URLs from the
// sitemap (filtered by link_pattern), and detail extraction reads JSON-LD.
func TestSitemapMode_EnumeratesAndExtracts(t *testing.T) {
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%s/sitemap-jobs.xml</loc></sitemap></sitemapindex>`, base)
	})
	mux.HandleFunc("/sitemap-jobs.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/job/1</loc></url><url><loc>%s/job/2</loc></url><url><loc>%s/about</loc></url></urlset>`, base, base, base)
	})
	job := func(title string) string {
		return `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"` + title + `","description":"We are hiring a great engineer to do great distributed-systems work for the team.","hiringOrganization":{"name":"Acme"},"url":"x","jobLocation":{"address":{"addressCountry":"KE"}}}</script></head><body></body></html>`
	}
	mux.HandleFunc("/job/1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, job("Engineer One")) })
	mux.HandleFunc("/job/2", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, job("Engineer Two")) })
	mux.HandleFunc("/about", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "<html>about</html>") })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL

	rec := &Recipe{
		Acquisition: "structured_data",
		Kind:        KindRule{Mode: "fixed", Fixed: "job"},
		List:        ListRule{Mode: "sitemap", Endpoint: "/sitemap.xml", LinkPattern: "/job/", Pagination: Pagination{MaxPages: 5}},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
			AnchorCountry: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.jobLocation.address.addressCountry"},
		},
	}
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}
	ex := NewExecutor(rec, httptestFetcher{client: srv.Client()})

	// list rule finds exactly the 2 job URLs (not /about)
	urls, err := ex.ListDetailURLs(context.Background(), src)
	if err != nil || len(urls) != 2 {
		t.Fatalf("ListDetailURLs = %v (err %v); want 2 job URLs", urls, err)
	}
	ex.resetSitemapCache()

	items, _, _, _, done, perr := ex.Page(context.Background(), src, PageState{})
	if perr != nil {
		t.Fatalf("page: %v", perr)
	}
	if len(items) != 2 || !done {
		t.Fatalf("items=%d done=%v; want 2/true", len(items), done)
	}
	if items[0].Title != "Engineer One" || items[0].IssuingEntity != "Acme" {
		t.Fatalf("bad extraction: %+v", items[0])
	}
}

// A later slice resumes after the last URL it finished, even when new jobs
// were added at the top of the (newest-first) sitemap in between: nothing
// is skipped and nothing re-fetched.
func TestSitemapMode_ResumesByLastURL(t *testing.T) {
	var base string
	jobs := []string{}
	for i := range 40 {
		jobs = append(jobs, fmt.Sprintf("j%02d", i))
	}
	fetched := map[string]int{}
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<urlset>`)
		for _, j := range jobs {
			_, _ = fmt.Fprintf(w, `<url><loc>%s/job/%s</loc></url>`, base, j)
		}
		_, _ = fmt.Fprint(w, `</urlset>`)
	})
	mux.HandleFunc("/job/", func(w http.ResponseWriter, r *http.Request) {
		fetched[r.URL.Path]++
		_, _ = fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"%s","description":"A long enough description of this role for the verify gate to pass.","hiringOrganization":{"name":"Acme"}}</script></head></html>`, r.URL.Path)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL
	rec := &Recipe{
		Acquisition: "structured_data", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "sitemap", Endpoint: "/sitemap.xml", LinkPattern: "/job/", Pagination: Pagination{MaxPages: 10}},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
		},
	}
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}

	first := NewExecutor(rec, httptestFetcher{client: srv.Client()})
	items, _, _, next, done, err := first.Page(context.Background(), src, PageState{})
	if err != nil || done || len(items) != sitemapBatch {
		t.Fatalf("first page: %d items done=%v err=%v", len(items), done, err)
	}
	saved, err := MarshalState(next)
	if err != nil {
		t.Fatal(err)
	}

	jobs = append([]string{"new1", "new2", "new3"}, jobs...) // published since
	st, err := UnmarshalState(saved)
	if err != nil {
		t.Fatal(err)
	}
	second := NewExecutor(rec, httptestFetcher{client: srv.Client()}) // a new slice
	items, _, _, _, done, err = second.Page(context.Background(), src, st)
	if err != nil || !done {
		t.Fatalf("second page: done=%v err=%v", done, err)
	}
	if len(items) != 15 || items[0].Title != "/job/j25" {
		t.Fatalf("resumed at %q with %d items, want /job/j25 and the 15 remaining", items[0].Title, len(items))
	}
	for path, n := range fetched {
		if n != 1 {
			t.Fatalf("%s fetched %d times", path, n)
		}
	}
	if fetched["/job/new1"] != 0 {
		t.Fatal("the new URLs above the anchor are left for the next pass")
	}
}

type errFetcher struct{ err error }

func (f errFetcher) Get(context.Context, string) ([]byte, int, error) { return nil, 0, f.err }

// A sitemap the host closes (robots.txt, terms) or whose robots.txt cannot
// be read is reported with that cause, so the crawl waits or fails with
// the right code instead of reading as an empty board.
func TestSitemapMode_ClosedHostIsReportedWithItsCause(t *testing.T) {
	rec := &Recipe{
		Acquisition: "structured_data", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "sitemap", Endpoint: "https://board.example/sitemap.xml", LinkPattern: "/job/"},
	}
	for _, cause := range []error{robots.ErrDisallowed, robots.ErrUnreachable, crawlpolicy.ErrTermsForbidden} {
		ex := NewExecutor(rec, errFetcher{err: fmt.Errorf("get: %w", cause)})
		_, _, _, _, _, err := ex.Page(context.Background(), domain.Source{BaseURL: "https://board.example"}, PageState{})
		if !errors.Is(err, cause) {
			t.Errorf("err = %v, want %v", err, cause)
		}
	}
	// An ordinary failure still ends as "no job URLs", wrapping its cause.
	ex := NewExecutor(rec, errFetcher{err: errors.New("connection reset")})
	_, _, _, _, _, err := ex.Page(context.Background(), domain.Source{BaseURL: "https://board.example"}, PageState{})
	if err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Errorf("err = %v", err)
	}
}

// routeFetcher answers by path: an error for some, a body for others.
type routeFetcher struct {
	errs   map[string]error
	bodies map[string]string
}

func (f routeFetcher) Get(_ context.Context, u string) ([]byte, int, error) {
	for suffix, err := range f.errs {
		if strings.HasSuffix(u, suffix) {
			return nil, 0, err
		}
	}
	for suffix, body := range f.bodies {
		if strings.HasSuffix(u, suffix) {
			return []byte(body), 200, nil
		}
	}
	return nil, 404, nil
}

// A sub-sitemap robots.txt disallows is skipped: the board is not closed,
// the allowed sub-sitemap's jobs are read and the pass is truncated.
func TestSitemapMode_DisallowedSubSitemapIsSkipped(t *testing.T) {
	b := "https://board.example"
	jobPage := `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Role","description":"A long enough description for this role to pass.","hiringOrganization":{"name":"Acme"}}</script></head></html>`
	f := routeFetcher{
		errs: map[string]error{"/leaf-archive.xml": fmt.Errorf("get: %w", robots.ErrDisallowed)},
		bodies: map[string]string{
			"/index.xml":  `<sitemapindex><sitemap><loc>` + b + `/leaf-archive.xml</loc></sitemap><sitemap><loc>` + b + `/leaf-b.xml</loc></sitemap></sitemapindex>`,
			"/leaf-b.xml": `<urlset><url><loc>` + b + `/job/b1</loc></url></urlset>`,
			"/job/b1":     jobPage,
		},
	}
	rec := &Recipe{
		Acquisition: "structured_data", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "sitemap", Endpoint: b + "/index.xml", LinkPattern: "/job/"},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
		},
	}
	ex := NewExecutor(rec, f)
	items, _, _, _, done, err := ex.Page(context.Background(), domain.Source{BaseURL: b}, PageState{})
	if err != nil || !done || len(items) != 1 {
		t.Fatalf("items=%d done=%v err=%v, want leaf-b's job", len(items), done, err)
	}
	if ex.Truncation() != TruncatedSitemapFetch {
		t.Fatalf("truncation = %q", ex.Truncation())
	}
}

// Two roots, one closed by robots.txt: the open root is read and the pass
// truncated; with every root closed the host is closed.
func TestSitemapMode_OneClosedRootAmongSeveral(t *testing.T) {
	b := "https://board.example"
	jobPage := `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Role","description":"A long enough description for this role to pass.","hiringOrganization":{"name":"Acme"}}</script></head></html>`
	rec := &Recipe{
		Acquisition: "structured_data", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "sitemap", LinkPattern: "/job/"},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
		},
	}
	robotsTxt := "User-agent: *\nDisallow: /private/\nSitemap: " + b + "/jobs.xml\nSitemap: " + b + "/private/sitemap.xml\n"
	f := routeFetcher{
		errs: map[string]error{"/private/sitemap.xml": fmt.Errorf("get: %w", robots.ErrDisallowed)},
		bodies: map[string]string{
			"/robots.txt": robotsTxt,
			"/jobs.xml":   `<urlset><url><loc>` + b + `/job/open-1</loc></url></urlset>`,
			"/job/open-1": jobPage,
		},
	}
	ex := NewExecutor(rec, f)
	items, _, _, _, _, err := ex.Page(context.Background(), domain.Source{BaseURL: b}, PageState{})
	if err != nil || len(items) != 1 || ex.Truncation() != TruncatedSitemapFetch {
		t.Fatalf("items=%d err=%v truncation=%q", len(items), err, ex.Truncation())
	}

	f.errs["/jobs.xml"] = fmt.Errorf("get: %w", robots.ErrDisallowed)
	_, _, _, _, _, err = NewExecutor(rec, f).Page(context.Background(), domain.Source{BaseURL: b}, PageState{})
	if !errors.Is(err, robots.ErrDisallowed) {
		t.Fatalf("every root closed: err = %v", err)
	}
}

// A resume whose anchor URL is gone falls back to the position and marks
// the pass truncated.
func TestSitemapMode_ResumeFallbackIsTruncated(t *testing.T) {
	b := "https://board.example"
	jobPage := `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Role","description":"A long enough description for this role to pass.","hiringOrganization":{"name":"Acme"}}</script></head></html>`
	f := routeFetcher{bodies: map[string]string{
		"/sitemap.xml": `<urlset><url><loc>` + b + `/job/1</loc></url><url><loc>` + b + `/job/2</loc></url></urlset>`,
		"/job/1":       jobPage, "/job/2": jobPage,
	}}
	rec := &Recipe{
		Acquisition: "structured_data", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "sitemap", Endpoint: b + "/sitemap.xml", LinkPattern: "/job/"},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
		},
	}
	saved, err := MarshalState(PageState{page: 0, detail: 1, url: b + "/job/gone"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := UnmarshalState(saved)
	if err != nil {
		t.Fatal(err)
	}
	ex := NewExecutor(rec, f)
	if _, _, _, _, _, err := ex.Page(context.Background(), domain.Source{BaseURL: b}, st); err != nil {
		t.Fatal(err)
	}
	if ex.Truncation() != TruncatedSitemapChanged {
		t.Fatalf("truncation = %q", ex.Truncation())
	}
}
