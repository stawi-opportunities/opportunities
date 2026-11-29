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
	err    error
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
}

func (f *fakeBatchEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	f.calls = append(f.calls, texts)
	if f.err != nil {
		return nil, f.err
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

func TestReembedder_StepFailuresStoreNothing(t *testing.T) {
	stale := []jobqueue.StaleEmbedding{{CanonicalID: "a", Title: "x"}, {CanonicalID: "b", Title: "y"}}
	for name, tc := range map[string]struct {
		store *fakeReembedStore
		emb   *fakeBatchEmbedder
	}{
		"embedder down":    {&fakeReembedStore{stale: stale}, &fakeBatchEmbedder{err: errors.New("503")}},
		"short reply":      {&fakeReembedStore{stale: stale}, &fakeBatchEmbedder{short: true}},
		"store read fails": {&fakeReembedStore{err: errors.New("db")}, &fakeBatchEmbedder{}},
	} {
		t.Run(name, func(t *testing.T) {
			n, err := NewReembedder(tc.store, tc.emb, 64, 0).Step(context.Background())
			require.Error(t, err)
			require.Zero(t, n)
			require.Empty(t, tc.store.stored)
		})
	}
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
