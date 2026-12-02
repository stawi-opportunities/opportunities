//go:build integration

package v1

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type stubBatch struct {
	mu    sync.Mutex
	texts [][]string
	err   error
	// reject fails any request containing this text as a rejection.
	reject string
}

func (s *stubBatch) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	s.mu.Lock()
	s.texts = append(s.texts, texts)
	s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	for _, t := range texts {
		if s.reject != "" && strings.Contains(t, s.reject) {
			return nil, &extraction.EmbedRejectedError{Status: 413, Body: "input too large"}
		}
	}
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = axis(7)
	}
	return out, nil
}

// Seeker vectors from the E5 "query:" era are rebuilt from the current
// profile without touching embedded_at (matches stay current); candidates
// without a profile are marked, and an outage changes nothing.
func TestCandidateReembed_RebuildsOldSeekerVectors(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	index := matching.NewIndexStore(db)
	for _, id := range []string{"withprofile", "noprofile", "current"} {
		require.NoError(t, index.Upsert(ctx, matching.CandidateIndex{CandidateID: id, Embedding: axis(0), MinScore: 0.45,
			Kinds: []string{"job"}, Enabled: true}))
	}
	_, err := db.ExecContext(ctx, `UPDATE candidate_match_indexes SET embedding_version = 2 WHERE candidate_id = 'current'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE candidate_match_indexes SET embedded_at = '2026-11-01' WHERE candidate_id = 'withprofile'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, current_title, seniority) VALUES ('withprofile', 'ICU Nurse', 'Senior')`)
	require.NoError(t, err)

	down := &stubBatch{err: errors.New("embed: failed after 4 attempts: status 503")}
	r := &CandidateReembedder{DB: db, Index: index, Embedder: down}
	_, err = r.Step(ctx)
	require.Error(t, err, "an outage aborts the tick")
	require.Zero(t, embedVersion(t, ctx, db, "withprofile"), "an outage marks nobody")
	// The aborted tick's lease lapses; the next tick takes the rows again.
	_, err = db.ExecContext(ctx, `UPDATE candidate_match_indexes SET reembed_leased_until = now() - interval '1 second'`)
	require.NoError(t, err)

	emb := &stubBatch{}
	r.Embedder = emb
	n, err := r.Step(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Len(t, emb.texts, 1)
	require.Contains(t, emb.texts[0][0], matching.SeekerQueryInstruction)

	var version int
	var embeddedAt string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT embedding_version, embedded_at::date::text FROM candidate_match_indexes
		WHERE candidate_id = 'withprofile'`).Scan(&version, &embeddedAt))
	require.Equal(t, matching.CandidateEmbedVersion, version)
	require.Equal(t, "2026-11-01", embeddedAt, "the format change keeps the current matches current")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT embedding_version FROM candidate_match_indexes WHERE candidate_id = 'noprofile'`).Scan(&version))
	require.Equal(t, -1, version)

	left, err := index.ClaimStaleCandidateVectors(ctx, 10, time.Minute)
	require.NoError(t, err)
	require.Empty(t, left)
}

func seedStale(t *testing.T, ctx context.Context, db *sql.DB, index *matching.IndexStore, id, title, rerank string) {
	t.Helper()
	require.NoError(t, index.Upsert(ctx, matching.CandidateIndex{CandidateID: id, Embedding: axis(0), MinScore: 0.45,
		Kinds: []string{"job"}, Enabled: true, RerankText: rerank}))
	if title != "" {
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, current_title, seniority) VALUES ($1, $2, 'Senior')`, id, title)
		require.NoError(t, err)
	}
}

func embedVersion(t *testing.T, ctx context.Context, db *sql.DB, id string) int {
	t.Helper()
	var v int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT embedding_version FROM candidate_match_indexes WHERE candidate_id = $1`, id).Scan(&v))
	return v
}

// A batch the embedder rejects is retried one candidate at a time: only the
// candidate whose own input is rejected is marked unbuildable; the rest are
// rebuilt in the same tick.
func TestCandidateReembed_RejectedBatchMarksOnlyTheBadRow(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	index := matching.NewIndexStore(db)
	seedStale(t, ctx, db, index, "a-good", "ICU Nurse", "")
	seedStale(t, ctx, db, index, "b-bad", "Poison Title", "")
	seedStale(t, ctx, db, index, "c-good", "Accountant", "")

	emb := &stubBatch{reject: "Poison"}
	r := &CandidateReembedder{DB: db, Index: index, Embedder: emb}
	n, err := r.Step(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.Len(t, emb.texts, 4, "one batch, then one request per candidate")
	require.Equal(t, matching.CandidateEmbedVersion, embedVersion(t, ctx, db, "a-good"))
	require.Equal(t, -1, embedVersion(t, ctx, db, "b-bad"))
	require.Equal(t, matching.CandidateEmbedVersion, embedVersion(t, ctx, db, "c-good"))
}

// An outage during the per-row retry aborts the tick without marking
// anyone: a later tick (once the lease lapses) tries again.
func TestCandidateReembed_OutageDuringRetryMarksNobody(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	index := matching.NewIndexStore(db)
	seedStale(t, ctx, db, index, "a", "ICU Nurse", "")
	seedStale(t, ctx, db, index, "b", "Accountant", "")

	calls := 0
	r := &CandidateReembedder{DB: db, Index: index, Embedder: embedFunc(func(texts []string) ([][]float32, error) {
		calls++
		if calls == 1 {
			return nil, &extraction.EmbedRejectedError{Status: 400}
		}
		return nil, errors.New("embed: status 401: unauthorized")
	})}
	_, err := r.Step(ctx)
	require.Error(t, err)
	require.Zero(t, embedVersion(t, ctx, db, "a"))
	require.Zero(t, embedVersion(t, ctx, db, "b"))
}

type embedFunc func([]string) ([][]float32, error)

func (f embedFunc) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	return f(texts)
}

// Persona-owned vectors are handed to the placement persona rebuild (never
// rebuilt from the CV fields) and are not claimed again while queued.
func TestCandidateReembed_PersonaOwnedRowsAreQueuedForThePersonaRebuild(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	index := matching.NewIndexStore(db)
	seedStale(t, ctx, db, index, "persona", "ICU Nurse", "Senior ICU nurse, Nairobi")
	seedStale(t, ctx, db, index, "cvonly", "Accountant", "")

	var queued []string
	emb := &stubBatch{}
	r := &CandidateReembedder{DB: db, Index: index, Embedder: emb,
		QueuePersona: func(_ context.Context, id string) error { queued = append(queued, id); return nil }}
	n, err := r.Step(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, []string{"persona"}, queued)
	require.Len(t, emb.texts, 1)
	require.Len(t, emb.texts[0], 1, "only the CV-only candidate is embedded from its seeker query")
	require.Equal(t, matching.EmbedVersionPersonaQueued, embedVersion(t, ctx, db, "persona"))

	left, err := index.ClaimStaleCandidateVectors(ctx, 10, time.Minute)
	require.NoError(t, err)
	require.Empty(t, left)
}

// Replicas claim disjoint batches, and a claimed batch is not claimed
// again until its lease lapses.
func TestCandidateReembed_ClaimsAreDisjointAcrossReplicas(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	index := matching.NewIndexStore(db)
	for i := 0; i < 20; i++ {
		seedStale(t, ctx, db, index, fmt.Sprintf("c%02d", i), "", "")
	}
	var (
		mu  sync.Mutex
		got = map[string]int{}
		wg  sync.WaitGroup
	)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claimed, err := index.ClaimStaleCandidateVectors(ctx, 8, time.Minute)
			assert.NoError(t, err)
			mu.Lock()
			defer mu.Unlock()
			for _, c := range claimed {
				got[c.CandidateID]++
			}
		}()
	}
	wg.Wait()
	require.Len(t, got, 20, "every stale row claimed")
	for id, n := range got {
		require.Equal(t, 1, n, "%s claimed by more than one replica", id)
	}
	again, err := index.ClaimStaleCandidateVectors(ctx, 8, time.Minute)
	require.NoError(t, err)
	require.Empty(t, again, "leased rows are not claimed again")

	_, err = db.ExecContext(ctx, `UPDATE candidate_match_indexes SET reembed_leased_until = now() - interval '1 second'`)
	require.NoError(t, err)
	again, err = index.ClaimStaleCandidateVectors(ctx, 100, time.Minute)
	require.NoError(t, err)
	require.Len(t, again, 20, "a lapsed lease frees the row")
}
