package httpx

import (
	"context"
	"io"
	"net/http"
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

// The one robots.txt exemption (owner's decision): ReliefWeb's official
// jobs API with the registered appname. ReliefWeb's HTML site, other API
// paths, requests without the appname and every other host stay closed.
func TestRobotsExemptionIsReliefWebsJobsAPIOnly(t *testing.T) {
	const api = "https://api.reliefweb.int/v2/jobs?appname=stawicv&profile=full&preset=latest&filter[field]=country.iso3&filter[value]=KEN"
	cases := []struct {
		url    string
		exempt bool
	}{
		{api, true},
		{"https://API.reliefweb.int/v2/jobs/?appname=stawicv", true},
		{"https://api.reliefweb.int/v2/jobs?appname=other", false},
		{"https://api.reliefweb.int/v2/jobs", false},
		{"http://api.reliefweb.int/v2/jobs?appname=stawicv", false},
		{"https://api.reliefweb.int/v2/reports?appname=stawicv", false},
		{"https://api.reliefweb.int/v2/jobs/12345?appname=stawicv", false},
		{"https://reliefweb.int/jobs?appname=stawicv", false},
		{"https://api.reliefweb.int.evil.test/v2/jobs?appname=stawicv", false},
		{"https://remoteok.com/api?appname=stawicv", false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.exempt, robotsExempt(tc.url), tc.url)
	}

	d := &closedEverywhere{}
	c := NewClientFromDoer(d, botUA).RespectRobots()
	_, _, err := c.Get(context.Background(), api, nil)
	require.NoError(t, err, "the API is fetched although robots.txt closes the host")
	for _, u := range []string{"https://reliefweb.int/jobs", "https://api.reliefweb.int/v2/reports?appname=stawicv", "https://example.org/jobs"} {
		_, _, err := c.Get(context.Background(), u, nil)
		require.ErrorIs(t, err, robots.ErrDisallowed, u)
	}
	require.Equal(t, []string{api}, d.seen)
	assert.Equal(t, []string{botUA}, d.ua, "the API request keeps the honest User-Agent")
}
