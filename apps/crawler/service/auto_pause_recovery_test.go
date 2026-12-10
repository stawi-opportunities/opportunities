package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestResolverFailure_MatchesOnlyAResolverSERVFAIL(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{`dial tcp: lookup remoteok.com on 10.43.0.10:53: server misbehaving`, true},
		{`dial tcp: lookup gone.example on 10.43.0.10:53: no such host`, false},
		{`dial tcp: lookup x.example: i/o timeout`, false},
		{`api page https://api.reliefweb.int/v2/jobs returned status 403`, false},
	}
	for _, c := range cases {
		require.Equal(t, c.want, resolverFailure.MatchString(c.msg), c.msg)
	}
}

func TestInterleaveByHost_SpreadsOneHostsSources(t *testing.T) {
	src := func(id, u string) recoveryCandidate {
		s := &domain.Source{BaseURL: u}
		s.ID = id
		return recoveryCandidate{src: s}
	}
	in := []recoveryCandidate{
		src("a1", "https://www.a.test/jobs"), src("a2", "https://a.test/other"), src("a3", "https://A.test"),
		src("b1", "https://b.test"), src("c1", "https://c.test"),
	}
	var got []string
	for _, c := range interleaveByHost(in) {
		got = append(got, c.src.ID)
	}
	require.Equal(t, []string{"a1", "b1", "c1", "a2", "a3"}, got)
	require.Empty(t, interleaveByHost(nil))
}
