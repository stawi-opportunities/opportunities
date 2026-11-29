package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type fakeReembedStore struct {
	stale  []jobqueue.StaleEmbedding
	limits []int
	stored map[string][]float32
	failed []string
	err    error
	locked bool
}

func (f *fakeReembedStore) FailEmbedding(_ context.Context, id string) error {
	f.failed = append(f.failed, id)
	return nil
}

func (f *fakeReembedStore) WithReembedLock(_ context.Context, fn func() error) (bool, error) {
	if f.locked {
		return false, nil
	}
	return true, fn()
}

func (f *fakeReembedStore) StaleEmbeddings(_ context.Context, limit int) ([]jobqueue.StaleEmbedding, error) {
	f.limits = append(f.limits, limit)
	n := min(limit, len(f.stale))
	return f.stale[:n], f.err
}

func (f *fakeReembedStore) SetEmbeddingVersioned(_ context.Context, id string, vec []float32) error {
	if f.stored == nil {
		f.stored = map[string][]float32{}
	}
	f.stored[id] = vec
	return nil
}

type fakeBatchEmbedder struct {
	calls [][]string
	err   error
	short bool
	// bad makes any request containing this text fail (one bad listing).
	bad string
}

func (f *fakeBatchEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	f.calls = append(f.calls, texts)
	if f.err != nil {
		return nil, f.err
	}
	for _, t := range texts {
		if f.bad != "" && strings.Contains(t, f.bad) {
			return nil, errors.New("400 input rejected")
		}
	}
	n := len(texts)
	if f.short {
		n--
	}
	out := make([][]float32, n)
	for i := range out {
		out[i] = []float32{float32(i)}
	}
	return out, nil
}

func TestReembedder_StepEmbedsOneBoundedBatchAsDocuments(t *testing.T) {
	store := &fakeReembedStore{}
	for i := 0; i < 5; i++ {
		store.stale = append(store.stale, jobqueue.StaleEmbedding{CanonicalID: string(rune('a' + i)), Title: "Nurse", IssuingEntity: "Aga Khan", Description: "<p>ICU</p>"})
	}
	emb := &fakeBatchEmbedder{}
	n, err := NewReembedder(store, emb, 3, 0).Step(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, n)
	require.Equal(t, []int{3}, store.limits, "one batch per step")
	require.Len(t, emb.calls, 1, "one embedding request per step")
	require.Equal(t, "Nurse · Aga Khan · ICU", strings.TrimSpace(emb.calls[0][0]), "documents carry no prefix")
	require.Len(t, store.stored, 3)
}

func TestReembedder_StepFailures(t *testing.T) {
	stale := []jobqueue.StaleEmbedding{{CanonicalID: "a", Title: "x"}, {CanonicalID: "b", Title: "y"}}
	t.Run("embedder down: every row counted, nothing stored", func(t *testing.T) {
		store := &fakeReembedStore{stale: stale}
		n, err := NewReembedder(store, &fakeBatchEmbedder{err: errors.New("503")}, 64, 0).Step(context.Background())
		require.NoError(t, err)
		require.Zero(t, n)
		require.Empty(t, store.stored)
		require.Equal(t, []string{"a", "b"}, store.failed)
	})
	t.Run("one bad listing does not block the rest", func(t *testing.T) {
		store := &fakeReembedStore{stale: stale}
		emb := &fakeBatchEmbedder{bad: "y"}
		n, err := NewReembedder(store, emb, 64, 0).Step(context.Background())
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Contains(t, store.stored, "a")
		require.Equal(t, []string{"b"}, store.failed)
		require.Len(t, emb.calls, 3, "the batch, then one request per listing")
	})
	t.Run("short reply falls back to one by one", func(t *testing.T) {
		store := &fakeReembedStore{stale: stale}
		n, err := NewReembedder(store, &fakeBatchEmbedder{short: true}, 64, 0).Step(context.Background())
		require.NoError(t, err)
		require.Zero(t, n, "a short reply to a single input is a failure too")
		require.Len(t, store.failed, 2)
	})
	t.Run("store read fails", func(t *testing.T) {
		n, err := NewReembedder(&fakeReembedStore{err: errors.New("db")}, &fakeBatchEmbedder{}, 64, 0).Step(context.Background())
		require.Error(t, err)
		require.Zero(t, n)
	})
	// Nothing stale: no embedding request at all.
	emb := &fakeBatchEmbedder{}
	n, err := NewReembedder(&fakeReembedStore{}, emb, 64, 0).Step(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, emb.calls)
}

func TestNewReembedder_CapsTheBatchAtTheRequestLimit(t *testing.T) {
	store := &fakeReembedStore{}
	_, _ = NewReembedder(store, &fakeBatchEmbedder{}, 500, 0).Step(context.Background())
	require.Equal(t, []int{128}, store.limits)
}
