package httpx

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

const (
	testUSAJobsKey   = "k-123"
	testUSAJobsEmail = "jobs-api@example.org"
	usajobsSearch    = "https://data.usajobs.gov/api/search?JobCategoryCode=0083&Page=1"
	keyRef           = "{{secret:usajobs_api_key}}"
)

func TestSecretRef(t *testing.T) {
	cases := []struct {
		value   string
		name    string
		ok, err bool
	}{
		{"application/json", "", false, false},
		{keyRef, SecretUSAJobsAPIKey, true, false},
		{"{{secret:other_key}}", "other_key", true, true},
		{"Bearer {{secret:usajobs_api_key}}", "", true, true},
		{"{{secret:USAJOBS_API_KEY}}", "", true, true},
		{"{{secret:usajobs_api_key}} ", "", true, true},
	}
	for _, tc := range cases {
		name, ok, err := SecretRef(tc.value)
		assert.Equal(t, tc.ok, ok, tc.value)
		assert.Equal(t, tc.err, err != nil, tc.value)
		if !tc.err {
			assert.Equal(t, tc.name, name, tc.value)
		}
	}
}

// The USAJOBS key is resolved only for https://data.usajobs.gov: a recipe
// naming it on any other URL sends nothing, and an unconfigured key sends
// nothing either (not even robots.txt).
func TestCredentialIsHostScopedAndNeverSentElsewhere(t *testing.T) {
	d := &closedEverywhere{}
	c := NewClientFromDoer(d, botUA).RespectRobots().WithUSAJobs(testUSAJobsKey, testUSAJobsEmail)
	hdr := map[string]string{"Authorization-Key": keyRef}
	for _, u := range []string{
		"https://example.org/api/search",
		"http://data.usajobs.gov/api/search",
		"https://data.usajobs.gov:8443/api/search",
		"https://data.usajobs.gov.evil.test/api/search",
		"https://evil.example@data.usajobs.gov/api/search",
		"https://api.reliefweb.int/v2/jobs?appname=stawicv",
	} {
		_, _, err := c.Get(context.Background(), u, hdr)
		require.ErrorIs(t, err, ErrCredentialRefused, u)
	}
	_, _, err := c.Get(context.Background(), usajobsSearch, map[string]string{"Authorization-Key": "{{secret:nope}}"})
	require.ErrorIs(t, err, ErrCredentialRefused)
	assert.Empty(t, d.seen)

	unconfigured := NewClientFromDoer(d, botUA).RespectRobots()
	_, _, err = unconfigured.Get(context.Background(), usajobsSearch, hdr)
	require.ErrorIs(t, err, ErrCredentialMissing)
	assert.NotContains(t, err.Error(), testUSAJobsKey)
	for _, half := range []*Client{
		NewClientFromDoer(d, botUA).WithUSAJobs(testUSAJobsKey, ""),
		NewClientFromDoer(d, botUA).WithUSAJobs("", testUSAJobsEmail),
		NewClientFromDoer(d, botUA).WithUSAJobs(testUSAJobsKey, "not-an-email"),
	} {
		_, _, err = half.Get(context.Background(), usajobsSearch, hdr)
		require.ErrorIs(t, err, ErrCredentialMissing)
	}
	assert.Empty(t, d.seen, "nothing requested")
	assert.Equal(t, keyRef, hdr["Authorization-Key"], "the caller's headers are not changed")
}

// With the key configured, the Search API is read although data.usajobs.gov's
// robots.txt says "Disallow: /", with the key and the registered email as
// User-Agent. The exemption and the identity exception hold for that
// endpoint with that key only: other data.usajobs.gov paths, the Search
// API without the key, and every other host keep robots.txt and the bot
// User-Agent.
func TestUSAJobsExemptionNeedsTheKeyAndTheSearchEndpoint(t *testing.T) {
	d := &closedEverywhere{}
	c := NewClientFromDoer(d, botUA).RespectRobots().WithUSAJobs(testUSAJobsKey, testUSAJobsEmail)

	_, _, err := c.Get(context.Background(), usajobsSearch, map[string]string{"Authorization-Key": keyRef, "User-Agent": "spoof"})
	require.NoError(t, err)
	_, _, err = c.Get(context.Background(), "https://data.usajobs.gov/api/Search/?Page=2", map[string]string{"Authorization-Key": keyRef})
	require.NoError(t, err, "the documented /api/Search spelling")

	for _, tc := range []struct {
		url string
		hdr map[string]string
	}{
		{usajobsSearch, nil},
		{usajobsSearch, map[string]string{"Authorization-Key": "another-key"}},
		{"https://data.usajobs.gov/api/codelist/agencysubelements", map[string]string{"Authorization-Key": keyRef}},
		{"https://data.usajobs.gov/api/historicjoa", map[string]string{"Authorization-Key": keyRef}},
		{"https://www.usajobs.gov/api/search", nil},
	} {
		_, _, err := c.Get(context.Background(), tc.url, tc.hdr)
		require.ErrorIs(t, err, robots.ErrDisallowed, tc.url)
	}
	require.Equal(t, []string{usajobsSearch, "https://data.usajobs.gov/api/Search/?Page=2"}, d.seen)
	assert.Equal(t, []string{testUSAJobsEmail, testUSAJobsEmail}, d.ua)

	// Other hosts: unaffected, the bot's own User-Agent.
	open := &recordingDoer{}
	c = NewClientFromDoer(open, botUA).WithUSAJobs(testUSAJobsKey, testUSAJobsEmail)
	_, _, err = c.Get(context.Background(), "https://example.org/jobs", map[string]string{"Authorization-Key": "x"})
	require.NoError(t, err)
	require.Len(t, open.reqs, 1)
	assert.Equal(t, botUA, open.reqs[0].Header.Get("User-Agent"))
}

// A redirect out of the Search API (to another host or path) is refused,
// so the key and the exemption go nowhere else.
func TestUSAJobsRefusesRedirectsOut(t *testing.T) {
	mk := func(u string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, u, nil)
		require.NoError(t, err)
		return r
	}
	require.ErrorIs(t, publicRedirectPolicy(mk("https://evil.example/collect"), []*http.Request{mk(usajobsSearch)}), ErrExemptRedirect)
	require.ErrorIs(t, publicRedirectPolicy(mk("https://data.usajobs.gov/api/historicjoa"), []*http.Request{mk(usajobsSearch)}), ErrExemptRedirect)
	require.NoError(t, publicRedirectPolicy(mk("https://data.usajobs.gov/api/Search?Page=1"), []*http.Request{mk(usajobsSearch)}))

	// Any request to the credential's host: a redirect elsewhere is
	// refused (Go forwards custom headers such as Authorization-Key).
	require.ErrorIs(t, publicRedirectPolicy(mk("https://evil.example/collect"), []*http.Request{mk("https://data.usajobs.gov/api/other")}), ErrExemptRedirect)
	require.ErrorIs(t, publicRedirectPolicy(mk("http://data.usajobs.gov/api/search"), []*http.Request{mk("https://data.usajobs.gov/api/other")}), ErrExemptRedirect)
	assert.True(t, RobotsExemptEndpoint("https://data.usajobs.gov/api/search?JobCategoryCode=0083"), "verification does not report the Search API as closed")
	assert.False(t, RobotsExemptEndpoint("https://data.usajobs.gov/api/historicjoa"))
	assert.False(t, RobotsExemptEndpoint("https://data.usajobs.gov/api%2fsearch"), "an encoded path is not the endpoint")
	assert.False(t, RobotsExemptEndpoint("https://u@data.usajobs.gov/api/search"), "userinfo is refused")

	d := redirectedDoer{to: "https://elsewhere.example/jobs"}
	_, _, err := NewClientFromDoer(d, botUA).RespectRobots().WithUSAJobs(testUSAJobsKey, testUSAJobsEmail).
		Get(context.Background(), usajobsSearch, map[string]string{"Authorization-Key": keyRef})
	require.ErrorIs(t, err, ErrExemptRedirect)
}

// recordingDoer answers 200 to everything (robots.txt allows all) and
// records the other requests.
type recordingDoer struct {
	reqs []*http.Request
}

func (d *recordingDoer) Do(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/robots.txt" {
		d.reqs = append(d.reqs, r)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok"))}, nil
}
