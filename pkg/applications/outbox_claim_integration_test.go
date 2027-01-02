//go:build integration

package applications_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Concurrent workers claiming due outbox rows lease each row exactly once and
// together drain the due set.
func TestOutboxStore_ConcurrentClaimDueLeasesEachRowOnce(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutboxStore(db)
	const rows = 24
	for i := 0; i < rows; i++ {
		due := time.Now().UTC().Add(-time.Minute)
		inserted, err := store.Enqueue(ctx, applications.OutboxItem{
			CandidateID:   "cand_claim",
			Kind:          applications.OutboxKindReminderDue,
			DedupeKey:     fmt.Sprintf("claim-%d", i),
			NextAttemptAt: &due,
		})
		require.NoError(t, err)
		require.True(t, inserted)
	}
	const workers = 6
	type result struct {
		items []applications.OutboxItem
		err   error
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			items, err := store.ClaimDue(ctx, fmt.Sprintf("worker-%d", w), time.Minute, 5, 3)
			results <- result{items: items, err: err}
		}(w)
	}
	wg.Wait()
	close(results)
	claimed := map[string]int{}
	for res := range results {
		require.NoError(t, res.err)
		for _, it := range res.items {
			claimed[it.ID]++
			require.Equal(t, applications.OutboxStatusSending, it.Status)
		}
	}
	// A single round of limit-5 claims can leave rows for another round; drain
	// the remainder and verify every row was claimed by exactly one lease.
	for len(claimed) < rows {
		items, err := store.ClaimDue(ctx, "drain-worker", time.Minute, 100, 3)
		require.NoError(t, err)
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			claimed[it.ID]++
		}
	}
	require.Len(t, claimed, rows, "all due rows should be claimed")
	for id, n := range claimed {
		require.Equal(t, 1, n, "row %s claimed %d times", id, n)
	}
}
