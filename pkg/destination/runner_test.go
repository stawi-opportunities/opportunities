package destination

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPerHostBudget_KeepsAFewListingsPerBoardHost(t *testing.T) {
	l := func(id, u string) Listing {
		if u == "" {
			return Listing{CanonicalID: id}
		}
		return Listing{CanonicalID: id, ListingURLs: []string{u}}
	}
	cases := []struct {
		name         string
		in           []Listing
		perHost      int
		wantKept     []string
		wantDeferred []string
	}{
		{"one host over budget", []Listing{l("a", "https://board.example/1"), l("b", "https://board.example/2"), l("c", "https://board.example/3")},
			2, []string{"a", "b"}, []string{"c"}},
		{"host compared without case", []Listing{l("a", "https://Board.example/1"), l("b", "https://board.EXAMPLE/2")},
			1, []string{"a"}, []string{"b"}},
		{"hosts budgeted separately", []Listing{l("a", "https://one.example/1"), l("b", "https://two.example/1"), l("c", "https://one.example/2")},
			1, []string{"a", "b"}, []string{"c"}},
		{"listings without a board url are kept", []Listing{l("a", ""), l("b", ""), l("c", "")},
			1, []string{"a", "b", "c"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keep, deferred := perHostBudget(tc.in, tc.perHost)
			var kept []string
			for _, k := range keep {
				kept = append(kept, k.CanonicalID)
			}
			require.Equal(t, tc.wantKept, kept)
			require.Equal(t, tc.wantDeferred, deferred)
		})
	}
}

func TestRunnerConfig_BacklogPauseNeverExceedsTheInterval(t *testing.T) {
	c := RunnerConfig{}.withDefaults()
	require.Equal(t, 2, c.PerHostPerTick)
	require.Positive(t, c.BacklogPause)
	short := RunnerConfig{Interval: 2e9, BacklogPause: 60e9}.withDefaults()
	require.Equal(t, short.Interval, short.BacklogPause)
}
