package recipe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// A global board's sitemap with link_filter "africa": only the URLs whose
// slug names an African place are fetched, every one of them is read, and
// the pass is complete (it saw every listing the source can hold).
func TestSitemapMode_LinkFilterFetchesOnlyAfricanSlugs(t *testing.T) {
	var (
		base    string
		mu      sync.Mutex
		fetched []string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<urlset>`+
			`<url><loc>%[1]s/job/front-office-supervisor-nairobi-kenya-jid-1</loc></url>`+
			`<url><loc>%[1]s/job/chef-london-united-kingdom-jid-2</loc></url>`+
			`<url><loc>%[1]s/job/Dar-es-Salaam-Relationship-Manager-3</loc></url>`+
			`<url><loc>%[1]s/job/analyst-singapore-jid-4</loc></url>`+
			`<url><loc>%[1]s/job/housekeeping-in-hotel-chadstone-melbourne-mgallery-collection-chad-jid-5</loc></url>`+
			`<url><loc>%[1]s/job/chef-in-steigenberger-pure-lifestyle-hurghada-jid-6</loc></url>`+
			`</urlset>`, base)
	})
	mux.HandleFunc("/job/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fetched = append(fetched, r.URL.Path)
		mu.Unlock()
		_, _ = fmt.Fprint(w, `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Role `+r.URL.Path+`","description":"A real description long enough to describe the role properly for applicants.","hiringOrganization":{"name":"Accor"},"jobLocation":{"address":{"addressCountry":"KE"}}}</script></head></html>`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL

	rec := &Recipe{
		Acquisition: "structured_data",
		Kind:        KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "sitemap", Endpoint: "/sitemap.xml", LinkPattern: "/job/",
			LinkFilter: LocationFilterAfrica, LocationFilter: LocationFilterAfrica, Pagination: Pagination{Mode: "none", MaxPages: 5}},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
			AnchorCountry: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.jobLocation.address.addressCountry"},
		},
	}
	if err := rec.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}
	ex := NewExecutor(rec, httptestFetcher{client: srv.Client()})
	items, _, _, _, done, err := ex.Page(context.Background(), src, PageState{})
	if err != nil || !done {
		t.Fatalf("page: done=%v err=%v", done, err)
	}
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(fetched) != 3 {
		t.Fatalf("fetched %v, want only the three African slugs (Nairobi, Dar es Salaam, Hurghada; not Melbourne's truncated \"chad\")", fetched)
	}
	if tr := ex.Truncation(); tr != "" {
		t.Fatalf("truncation = %q, want a complete pass", tr)
	}
}

func TestValidate_LinkFilter(t *testing.T) {
	base := func(mode, filter string) *Recipe {
		return &Recipe{
			Acquisition: "structured_data",
			Kind:        KindRule{Mode: "source_default"},
			List:        ListRule{Mode: mode, LinkFilter: filter, Pagination: Pagination{Mode: "none"}},
			Detail: DetailRule{
				Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
				Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
				IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
				ApplyURL:      FieldExtractor{From: []string{"page_url"}},
			},
		}
	}
	if err := base("sitemap", "africa").Validate(); err != nil {
		t.Errorf("sitemap+africa: %v", err)
	}
	if err := base("selector", "africa").Validate(); err == nil {
		t.Error("selector mode accepted a link filter")
	}
	if err := base("sitemap", "europe").Validate(); err == nil {
		t.Error("unknown link filter accepted")
	}
}

// A career site whose /sitemap.xml is an RSS feed of its open jobs
// (Nedbank's SuccessFactors site): each item's <link> is a job page; the
// channel's own link is not.
func TestSitemapMode_RSSFeedSitemap(t *testing.T) {
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Jobs</title><link>%[1]s/careers</link>`+
			`<item><title>A (National, ZA)</title><link>%[1]s/job/National-A/1/</link></item>`+
			`<item><title>B (Windhoek, NA)</title><link>%[1]s/job/Windhoek-B/2/</link></item>`+
			`</channel></rss>`, base)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL
	rec := &Recipe{
		Acquisition: "structured_data",
		Kind:        KindRule{Mode: "fixed", Fixed: "job"},
		// No link pattern: the channel's own link is left out by the RSS
		// reading itself, not by a pattern.
		List: ListRule{Mode: "sitemap", Pagination: Pagination{Mode: "none"}},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
		},
	}
	ex := NewExecutor(rec, httptestFetcher{client: srv.Client()})
	urls, err := ex.ListDetailURLs(context.Background(), domain.Source{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{base + "/job/National-A/1/", base + "/job/Windhoek-B/2/"}
	if fmt.Sprint(urls) != fmt.Sprint(want) {
		t.Fatalf("urls = %v, want %v", urls, want)
	}
}

func sitemapTestRecipe(filter string) *Recipe {
	return &Recipe{
		Acquisition: "structured_data",
		Kind:        KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "sitemap", Endpoint: "/sitemap.xml", LinkPattern: "/job/", LinkFilter: filter,
			Pagination: Pagination{Mode: "none"}},
		Detail: DetailRule{
			Title:         FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.title"},
			Description:   FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.description"},
			IssuingEntity: FieldExtractor{From: []string{"json_ld"}, JSONPath: "$.hiringOrganization.name"},
			ApplyURL:      FieldExtractor{From: []string{"page_url"}},
		},
	}
}

// A sitemap read in full whose jobs the link filter all leaves out is an
// empty, complete pass (it observes nothing, so it never reconciles), not
// a failure; a sitemap that lists no job at all, or cannot be read, is
// still an error.
func TestSitemapMode_FilteredToZeroIsAnEmptyPass(t *testing.T) {
	var base, body string
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprintf(w, body, base) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}

	body = `<urlset><url><loc>%[1]s/job/Geneva-Director/1/</loc></url><url><loc>%[1]s/job/Bangkok-Officer/2/</loc></url></urlset>`
	ex := NewExecutor(sitemapTestRecipe(LocationFilterAfrica), httptestFetcher{client: srv.Client()})
	items, _, _, _, done, err := ex.Page(context.Background(), src, PageState{})
	if err != nil || !done || len(items) != 0 || ex.Truncation() != "" {
		t.Fatalf("filtered to zero: items=%d done=%v err=%v truncation=%q; want an empty complete pass", len(items), done, err, ex.Truncation())
	}

	body = `<urlset></urlset><!-- %[1]s -->`
	ex = NewExecutor(sitemapTestRecipe(LocationFilterAfrica), httptestFetcher{client: srv.Client()})
	if _, _, _, _, _, err := ex.Page(context.Background(), src, PageState{}); err == nil {
		t.Fatal("an empty sitemap must stay an error")
	}
	ex = NewExecutor(sitemapTestRecipe(""), httptestFetcher{client: srv.Client()})
	if _, _, _, _, _, err := ex.Page(context.Background(), src, PageState{}); err == nil {
		t.Fatal("an empty sitemap without a filter must stay an error")
	}
}

// sitemap_pattern reads only the index's job sitemaps, every one of them
// (a WordPress index splits at 1,000 entries).
func TestSitemapMode_SitemapPatternReadsEveryJobSitemap(t *testing.T) {
	var (
		base string
		mu   sync.Mutex
	)
	fetched := map[string]bool{}
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%[1]s/post-sitemap.xml</loc></sitemap>`+
			`<sitemap><loc>%[1]s/job_listing-sitemap.xml</loc></sitemap><sitemap><loc>%[1]s/job_listing-sitemap2.xml</loc></sitemap></sitemapindex>`, base)
	})
	for _, p := range []string{"/post-sitemap.xml", "/job_listing-sitemap.xml", "/job_listing-sitemap2.xml"} {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			fetched[r.URL.Path] = true
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/job%s/</loc></url></urlset>`, base, strings.TrimSuffix(r.URL.Path, ".xml"))
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL
	rec := sitemapTestRecipe("")
	rec.List.SitemapPattern = "job_listing-sitemap"
	ex := NewExecutor(rec, httptestFetcher{client: srv.Client()})
	urls, err := ex.ListDetailURLs(context.Background(), domain.Source{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(urls) != 2 || fetched["/post-sitemap.xml"] || !fetched["/job_listing-sitemap2.xml"] {
		t.Fatalf("urls=%v fetched=%v; want both job sitemaps and not the post sitemap", urls, fetched)
	}
}
