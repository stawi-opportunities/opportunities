package httpx

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// closedEverywhere answers every robots.txt with Disallow: / and records the
// other URLs requested.
type closedEverywhere struct {
	mu   sync.Mutex
	seen []string
	ua   []string
}

func (d *closedEverywhere) Do(r *http.Request) (*http.Response, error) {
	body := "ok"
	if r.URL.Path == "/robots.txt" {
		body = "User-agent: *\nDisallow: /\n"
	} else {
		d.mu.Lock()
		d.seen = append(d.seen, r.URL.String())
		d.ua = append(d.ua, r.Header.Get("User-Agent"))
		d.mu.Unlock()
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

const testAppName = "stawicv_test"

// The ReliefWeb robots.txt exemption (owner's decision): ReliefWeb's
// official jobs API with the configured appname. ReliefWeb's HTML site,
// other API paths, other appnames and every other host stay closed.
func TestRobotsExemptionIsReliefWebsJobsAPIOnly(t *testing.T) {
	const api = "https://api.reliefweb.int/v2/jobs?appname=" + testAppName + "&profile=full&preset=latest&filter[field]=country.iso3&filter[value]=KEN"
	c := NewClientFromDoer(&closedEverywhere{}, botUA).WithReliefWebAppName(testAppName)
	cases := []struct {
		url    string
		exempt bool
	}{
		{api, true},
		{"https://API.reliefweb.int/v2/jobs/?appname=" + testAppName, true},
		{"https://api.reliefweb.int/v2/jobs?appname=other", false},
		{"https://api.reliefweb.int/v2/jobs", false},
		{"http://api.reliefweb.int/v2/jobs?appname=" + testAppName, false},
		{"https://api.reliefweb.int/v2/reports?appname=" + testAppName, false},
		{"https://api.reliefweb.int/v2/jobs/12345?appname=" + testAppName, false},
		{"https://reliefweb.int/jobs?appname=" + testAppName, false},
		{"https://api.reliefweb.int.evil.test/v2/jobs?appname=" + testAppName, false},
		{"https://remoteok.com/api?appname=" + testAppName, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.exempt, c.robotsExempt(tc.url), tc.url)
	}
	unconfigured := NewClientFromDoer(&closedEverywhere{}, botUA)
	assert.False(t, unconfigured.robotsExempt(api), "no appname configured: no exemption")

	d := &closedEverywhere{}
	c = NewClientFromDoer(d, botUA).WithReliefWebAppName(testAppName).RespectRobots()
	_, _, err := c.Get(context.Background(), api, nil)
	require.NoError(t, err, "the API is fetched although robots.txt closes the host")
	for _, u := range []string{"https://reliefweb.int/jobs", "https://api.reliefweb.int/v2/reports?appname=" + testAppName, "https://example.org/jobs"} {
		_, _, err := c.Get(context.Background(), u, nil)
		require.ErrorIs(t, err, robots.ErrDisallowed, u)
	}
	require.Equal(t, []string{api}, d.seen)
	assert.Equal(t, []string{botUA}, d.ua, "the API request keeps the honest User-Agent")
}

// The appname is configuration: the client sets the configured one on every
// request to the jobs API, replacing whatever the recipe or source URL
// carries (an older recipe's "stawicv", a duplicate), and sends nothing to
// the API when none is configured. Other URLs are left as they are.
func TestReliefWebAppNameComesFromConfiguration(t *testing.T) {
	d := &closedEverywhere{}
	c := NewClientFromDoer(d, botUA).WithReliefWebAppName(" " + testAppName + " ").RespectRobots()
	for _, u := range []string{
		"https://api.reliefweb.int/v2/jobs?appname=stawicv&preset=latest&limit=1000",
		"https://api.reliefweb.int/v2/jobs?preset=latest&limit=1000",
		"https://api.reliefweb.int/v2/jobs?appname=a&appname=b&preset=latest&limit=1000",
	} {
		_, _, err := c.Get(context.Background(), u, nil)
		require.NoError(t, err, u)
	}
	require.Len(t, d.seen, 3)
	for _, got := range d.seen {
		u, err := url.Parse(got)
		require.NoError(t, err)
		assert.Equal(t, []string{testAppName}, u.Query()["appname"], got)
		assert.Equal(t, "latest", u.Query().Get("preset"), got)
		assert.Equal(t, "1000", u.Query().Get("limit"), got)
	}

	plain := NewClientFromDoer(d, botUA)
	before := len(d.seen)
	_, _, err := plain.Get(context.Background(), "https://api.reliefweb.int/v2/jobs?appname=stawicv", nil)
	require.ErrorIs(t, err, ErrCredentialMissing)
	assert.Len(t, d.seen, before, "nothing requested without an appname")

	_, _, err = c.Get(context.Background(), "https://api.reliefweb.int/v2/reports?appname=x", nil)
	require.ErrorIs(t, err, robots.ErrDisallowed, "another path keeps its query and robots.txt")
}

// The exemption covers the exempt URL only: a redirect out of it (another
// host, or another path) is refused, by the public client's redirect policy
// and, whatever the doer, before the answer is used.
func TestRobotsExemptionRefusesRedirectsOut(t *testing.T) {
	const api = "https://api.reliefweb.int/v2/jobs?appname=" + testAppName
	mk := func(u string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, u, nil)
		require.NoError(t, err)
		return r
	}
	require.ErrorIs(t, publicRedirectPolicy(mk("https://reliefweb.int/jobs"), []*http.Request{mk(api)}), ErrExemptRedirect)
	require.ErrorIs(t, publicRedirectPolicy(mk("https://api.reliefweb.int/v2/reports?appname="+testAppName), []*http.Request{mk(api)}), ErrExemptRedirect)
	require.NoError(t, publicRedirectPolicy(mk("https://api.reliefweb.int/v2/jobs/?appname="+testAppName), []*http.Request{mk(api)}))
	require.NoError(t, publicRedirectPolicy(mk("https://example.org/b"), []*http.Request{mk("https://example.org/a")}), "not exempt: not affected")

	d := redirectedDoer{to: "https://elsewhere.example/jobs"}
	_, _, err := NewClientFromDoer(d, botUA).WithReliefWebAppName(testAppName).RespectRobots().Get(context.Background(), api, nil)
	require.ErrorIs(t, err, ErrExemptRedirect)
}

// redirectedDoer answers as if the request had been redirected to `to`.
type redirectedDoer struct{ to string }

func (d redirectedDoer) Do(r *http.Request) (*http.Response, error) {
	final, _ := http.NewRequest(http.MethodGet, d.to, nil)
	if r.URL.Path == "/robots.txt" {
		final = r
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Request: final, Body: io.NopCloser(strings.NewReader("ok"))}, nil
}
