package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// The admin source verifier must not reach internal addresses: a source
// URL pointing at loopback (or a redirect to it) is refused at dial time,
// so the target never sees the request.
func TestSourceVerifyClient_RefusesNonPublicTargets(t *testing.T) {
	var hits int
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte("internal"))
	}))
	t.Cleanup(internal.Close)

	client := newSourceVerifyClient(5)
	for _, target := range []string{
		internal.URL + "/jobs",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:1/",
	} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			t.Fatalf("%s: request succeeded", target)
		}
		if !errors.Is(err, httpx.ErrNonPublicAddress) {
			t.Fatalf("%s: err = %v, want ErrNonPublicAddress", target, err)
		}
	}

	// The robots probe the verifier runs goes through the same client.
	robots := sourceverify.NewRobotsHTTPChecker(client, 0)
	_, _ = robots.Allowed(context.Background(), internal.URL+"/jobs", "test-agent")
	if hits != 0 {
		t.Fatalf("the internal server was reached %d times", hits)
	}
}
