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
	list, err := Credits()
	require.NoError(t, err)
	require.NotEmpty(t, list)
	for _, c := range list {
		require.NotEmpty(t, c.Name)
		require.NotEmpty(t, c.SourceType, c.Name)
		require.NotEmpty(t, c.BaseURL, c.Name)
		require.NotEmpty(t, c.Hosts, c.Name)
		require.NotEmpty(t, c.Terms, c.Name)
	}
}
