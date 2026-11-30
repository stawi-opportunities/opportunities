package v1

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fakeIndexStore struct {
	existing *matching.CandidateIndex
	getErr   error
	upserts  []matching.CandidateIndex
}

func (f *fakeIndexStore) Get(_ context.Context, _ string) (*matching.CandidateIndex, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.existing == nil {
		return nil, matching.ErrNotFound
	}
	cp := *f.existing
	return &cp, nil
}

func (f *fakeIndexStore) Upsert(_ context.Context, ci matching.CandidateIndex) error {
	f.upserts = append(f.upserts, ci)
	cp := ci
	f.existing = &cp
	return nil
}

func (f *fakeIndexStore) CandidatePlanAndSubscription(context.Context, string) (string, string, error) {
	return "", "", nil
}

func embeddingPayload(t *testing.T, candidateID string) []byte {
	t.Helper()
	b, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCandidateEmbedding, eventsv1.CandidateEmbeddingV1{
		CandidateID: candidateID, Vector: []float32{1, 0, 0},
	}))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A transient index read error must not be mistaken for "no row": that
// would upsert defaults and silently widen the candidate's countries to
// "any". The event must fail so it is redelivered.
func TestCandidateChange_IndexReadErrorIsRetriedNotDefaulted(t *testing.T) {
	store := &fakeIndexStore{getErr: errors.New("connection reset by peer")}
	c := NewCandidateChangeConsumer(CandidateChangeConsumerDeps{IndexStore: store, Topic: eventsv1.TopicCandidateEmbedding})

	err := c.handleOnce(context.Background(), embeddingPayload(t, "cand-1"))
	if err == nil {
		t.Fatal("handleOnce = nil, want the read error so the event is redelivered")
	}
	if len(store.upserts) != 0 {
		t.Fatalf("upserted %d rows on a read error, want none: %+v", len(store.upserts), store.upserts)
	}
}

func TestCandidateChange_UpsertPreservesExistingPreferences(t *testing.T) {
	floor := 40000
	cases := []struct {
		name     string
		existing *matching.CandidateIndex
		want     func(t *testing.T, got matching.CandidateIndex)
	}{
		{
			name: "no row yet gets defaults",
			want: func(t *testing.T, got matching.CandidateIndex) {
				if !got.Enabled || len(got.Countries) != 0 || len(got.Kinds) != 1 || got.Kinds[0] != "job" {
					t.Fatalf("defaults = %+v", got)
				}
			},
		},
		{
			name: "disabled row stays disabled with its filters",
			existing: &matching.CandidateIndex{
				CandidateID: "cand-1", Embedding: []float32{0, 1, 0}, MinScore: 0.8, DailyCap: 5, WeeklyCap: 20,
				Kinds: []string{"scholarship"}, Countries: []string{"KE"}, SalaryFloorUSD: &floor,
				RemoteOnly: true, Enabled: false,
			},
			want: func(t *testing.T, got matching.CandidateIndex) {
				if got.Enabled {
					t.Fatal("Enabled was forced back to true")
				}
				if len(got.Countries) != 1 || got.Countries[0] != "KE" || got.Kinds[0] != "scholarship" ||
					!got.RemoteOnly || got.SalaryFloorUSD == nil || *got.SalaryFloorUSD != floor {
					t.Fatalf("existing filters lost: %+v", got)
				}
				if got.Embedding[0] != 1 {
					t.Fatalf("embedding not refreshed: %v", got.Embedding)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeIndexStore{existing: tc.existing}
			c := NewCandidateChangeConsumer(CandidateChangeConsumerDeps{IndexStore: store, Topic: eventsv1.TopicCandidateEmbedding})
			if err := c.handleOnce(context.Background(), embeddingPayload(t, "cand-1")); err != nil {
				t.Fatal(err)
			}
			if len(store.upserts) != 1 {
				t.Fatalf("upserts = %d, want 1", len(store.upserts))
			}
			tc.want(t, store.upserts[0])
		})
	}
}

// Only a vector its producer built the current way is stamped current: an
// event from before embed_version existed (or from an older version) is
// stored stale, so the candidate re-embed loop rebuilds it instead of the
// old-format vector passing for a current one.
func TestCandidateChange_StampsCurrentVersionOnlyForCurrentVectors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int
		want    int
	}{
		{"current producer", matching.CandidateEmbedVersion, matching.CandidateEmbedVersion},
		{"pre-version event", 0, 0},
		{"older version", matching.CandidateEmbedVersion - 1, 0},
		{"unknown newer version", matching.CandidateEmbedVersion + 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeIndexStore{}
			c := NewCandidateChangeConsumer(CandidateChangeConsumerDeps{IndexStore: store, Topic: eventsv1.TopicCandidateEmbedding})
			b, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCandidateEmbedding, eventsv1.CandidateEmbeddingV1{
				CandidateID: "cand-v", Vector: []float32{1, 0, 0}, EmbedVersion: tc.version,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.handleOnce(context.Background(), b); err != nil {
				t.Fatalf("handleOnce: %v", err)
			}
			if len(store.upserts) != 1 {
				t.Fatalf("upserts = %d, want 1", len(store.upserts))
			}
			if got := store.upserts[0].EmbeddingVersion; got != tc.want {
				t.Fatalf("embedding_version = %d, want %d", got, tc.want)
			}
		})
	}
}
