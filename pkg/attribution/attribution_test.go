package attribution

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFor(t *testing.T) {
	cases := []struct {
		url      string
		wantName string
		wantOK   bool
	}{
		{"https://remoteok.com/remote-jobs/remote-go-engineer-acme-1093", "RemoteOK", true},
		{"https://www.remoteok.com/remote-jobs/1", "RemoteOK", true},
		{"https://remoteok.io/remote-jobs/1", "RemoteOK", true},
		{"https://jobicy.com/jobs/12345-backend-engineer", "Jobicy", true},
		{"https://JOBICY.com./jobs/1", "Jobicy", true},
		{"https://evilremoteok.com/remote-jobs/1", "", false},
		{"https://remoteok.com.evil.test/x", "", false},
		{"https://careers.acme.example/jobs/42", "", false},
		{"javascript:alert(1)//remoteok.com", "", false},
		{"https://user@remoteok.com/x", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := For(tc.url)
		assert.Equal(t, tc.wantOK, ok, tc.url)
		if tc.wantOK {
			assert.Equal(t, tc.wantName, got.Name, tc.url)
			assert.NotEmpty(t, got.URL, tc.url)
		}
	}
}

func TestCreditsAreComplete(t *testing.T) {
	list := Credits()
	require.NotEmpty(t, list)
	for _, c := range list {
		require.NotEmpty(t, c.Name)
		require.NotEmpty(t, c.SourceType, c.Name)
		require.NotEmpty(t, c.BaseURL, c.Name)
		require.NotEmpty(t, c.Hosts, c.Name)
		require.NotEmpty(t, c.Terms, c.Name)
	}
}

// A credit list that would leave sources uncredited fails closed: the
// embedded file is parsed at start and a bad one panics.
func TestMustParse_FailsClosed(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"not json", `{`},
		{"empty list", `[]`},
		{"source without hosts", `[{"name":"RemoteOK","hosts":[]}]`},
		{"source without a name", `[{"name":" ","hosts":["remoteok.com"]}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Panics(t, func() { mustParse([]byte(tc.raw)) })
		})
	}
	require.NotPanics(t, func() { mustParse(creditsJSON) })
}

// Credits hands out a copy: a caller cannot change the shared list.
func TestCredits_ReturnsACopy(t *testing.T) {
	a := Credits()
	a[0].Hosts[0] = "changed.example"
	require.NotEqual(t, "changed.example", Credits()[0].Hosts[0])
}
