package sourcedryrun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

type stubResolver map[string][]netip.Addr

func (s stubResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := s[host]; ok {
		return a, nil
	}
	return nil, fmt.Errorf("no such host %s", host)
}

// board is a job board: robots.txt, an API with two pages, and a log of
// every path it served.
type board struct {
	robots string
	mu     sync.Mutex
	hits   []string
}

func (b *board) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		b.hits = append(b.hits, r.URL.RequestURI())
		b.mu.Unlock()
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = w.Write([]byte(b.robots))
		case "/api/jobs":
			page := r.URL.Query().Get("page")
			if page != "1" {
				_, _ = w.Write([]byte(`{"data":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[
			 {"slug":"a","title":"Backend Engineer","company_name":"Acme Ltd","url":"https://acme.example/jobs/a","location":"Nairobi",
			  "description":"` + strings.Repeat("Build and run services. ", 20) + `"},
			 {"slug":"b","title":"Data Analyst","company_name":"Beta Ltd","url":"https://beta.example/jobs/b","location":"Lagos",
			  "description":"Analyse data."}]}`))
		default:
			http.NotFound(w, r)
		}
	})
}

func (b *board) served(prefix string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, h := range b.hits {
		if strings.HasPrefix(h, prefix) {
			return true
		}
	}
	return false
}

func apiRecipe(t *testing.T, base string) *recipe.Recipe {
	t.Helper()
	raw := `{"version":1,"acquisition":"api","kind":{"mode":"fixed","fixed":"job"},
	 "list":{"mode":"api","endpoint":"` + base + `/api/jobs","method":"GET","items_path":"$.data",
	  "pagination":{"mode":"page_param","param":"page","max_pages":3}},
	 "detail":{"record_source":"record",
	  "title":{"from":["record"],"json_path":"$.title","required":true},
	  "description":{"from":["record"],"json_path":"$.description","required":true},
	  "issuing_entity":{"from":["record"],"json_path":"$.company_name","required":true},
	  "apply_url":{"from":["record"],"json_path":"$.url","required":true},
	  "location_text":{"from":["record"],"json_path":"$.location"},
	  "attributes":{"external_id":{"from":["record"],"json_path":"$.slug"}}}}`
	var rec recipe.Recipe
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatal(err)
	}
	rec.Normalize()
	if err := rec.Validate(); err != nil {
		t.Fatal(err)
	}
	return &rec
}

func kinds(t *testing.T) *opportunity.Registry {
	t.Helper()
	reg, err := opportunity.LoadFromDir("../../definitions/opportunity-kinds")
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// loopbackRunner reaches the httptest board: the pre-flight treats every
// address as public and the client is a plain one. The given paths of the
// board are on the opt-out list.
func loopbackRunner(t *testing.T, serverURL string, optedOut ...string) *Runner {
	client := &http.Client{Timeout: 5 * time.Second}
	rules := make([]crawlpolicy.OptOutRule, 0, len(optedOut))
	for _, p := range optedOut {
		rules = append(rules, crawlpolicy.OptOutRule{Kind: crawlpolicy.OptOutURLPrefix, Value: serverURL + p})
	}
	return New(Config{
		HTTP: client, OptOuts: crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList(rules)),
		UserAgent: "opportunities-bot/2.0", Kinds: kinds(t),
		IsPublic: func(netip.Addr) bool { return true },
		Ports:    []string{port(t, serverURL)},
	})
}

func source(base string) domain.Source {
	return domain.Source{Type: domain.SourceGenericHTML, BaseURL: base, Kinds: []string{"job"}, Language: "en",
		RequiredAttributesByKind: map[string][]string{}}
}

// robots.txt disallowing everything does not gate a dry run.
func TestDryRunReportsSamplesAndCompleteness(t *testing.T) {
	b := &board{robots: "User-agent: *\nDisallow: /\n"}
	srv := httptest.NewServer(b.handler())
	defer srv.Close()
	rep, err := loopbackRunner(t, srv.URL).Run(context.Background(), Request{Source: source(srv.URL), Recipe: apiRecipe(t, srv.URL), Pages: 3})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Verdict != "ok" || rep.Refused != "" {
		t.Fatalf("verdict %q refused %q detail %q", rep.Verdict, rep.Refused, rep.Detail)
	}
	if rep.Found != 2 || rep.Accepted == 0 || len(rep.Samples) != rep.Accepted {
		t.Fatalf("found %d accepted %d samples %d", rep.Found, rep.Accepted, len(rep.Samples))
	}
	if rep.Completeness["title"] != 1 || rep.Completeness["employer"] != 1 {
		t.Fatalf("completeness %v", rep.Completeness)
	}
	if len(rep.Pages) != 2 {
		t.Fatalf("page 2 is empty, so the crawl stops there: pages %+v", rep.Pages)
	}
}

func TestDryRunRefusesAnOptedOutListing(t *testing.T) {
	b := &board{}
	srv := httptest.NewServer(b.handler())
	defer srv.Close()
	rep, err := loopbackRunner(t, srv.URL, "/careers").Run(context.Background(), Request{Source: source(srv.URL + "/careers"), Recipe: apiRecipe(t, srv.URL)})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Refused != RefusedOptedOut || rep.Verdict != "refused" {
		t.Fatalf("want an opt-out refusal, got %q %q", rep.Refused, rep.Verdict)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.hits) != 0 {
		t.Fatalf("an opted-out site was contacted: %v", b.hits)
	}
}

func TestDryRunNeverFetchesAnOptedOutPage(t *testing.T) {
	// The listing is not on the list; the API the recipe calls is.
	b := &board{}
	srv := httptest.NewServer(b.handler())
	defer srv.Close()
	rep, err := loopbackRunner(t, srv.URL, "/api").Run(context.Background(), Request{Source: source(srv.URL + "/"), Recipe: apiRecipe(t, srv.URL), Pages: 2})
	if err != nil {
		t.Fatal(err)
	}
	if b.served("/api") {
		t.Fatalf("an opted-out API was requested: %v", b.hits)
	}
	if rep.Accepted != 0 || rep.Verdict != "failed" {
		t.Fatalf("verdict %q accepted %d pages %+v", rep.Verdict, rep.Accepted, rep.Pages)
	}
}

func TestDryRunRefusesNonPublicTargets(t *testing.T) {
	r := New(Config{
		HTTP: httpx.NewPublicClient(2 * time.Second),
		Resolver: stubResolver{
			"intranet.example": {netip.MustParseAddr("10.1.2.3")},
			"mixed.example":    {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("192.168.1.1")},
		},
	})
	cases := map[string]string{
		"http://127.0.0.1/jobs":                RefusedNonPublic,
		"http://10.0.0.5/":                     RefusedNonPublic,
		"http://169.254.169.254/latest/":       RefusedNonPublic,
		"http://[::1]/":                        RefusedNonPublic,
		"http://100.64.0.1/":                   RefusedNonPublic,
		"https://intranet.example/careers":     RefusedNonPublic,
		"https://mixed.example/careers":        RefusedNonPublic,
		"file:///etc/passwd":                   RefusedBadURL,
		"ftp://example.org/jobs":               RefusedBadURL,
		"https://unresolvable.example/careers": RefusedBadURL,
	}
	for u, want := range cases {
		rep, err := r.Run(context.Background(), Request{Source: source(u)})
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		if rep.Refused != want {
			t.Errorf("%s: refused %q, want %q", u, rep.Refused, want)
		}
		if len(rep.Pages) != 0 {
			t.Errorf("%s: a refused target must not be contacted (pages %v)", u, rep.Pages)
		}
	}
}

// The dial-time guard stays the boundary: a name that passes the
// pre-flight but connects to loopback (DNS rebinding) is still refused.
func TestDryRunDialGuardCatchesRebinding(t *testing.T) {
	b := &board{robots: ""}
	srv := httptest.NewServer(b.handler())
	defer srv.Close()
	client := httpx.NewPublicClient(2 * time.Second)
	r := New(Config{HTTP: client,
		IsPublic: func(netip.Addr) bool { return true }, Kinds: kinds(t), Ports: []string{port(t, srv.URL)}})
	rep, err := r.Run(context.Background(), Request{Source: source(srv.URL), Recipe: apiRecipe(t, srv.URL)})
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.hits) != 0 || rep.Accepted != 0 {
		t.Fatalf("loopback reached through the public client: hits %v report %+v", b.hits, rep)
	}
}

func TestDryRunCapsPages(t *testing.T) {
	b := &board{}
	srv := httptest.NewServer(b.handler())
	defer srv.Close()
	rep, _ := loopbackRunner(t, srv.URL).Run(context.Background(), Request{Source: source(srv.URL), Recipe: apiRecipe(t, srv.URL), Pages: 50})
	if len(rep.Pages) > MaxPages {
		t.Fatalf("pages %d > %d", len(rep.Pages), MaxPages)
	}
}

// A redirect onto an opted-out URL is not followed: the opt-out list is
// checked on every hop, not only the first request.
func TestDryRunNeverFollowsARedirectIntoAnOptedOutPath(t *testing.T) {
	b := &board{}
	mux := http.NewServeMux()
	mux.Handle("/", b.handler())
	mux.HandleFunc("/api/jobs", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		b.hits = append(b.hits, r.URL.RequestURI())
		b.mu.Unlock()
		http.Redirect(w, r, "/private/jobs?page=1", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	rep, err := loopbackRunner(t, srv.URL, "/private").Run(context.Background(), Request{Source: source(srv.URL + "/"), Recipe: apiRecipe(t, srv.URL)})
	if err != nil {
		t.Fatal(err)
	}
	if b.served("/private") {
		t.Fatalf("redirect into an opted-out path was followed: %v", b.hits)
	}
	if !b.served("/api/jobs") || rep.Accepted != 0 {
		t.Fatalf("hits %v report %+v", b.hits, rep)
	}
}

func port(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

// Only the web's ports: a source on another port is refused before contact.
func TestDryRunRefusesOtherPorts(t *testing.T) {
	r := New(Config{HTTP: &http.Client{},
		Resolver: stubResolver{"jobs.example": {netip.MustParseAddr("93.184.216.34")}}})
	for _, u := range []string{"http://jobs.example:8080/careers", "https://jobs.example:22/", "http://93.184.216.34:6379/"} {
		rep, err := r.Run(context.Background(), Request{Source: source(u)})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Refused != RefusedPort || len(rep.Pages) != 0 {
			t.Errorf("%s: refused %q pages %v", u, rep.Refused, rep.Pages)
		}
	}
}
