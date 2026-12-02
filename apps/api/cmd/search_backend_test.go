package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWithSearchBackend(t *testing.T) {
	require.Equal(t, searchBackendTSVector, newJobsPostgres(nil).searchBackend, "default backend")
	cases := []struct{ in, want string }{
		{"", searchBackendTSVector},
		{"tsvector", searchBackendTSVector},
		{"lakebase_text", searchBackendTSVector},
		{"lakebase", searchBackendTSVector},
		{"pg_search", searchBackendTSVector},
		{"paradedb", searchBackendTSVector},
		{"plain", searchBackendPlain},
		{" PLAIN ", searchBackendPlain},
		{"off", searchBackendPlain},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, newJobsPostgres(nil).withSearchBackend(tc.in).searchBackend)
		})
	}
}
