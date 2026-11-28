package placement

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fakeIndex struct {
	existing *matching.CandidateIndex
	getErr   error
	upserts  []matching.CandidateIndex
}

func (f *fakeIndex) Get(context.Context, string) (*matching.CandidateIndex, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.existing == nil {
		return nil, matching.ErrNotFound
	}
	cp := *f.existing
	return &cp, nil
}

func (f *fakeIndex) Upsert(_ context.Context, ci matching.CandidateIndex) error {
	f.upserts = append(f.upserts, ci)
	return nil
}

func (f *fakeIndex) UpsertFilters(context.Context, string, matching.IndexFilters) error {
	if f.existing == nil {
		return matching.ErrNotFound
	}
	return nil
}

func rebuildInput() RebuildInput {
	return RebuildInput{
		CandidateID: "c1",
		Fields: Fields{
			TargetJobTitle: "Engineer",
			ExtraInfo:      strings.Repeat("experience education skills golang backend ", 20),
		},
	}
}

// A transient index read error must not be treated as "no row": the
// defaults would replace the stored countries, caps and enabled flag.
func TestRebuild_IndexReadErrorDoesNotUpsertDefaults(t *testing.T) {
	for _, strict := range []bool{false, true} {
		idx := &fakeIndex{getErr: errors.New("connection reset by peer")}
		svc := &Service{Store: &memStore{}, Embedder: stubEmbedder{vec: []float32{1, 0}}, Index: idx}
		in := rebuildInput()
		in.StrictEmbed = strict

		_, err := svc.Rebuild(context.Background(), in)

		if strict && err == nil {
			t.Fatal("strict rebuild must surface the index read error")
		}
		if !strict && err != nil {
			t.Fatalf("soft rebuild must not fail: %v", err)
		}
		if len(idx.upserts) != 0 {
			t.Fatalf("strict=%v: upserted %+v on a read error, want none", strict, idx.upserts)
		}
	}
}

func TestRebuild_IndexUpsertKeepsDisabledFlag(t *testing.T) {
	idx := &fakeIndex{existing: &matching.CandidateIndex{
		CandidateID: "c1", Embedding: []float32{0, 1}, MinScore: 0.6, DailyCap: 5, WeeklyCap: 20,
		Kinds: []string{"job"}, Countries: []string{"KE"}, Enabled: false,
	}}
	svc := &Service{Store: &memStore{}, Embedder: stubEmbedder{vec: []float32{1, 0}}, Index: idx}

	if _, err := svc.Rebuild(context.Background(), rebuildInput()); err != nil {
		t.Fatal(err)
	}
	if len(idx.upserts) != 1 {
		t.Fatalf("upserts = %d, want 1", len(idx.upserts))
	}
	got := idx.upserts[0]
	if got.Enabled {
		t.Fatal("Enabled was forced back to true")
	}
	if len(got.Countries) != 1 || got.Countries[0] != "KE" {
		t.Fatalf("countries = %v, want existing [KE]", got.Countries)
	}
}

func TestRebuild_NewIndexRowIsEnabled(t *testing.T) {
	idx := &fakeIndex{}
	svc := &Service{Store: &memStore{}, Embedder: stubEmbedder{vec: []float32{1, 0}}, Index: idx}
	if _, err := svc.Rebuild(context.Background(), rebuildInput()); err != nil {
		t.Fatal(err)
	}
	if len(idx.upserts) != 1 || !idx.upserts[0].Enabled {
		t.Fatalf("new row upserts = %+v, want one enabled row", idx.upserts)
	}
}
