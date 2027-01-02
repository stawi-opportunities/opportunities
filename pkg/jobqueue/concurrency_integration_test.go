//go:build integration

package jobqueue_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

func enqueuePayload(t *testing.T) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"x": 1})
	require.NoError(t, err)
	return b
}

// Concurrent workers lease disjoint queue items: each row is claimed once.
func TestClaim_ConcurrentWorkersLeaseEachRowOnce(t *testing.T) {
	d := newDualDB(t)
	const rows = 24
	payload := enqueuePayload(t)
	for i := 0; i < rows; i++ {
		ext := fmt.Sprintf("c-%02d", i)
		require.NoError(t, d.store.Enqueue(d.ctx, jobqueue.EnqueueRequest{
			VariantID: "v-" + ext, SourceID: "s1", IdempotencyKey: "k-" + ext, Payload: payload,
		}))
	}
	claimed := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			owner := fmt.Sprintf("worker-%d", w)
			for {
				items, err := d.store.Claim(d.ctx, owner, 4, time.Minute)
				if err != nil {
					t.Errorf("claim: %v", err)
					return
				}
				if len(items) == 0 {
					return
				}
				mu.Lock()
				for _, it := range items {
					claimed[it.ID]++
				}
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	require.Len(t, claimed, rows, "all enqueued items should be claimed")
	for id, n := range claimed {
		require.Equal(t, 1, n, "item %s claimed %d times", id, n)
	}
}

// Concurrent producers cannot pass the queue capacity together.
func TestEnqueue_ConcurrentCapacityRespected(t *testing.T) {
	d := newDualDB(t)
	pool := func(context.Context, bool) *gorm.DB { return d.crawl }
	producer := jobqueue.NewProducer(pool, 10)
	payload := enqueuePayload(t)
	const attempts = 30
	type result struct {
		ok  bool
		err error
	}
	results := make(chan result, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			err := producer.Enqueue(d.ctx, jobqueue.EnqueueRequest{
				VariantID: "v-" + fmt.Sprintf("%02d", i), SourceID: "s1",
				IdempotencyKey: "cap-" + fmt.Sprintf("%02d", i), Payload: payload,
			})
			results <- result{ok: err == nil, err: err}
		}(i)
	}
	wg.Wait()
	close(results)
	ok, full := 0, 0
	for res := range results {
		switch {
		case res.ok:
			ok++
		case errors.Is(res.err, jobqueue.ErrCapacity):
			full++
		default:
			t.Fatalf("unexpected enqueue error: %v", res.err)
		}
	}
	require.Equal(t, 10, ok, "capacity should be reached exactly")
	require.Equal(t, attempts-10, full)
	var count int64
	require.NoError(t, d.crawl.Raw(`SELECT count(*) FROM job_ingest_queue`).Scan(&count).Error)
	require.EqualValues(t, 10, count)
}

// Concurrent workers claim every pending catalog command once.
func TestClaimCatalogCommand_ConcurrentLeasesEachOnce(t *testing.T) {
	d := newDualDB(t)
	const rows = 18
	for i := 0; i < rows; i++ {
		id := xid.New().String()
		require.NoError(t, d.crawl.Exec(`INSERT INTO catalog_commands (id, kind, source_id, reason)
			VALUES (?, 'deactivate_source', ?, '')`, id, "src-cmd").Error)
	}
	claimed := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < 5; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			owner := fmt.Sprintf("cmd-worker-%d", w)
			for {
				cmd, err := d.store.ClaimCatalogCommand(d.ctx, owner, time.Minute)
				if err != nil {
					t.Errorf("claim command: %v", err)
					return
				}
				if cmd == nil {
					return
				}
				mu.Lock()
				claimed[cmd.ID]++
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	require.Len(t, claimed, rows)
	for id, n := range claimed {
		require.Equal(t, 1, n, "command %s claimed %d times", id, n)
	}
}

// Concurrent workers claim stale embeddings once and never overlap.
func TestClaimStaleEmbeddings_ConcurrentLeasesEachOnce(t *testing.T) {
	d := newDualDB(t)
	const rows = 20
	for i := 0; i < rows; i++ {
		id := "emb-" + fmt.Sprintf("%02d", i)
		require.NoError(t, d.product.Exec(`INSERT INTO opportunities
			(canonical_id, slug, kind, title, apply_url, status, hidden)
			VALUES (?, ?, 'job', 'Engineer', 'https://x.test/'||?, 'active', false)`, id, id, id).Error)
	}
	claimed := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				rows, err := d.store.ClaimStaleEmbeddings(d.ctx, 4, time.Minute)
				if err != nil {
					t.Errorf("claim embeddings: %v", err)
					return
				}
				if len(rows) == 0 {
					return
				}
				mu.Lock()
				for _, r := range rows {
					claimed[r.CanonicalID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Len(t, claimed, rows)
	for id, n := range claimed {
		require.Equal(t, 1, n, "embedding %s claimed %d times", id, n)
	}
}

// Concurrent employer revisions converge on the newest revision, and no
// older revision overwrites it.
func TestApplyEmployerListing_ConcurrentRevisionsKeepNewest(t *testing.T) {
	d := newPostDB(t, nil)
	base := newPost("poster-" + xid.New().String())
	base.JobID = xid.New().String()
	const last = 12
	var wg sync.WaitGroup
	for rev := 1; rev <= last; rev++ {
		wg.Add(1)
		go func(rev int) {
			defer wg.Done()
			l := base
			p := *base.Post
			l.Post = &p
			l.Revision = int64(rev)
			l.Title = fmt.Sprintf("Revision %d", rev)
			_, err := d.store.ApplyEmployerListing(d.ctx, l)
			require.NoError(t, err)
		}(rev)
	}
	wg.Wait()
	var rec struct {
		Revision int64
	}
	require.NoError(t, d.product.Raw(`SELECT revision FROM employer_listings WHERE job_id = ?`, base.JobID).Scan(&rec).Error)
	require.EqualValues(t, last, rec.Revision)
	var title string
	require.NoError(t, d.product.Raw(`SELECT title FROM opportunities WHERE canonical_id = ?`, base.JobID).Scan(&title).Error)
	require.Equal(t, fmt.Sprintf("Revision %d", last), title)
}
