package crawlpolicy

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeOptOut(t *testing.T) {
	cases := []struct {
		kind    OptOutKind
		in      string
		want    string
		wantErr bool
	}{
		{OptOutDomain, "Example.COM", "example.com", false},
		{OptOutDomain, "https://www.example.com/jobs?x=1", "example.com", false},
		{OptOutDomain, "careers.example.co.ke.", "careers.example.co.ke", false},
		{OptOutDomain, "localhost", "", true},
		{OptOutDomain, "", "", true},
		{OptOutDomain, "bad_host.com", "", true},
		{OptOutBrand, "Jobberman", "jobberman", false},
		{OptOutBrand, "jo", "", true},
		{OptOutBrand, "jobberman.com", "", true},
		{OptOutURLPrefix, "https://boards.greenhouse.io/AcmeCo/", "boards.greenhouse.io/acmeco", false},
		{OptOutURLPrefix, "boards-api.greenhouse.io/v1/boards/acme/../acme", "boards-api.greenhouse.io/v1/boards/acme", false},
		{OptOutURLPrefix, "https://boards.greenhouse.io", "", true},
		{"robots", "example.com", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeOptOut(tc.kind, tc.in)
		if tc.wantErr {
			assert.Errorf(t, err, "%s %q", tc.kind, tc.in)
			continue
		}
		require.NoErrorf(t, err, "%s %q", tc.kind, tc.in)
		assert.Equalf(t, tc.want, got, "%s %q", tc.kind, tc.in)
	}
}

// Each kind covers exactly what it names: a domain and its subdomains, a
// brand in every country, a URL prefix on a path boundary.
func TestOptOutList_Match(t *testing.T) {
	list := NewOptOutList([]OptOutRule{
		{Kind: OptOutDomain, Value: "example.org"},
		{Kind: OptOutBrand, Value: "jobberman"},
		{Kind: OptOutURLPrefix, Value: "https://boards.greenhouse.io/acme"},
	})
	require.Equal(t, 3, list.Len())
	cases := []struct {
		in   string
		want bool
	}{
		{"https://example.org/jobs", true},
		{"https://careers.EXAMPLE.org./x", true},
		{"example.org", true},
		{"https://notexample.org", false},
		{"https://example.org.evil.test", false},
		{"https://www.jobberman.com/jobs", true},
		{"https://www.jobberman.com.gh", true},
		{"https://jobberman.com.evil.test", false},
		{"https://notjobberman.com", false},
		{"https://boards.greenhouse.io/acme", true},
		{"https://boards.greenhouse.io/Acme/jobs/1?gh_src=x", true},
		{"https://boards.greenhouse.io/%61cme/jobs/1", true},
		{"https://boards.greenhouse.io/other/../acme/jobs", true},
		{"https://boards.greenhouse.io/acmex", false},
		{"https://boards.greenhouse.io/other?for=acme", false},
		{"::not a url", false},
		{"", false},
	}
	for _, tc := range cases {
		_, got := list.Match(tc.in)
		assert.Equalf(t, tc.want, got, "Match(%q)", tc.in)
	}
}

func TestNewOptOutList_DropsInvalidEntries(t *testing.T) {
	list := NewOptOutList([]OptOutRule{{Kind: "bogus", Value: "x"}, {Kind: OptOutDomain, Value: "nodot"}})
	assert.Zero(t, list.Len())
	assert.Len(t, list.Dropped(), 2)
	_, ok := list.Match("https://nodot")
	assert.False(t, ok)
}

type failingOptOuts struct{}

func (failingOptOuts) OptOutList(context.Context) (OptOutList, error) {
	return OptOutList{}, errors.New("db down")
}

func TestCheckOptOut(t *testing.T) {
	ctx := context.Background()
	src := StaticOptOuts(NewOptOutList([]OptOutRule{{Kind: OptOutDomain, Value: "example.org"}}))
	err := CheckOptOut(ctx, src, "https://jobs.example.org/1")
	require.ErrorIs(t, err, ErrOptedOut)
	assert.Contains(t, err.Error(), "domain:example.org", "the error names the entry")

	require.NoError(t, CheckOptOut(ctx, src, "https://example.net/1"))
	require.NoError(t, CheckOptOut(ctx, nil, "https://example.org/1"), "no list configured checks nothing")

	err = CheckOptOut(ctx, failingOptOuts{}, "https://example.net/1")
	require.ErrorIs(t, err, ErrOptOutUnavailable, "an unreadable list refuses rather than crawls unchecked")
	require.NotErrorIs(t, err, ErrOptedOut)
}
