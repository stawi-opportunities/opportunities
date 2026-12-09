package httpx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"github.com/pitabwire/frame/v3/client"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
)

// ErrNonPublicAddress is returned when a crawl request would connect to a
// loopback, private, link-local (cloud metadata), CGNAT or otherwise
// non-public address.
var ErrNonPublicAddress = errors.New("httpx: refusing to connect to non-public address")

const maxPublicRedirects = 10

var (
	cgnatPrefix    = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix  = netip.MustParsePrefix("0.0.0.0/8")
	benchmarkRange = netip.MustParsePrefix("198.18.0.0/15")
	// nonPublicPrefixes are further ranges that are not the public
	// internet, or that translate to an address the other checks would
	// refuse: NAT64 (64:ff9b::/96 embeds an IPv4 address, e.g. 127.0.0.1),
	// 6to4 (2002::/16) and Teredo (2001::/32) embed one too, the documentation TEST-NETs, the
	// reserved class E (240.0.0.0/4) and IETF protocol assignments.
	nonPublicPrefixes = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("64:ff9b:1::/48"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("2001::/32"), // Teredo: embeds an IPv4 address too
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
)

// isPublicAddr reports whether addr is safe for the crawler to connect to.
func isPublicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	switch {
	case !addr.IsValid(),
		addr.IsLoopback(),
		addr.IsPrivate(),
		addr.IsLinkLocalUnicast(),
		addr.IsLinkLocalMulticast(),
		addr.IsInterfaceLocalMulticast(),
		addr.IsMulticast(),
		addr.IsUnspecified(),
		cgnatPrefix.Contains(addr),
		thisNetPrefix.Contains(addr),
		benchmarkRange.Contains(addr):
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// publicOnlyControl runs after DNS resolution, on the exact address being
// dialled, so DNS rebinding and redirects to internal hosts are covered.
func publicOnlyControl(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNonPublicAddress, address)
	}
	if !isPublicAddr(ap.Addr()) {
		return fmt.Errorf("%w: %s", ErrNonPublicAddress, ap.Addr())
	}
	return nil
}

// NewPublicClient returns an *http.Client for fetching third-party URLs
// (job boards, sitemaps, detail pages). Crawl targets come from scraped or
// source-supplied data, so the client only connects to public addresses,
// ignores proxy environment variables, follows at most 10 redirects and
// only over http/https.
//
// It is a Frame client (OTEL spans with credential redaction, timeout set
// here) with no service bearer, no Frame retry (Client retries with its own
// policy) and no trace-context headers sent to the third-party site.
func NewPublicClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   publicOnlyControl,
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return thirdPartyClient(timeout, transport, client.WithHTTPCheckRedirect(publicRedirectPolicy))
}

func publicRedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= maxPublicRedirects {
		return fmt.Errorf("httpx: stopped after %d redirects", maxPublicRedirects)
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("httpx: refusing redirect to scheme %q", req.URL.Scheme)
	}
	// A redirect cannot carry the crawler onto a site on the opt-out list.
	if err := crawlpolicy.CheckOptOut(req.Context(), optOutsFrom(req.Context()), req.URL.String()); err != nil {
		return fmt.Errorf("httpx: redirect to %s: %w", req.URL.Host, err)
	}
	// A credentialed API request (ReliefWeb's appname, the USAJOBS key)
	// stays on its endpoint: a redirect would carry the credential to
	// another host or path.
	if len(via) > 0 && apiEndpointURL(via[0].URL.String()) && !apiEndpointURL(req.URL.String()) {
		return fmt.Errorf("httpx: redirect of a credentialed API request to %s refused: %w", req.URL.Redacted(), ErrCredentialRedirect)
	}
	// A request to a credential's host may carry the credential (Go
	// forwards custom headers such as Authorization-Key on a redirect): it
	// never leaves that host.
	if len(via) > 0 && leavesCredentialHost(via[0].URL, req.URL) {
		return fmt.Errorf("httpx: redirect of a credentialed request to %s refused: %w", req.URL.Redacted(), ErrCredentialRedirect)
	}
	return nil
}

// ErrCredentialRedirect is a credentialed API request (apiEndpointURL,
// leavesCredentialHost) the server redirected off its endpoint.
var ErrCredentialRedirect = errors.New("httpx: redirect of a credentialed API request off its endpoint")

type optOutsKey struct{}

// withOptOuts carries the client's opt-out list to the redirect policy.
func withOptOuts(ctx context.Context, src crawlpolicy.OptOuts) context.Context {
	if src == nil {
		return ctx
	}
	return context.WithValue(ctx, optOutsKey{}, src)
}

func optOutsFrom(ctx context.Context) crawlpolicy.OptOuts {
	src, _ := ctx.Value(optOutsKey{}).(crawlpolicy.OptOuts)
	return src
}

// defaultThirdPartyTransport is the one shared transport for every
// thirdPartyClient built without its own: a clone of http.DefaultTransport,
// so all such clients share one connection pool.
var defaultThirdPartyTransport = http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // stdlib guarantees the type

// thirdPartyClient is the Frame client every httpx path uses to reach a
// third-party host: outbound.Options (timeout, no bearer, no Frame retry)
// over transport, with trace-context headers stripped. A nil transport uses
// the shared defaultThirdPartyTransport.
func thirdPartyClient(timeout time.Duration, transport *http.Transport, extra ...client.HTTPOption) *http.Client {
	if transport == nil {
		transport = defaultThirdPartyTransport
	}
	opts := append([]client.HTTPOption{client.WithHTTPTransport(outbound.WithoutTracePropagation(transport))}, extra...)
	return outbound.NewClient(timeout, opts...)
}
