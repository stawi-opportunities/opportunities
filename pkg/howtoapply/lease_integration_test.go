//go:build integration

package howtoapply

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// slowPeeler stands in for a peel stuck behind the inference semaphore.
type slowPeeler struct {
	delay time.Duration
	calls atomic.Int32
}

func (p *slowPeeler) PeelHowToApply(ctx context.Context, _, _, desc string) (string, string, error) {
	p.calls.Add(1)
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	i := strings.Index(desc, "To apply")
	return strings.TrimSpace(desc[:i]), desc[i:], nil
}

// A peel that outlasts the lease (waiting for an inference slot) keeps its
// claim: the lease is renewed while the peel runs, so another tick cannot
// take the same row.
func TestRun_LeaseIsRenewedWhileThePeelRuns(t *testing.T) {
	prev := leaseDuration
	leaseDuration = 2 * time.Second
	t.Cleanup(func() { leaseDuration = prev })

	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	_, err := db.Exec(`CREATE TABLE opportunities (canonical_id varchar(20) primary key, slug text not null, kind text not null, title text not null,
		description text, how_to_apply text, description_raw text, status text not null, hidden bool not null default false,
		first_seen_at timestamptz not null default now(), attributes jsonb not null default '{}', updated_at timestamptz not null default now())`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, description_raw, status, attributes)
		VALUES ('slow', 'slow', 'job', 'Engineer', 'held', $1, 'active', '{"how_to_apply_peel":"pending"}')`,
		strings.Repeat("Build and run the platform services. ", 4)+"To apply, email jobs@example.test.")
	require.NoError(t, err)

	peeler := &slowPeeler{delay: 5 * time.Second}
	var wg sync.WaitGroup
	wg.Go(func() {
		res, err := Run(ctx, db, peeler, BackfillOptions{Limit: 1})
		assert.NoError(t, err)
		assert.Equal(t, 1, res.Peeled)
	})
	// Keep trying to claim the row well past the original lease.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		_, ok, err := claimOne(ctx, db, 0)
		require.NoError(t, err)
		require.False(t, ok, "the row was claimed again while its peel was running")
	}
	wg.Wait()
	require.EqualValues(t, 1, peeler.calls.Load())
}

// A renewal extends only its own claim: once a lapsed lease was taken over by
// another tick, the first holder's renewer must not extend (or steal) it.
func TestRenewLease_OnlyExtendsItsOwnClaim(t *testing.T) {
	prev := leaseDuration
	leaseDuration = time.Second
	t.Cleanup(func() { leaseDuration = prev })

	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	_, err := db.Exec(`CREATE TABLE opportunities (canonical_id varchar(20) primary key, slug text not null, kind text not null, title text not null,
		description text, how_to_apply text, description_raw text, status text not null, hidden bool not null default false,
		first_seen_at timestamptz not null default now(), attributes jsonb not null default '{}', updated_at timestamptz not null default now())`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, description_raw, status, attributes)
		VALUES ('row', 'row', 'job', 'Engineer', 'held', $1, 'active', '{"how_to_apply_peel":"pending"}')`,
		strings.Repeat("Build and run the platform services. ", 4)+"To apply, email jobs@example.test.")
	require.NoError(t, err)

	first, ok, err := claimOne(ctx, db, 0)
	require.NoError(t, err)
	require.True(t, ok)
	time.Sleep(2100 * time.Millisecond) // the first lease lapses
	second, ok, err := claimOne(ctx, db, 0)
	require.NoError(t, err)
	require.True(t, ok, "a lapsed lease can be claimed")
	require.NotEqual(t, first.LeaseOwner, second.LeaseOwner)

	var leaseBefore string
	require.NoError(t, db.QueryRow(`SELECT attributes->>'how_to_apply_peel_lease' FROM opportunities`).Scan(&leaseBefore))
	time.Sleep(1100 * time.Millisecond) // so a renewal would change the stamp
	require.NoError(t, renewLease(ctx, db, first))
	require.NoError(t, releaseLease(ctx, db, first))
	var lease, owner string
	require.NoError(t, db.QueryRow(`SELECT attributes->>'how_to_apply_peel_lease', attributes->>'how_to_apply_peel_lease_owner' FROM opportunities`).Scan(&lease, &owner))
	require.Equal(t, second.LeaseOwner, owner, "the claim stays with its new owner")
	require.Equal(t, leaseBefore, lease, "the old owner neither extends nor releases it")

	require.NoError(t, renewLease(ctx, db, second))
	require.NoError(t, db.QueryRow(`SELECT attributes->>'how_to_apply_peel_lease' FROM opportunities`).Scan(&lease))
	require.Greater(t, lease, leaseBefore, "the owner's own renewal extends it")
}
