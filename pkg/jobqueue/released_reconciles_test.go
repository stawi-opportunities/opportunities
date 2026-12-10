package jobqueue

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReleasedReconciles_EmbeddedListIsValid(t *testing.T) {
	list, err := ReleasedReconciles()
	require.NoError(t, err)
	require.NotEmpty(t, list)
}

func TestParseReleasedReconciles_RequiresEveryField(t *testing.T) {
	ok := `{"command_id":"c","source_id":"s","reviewed_at":"2026-12-10","reason":"gone at the origin"}`
	cases := map[string]string{
		"missing command":  `[{"source_id":"s","reviewed_at":"2026-12-10","reason":"r"}]`,
		"missing source":   `[{"command_id":"c","reviewed_at":"2026-12-10","reason":"r"}]`,
		"missing reason":   `[{"command_id":"c","source_id":"s","reviewed_at":"2026-12-10"}]`,
		"no review date":   `[{"command_id":"c","source_id":"s","reason":"r"}]`,
		"bad review date":  `[{"command_id":"c","source_id":"s","reviewed_at":"10/12/2026","reason":"r"}]`,
		"not a json array": `{}`,
	}
	for name, in := range cases {
		_, err := parseReleasedReconciles([]byte(in))
		require.Error(t, err, name)
	}
	list, err := parseReleasedReconciles([]byte("[" + ok + "]"))
	require.NoError(t, err)
	require.Len(t, list, 1)
}
