//go:build integration

package savedjobs_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func setup(t *testing.T) (*savedjobs.Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	return savedjobs.NewStore(db), ctx
}

func TestStore_StarUnstarRoundTrip(t *testing.T) {
	s, ctx := setup(t)
	require.NoError(t, s.Star(ctx, "cand_a", "opp_1"))
	require.NoError(t, s.Star(ctx, "cand_a", "opp_2"))
	require.NoError(t, s.Star(ctx, "cand_b", "opp_1"))

	ids, err := s.ListByCandidate(ctx, "cand_a")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"opp_1", "opp_2"}, ids)

	require.NoError(t, s.Unstar(ctx, "cand_a", "opp_1"))
	ids, err = s.ListByCandidate(ctx, "cand_a")
	require.NoError(t, err)
	require.Equal(t, []string{"opp_2"}, ids)
}

func TestStore_StarIsIdempotent(t *testing.T) {
	s, ctx := setup(t)
	require.NoError(t, s.Star(ctx, "cand_c", "opp_x"))
	// Same pair again — no error (ON CONFLICT DO NOTHING).
	require.NoError(t, s.Star(ctx, "cand_c", "opp_x"))
	ids, err := s.ListByCandidate(ctx, "cand_c")
	require.NoError(t, err)
	require.Equal(t, []string{"opp_x"}, ids)
}

func TestStore_UnstarUnknownPairIsNoop(t *testing.T) {
	s, ctx := setup(t)
	require.NoError(t, s.Unstar(ctx, "cand_d", "opp_never_starred"))
}

// A capped star refuses a new pair once the candidate holds `limit` saved
// jobs, but re-starring one they already saved still succeeds, and
// concurrent stars never overshoot the cap.
func TestStore_StarCapped(t *testing.T) {
	s, ctx := setup(t)
	for i := 0; i < 3; i++ {
		ok, err := s.StarCapped(ctx, "cand_cap", fmt.Sprintf("opp_%d", i), 3)
		require.NoError(t, err)
		require.True(t, ok)
	}
	ok, err := s.StarCapped(ctx, "cand_cap", "opp_3", 3)
	require.NoError(t, err)
	require.False(t, ok, "the fourth saved job is over the cap")
	ok, err = s.StarCapped(ctx, "cand_cap", "opp_1", 3)
	require.NoError(t, err)
	require.True(t, ok, "re-starring a saved job is not a new one")
	require.NoError(t, s.Unstar(ctx, "cand_cap", "opp_0"))
	ok, err = s.StarCapped(ctx, "cand_cap", "opp_3", 3)
	require.NoError(t, err)
	require.True(t, ok, "unstarring frees a slot")

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, starErr := s.StarCapped(ctx, "cand_race", fmt.Sprintf("opp_%d", i), 5)
			errs <- starErr
		}(i)
	}
	wg.Wait()
	close(errs)
	for starErr := range errs {
		require.NoError(t, starErr)
	}
	ids, err := s.ListByCandidate(ctx, "cand_race")
	require.NoError(t, err)
	require.Len(t, ids, 5)
}
