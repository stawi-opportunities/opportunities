package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/client"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

func TestIsPublicAddr(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":                              true,
		"104.16.0.1":                           true,
		"2606:4700::1":                         true,
		"127.0.0.1":                            false,
		"10.1.2.3":                             false,
		"172.16.5.5":                           false,
		"192.168.1.1":                          false,
		"169.254.169.254":                      false, // cloud metadata
		"100.64.0.1":                           false, // CGNAT
		"0.0.0.0":                              false,
		"0.1.2.3":                              false,
		"224.0.0.1":                            false,
		"::1":                                  false,
		"fd00::1":                              false,
		"fe80::1":                              false,
		"::ffff:10.0.0.1":                      false, // IPv4-mapped private
		"64:ff9b::7f00:1":                      false, // NAT64 of 127.0.0.1
		"2002:7f00:1::1":                       false, // 6to4 of 127.0.0.1
		"2001:0:4136:e378:8000:63bf:3fff:fdd2": false, // Teredo
		"2001:4860:4860::8888":                 true,  // public (Google DNS)
		"2001:db8::1":                          false, // documentation
		"192.0.2.10":                           false, // TEST-NET-1
		"198.51.100.7":                         false, // TEST-NET-2
		"203.0.113.9":                          false, // TEST-NET-3
		"240.0.0.1":                            false, // reserved class E
		"192.0.0.8":                            false, // IETF protocol assignments
	}
	for ip, want := range cases {
		if got := isPublicAddr(netip.MustParseAddr(ip)); got != want {
			t.Errorf("isPublicAddr(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestPublicClient_RefusesLoopbackTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("internal secret"))
	}))
	defer srv.Close()

	resp, err := NewPublicClient(5 * time.Second).Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("public client fetched a loopback URL")
	}
	if !errors.Is(err, ErrNonPublicAddress) {
		t.Fatalf("error = %v, want ErrNonPublicAddress", err)
	}
}

func TestPublicClient_RejectsNonHTTPRedirect(t *testing.T) {
	c := NewPublicClient(5 * time.Second)
	req, _ := http.NewRequest(http.MethodGet, "file:///etc/passwd", nil)
	if err := c.CheckRedirect(req, []*http.Request{{}}); err == nil {
		t.Fatal("redirect to file:// was allowed")
	}
	via := make([]*http.Request, maxPublicRedirects)
	ok, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	if err := c.CheckRedirect(ok, via); err == nil {
		t.Fatal("redirect chain longer than the limit was allowed")
	}
}

// The Frame wrapper must not weaken the SSRF guard: every private,
// loopback, link-local (cloud metadata) and CGNAT literal is refused at dial
// time, before any request leaves the host.
func TestPublicClient_RefusesNonPublicLiterals(t *testing.T) {
	c := NewPublicClient(5 * time.Second)
	for _, u := range []string{
		"http://127.0.0.1:9/",
		"http://[::1]:9/",
		"http://10.0.0.1:9/",
		"http://192.168.1.1:9/",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.64.0.1:9/",
	} {
		t.Run(u, func(t *testing.T) {
			resp, err := c.Get(u)
			if err == nil {
				_ = resp.Body.Close()
				t.Fatalf("public client fetched %s", u)
			}
			if !errors.Is(err, ErrNonPublicAddress) {
				t.Fatalf("error = %v, want ErrNonPublicAddress", err)
			}
		})
	}
}

// A live redirect to a non-http scheme is refused by the policy as wired
// through Frame's client (CheckRedirect actually runs on a real response).
func TestPublicRedirectPolicy_RefusesNonHTTPSchemeOnLiveRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
	}))
	defer srv.Close()

	// Same construction as NewPublicClient, minus the loopback dial guard so
	// a local server can issue the redirect.
	c := thirdPartyClient(5*time.Second, nil, client.WithHTTPCheckRedirect(publicRedirectPolicy))
	resp, err := c.Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("redirect to file:// was followed")
	}
	if !strings.Contains(err.Error(), "refusing redirect to scheme") {
		t.Fatalf("error = %v, want scheme refusal", err)
	}
}

func TestPublicRedirectPolicy_CapsRedirectChain(t *testing.T) {
	var hops int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hops++
		http.Redirect(w, r, srv.URL+"/next", http.StatusFound)
	}))
	defer srv.Close()

	c := thirdPartyClient(5*time.Second, nil, client.WithHTTPCheckRedirect(publicRedirectPolicy))
	resp, err := c.Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("endless redirect loop was followed")
	}
	if hops > maxPublicRedirects+1 {
		t.Fatalf("followed %d hops, limit is %d", hops, maxPublicRedirects)
	}
}

// A redirect hop is refused only for a site on the opt-out list carried by
// the request; boards whose terms once excluded them are followed.
func TestPublicRedirectPolicyRefusesOptedOutHops(t *testing.T) {
	ctx := withOptOuts(context.Background(), crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList(
		[]crawlpolicy.OptOutRule{{Kind: crawlpolicy.OptOutBrand, Value: "jobberman"}})))
	for target, wantErr := range map[string]bool{
		"https://www.jobberman.com/jobs":           true,
		"https://www.brightermonday.co.ug/listing": false,
		"https://www.myjobmag.co.ke/job/x":         false,
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = publicRedirectPolicy(req, nil)
		if wantErr != errors.Is(err, crawlpolicy.ErrOptedOut) {
			t.Errorf("%s: err = %v", target, err)
		}
	}
}
