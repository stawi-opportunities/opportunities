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

type recordingEmbedder struct{ texts []string }

func (r *recordingEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	r.texts = append(r.texts, text)
	return []float32{1, 0}, nil
}

// Every rebuild embeds the seeker match query when there is one: from the
// fields (upload) or from SeekerQuery (chat rebuilds), never the persona
// template, so the index vector stays in the space the fit calibration uses.
func TestRebuild_EmbedsTheSeekerMatchQuery(t *testing.T) {
	cases := []struct {
		name   string
		fields string
		hook   string
		want   string
	}{
		{"fields carry the query", "Instruct: q\nQuery: Nurse", "Instruct: q\nQuery: other", "Instruct: q\nQuery: Nurse"},
		{"hook supplies the query", "", "Instruct: q\nQuery: Accountant", "Instruct: q\nQuery: Accountant"},
		{"no query: persona summary", "", "", matching.SeekerQueryInstruction + "# Matching persona v1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			emb := &recordingEmbedder{}
			svc := &Service{Store: &memStore{}, Embedder: emb, Index: &fakeIndex{},
				SeekerQuery: func(context.Context, string) string { return tc.hook }}
			in := rebuildInput()
			in.Fields.MatchQuery = tc.fields
			_, err := svc.Rebuild(context.Background(), in)
			if err != nil {
				t.Fatalf("rebuild: %v", err)
			}
			if len(emb.texts) != 1 || !strings.HasPrefix(emb.texts[0], tc.want) {
				t.Fatalf("embedded %q, want prefix %q", emb.texts, tc.want)
			}
		})
	}
}

// An unchanged persona reuses its stored vector only when that vector is in
// the current format: an older one is re-embedded, so it is never written
// back labelled current.
func TestRebuild_ReusesOnlyACurrentFormatVector(t *testing.T) {
	for _, tc := range []struct {
		name     string
		version  int
		reembeds bool
	}{
		{"current vector is reused", matching.CandidateEmbedVersion, false},
		{"E5-era vector is re-embedded", 0, true},
		{"older version is re-embedded", matching.CandidateEmbedVersion - 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emb := &recordingEmbedder{}
			idx := &fakeIndex{}
			svc := &Service{Store: &memStore{}, Embedder: emb, Index: idx}
			if _, err := svc.Rebuild(context.Background(), rebuildInput()); err != nil {
				t.Fatal(err)
			}
			stored := idx.upserts[0]
			stored.Embedding = []float32{0, 1}
			stored.EmbeddingVersion = tc.version
			idx.existing, idx.upserts, emb.texts = &stored, nil, nil

			if _, err := svc.Rebuild(context.Background(), rebuildInput()); err != nil {
				t.Fatal(err)
			}
			if got := len(emb.texts) == 1; got != tc.reembeds {
				t.Fatalf("re-embedded=%v, want %v", got, tc.reembeds)
			}
			if len(idx.upserts) != 1 {
				t.Fatalf("upserts = %d, want 1", len(idx.upserts))
			}
			up := idx.upserts[0]
			if up.EmbeddingVersion != matching.CandidateEmbedVersion {
				t.Fatalf("version = %d", up.EmbeddingVersion)
			}
			if !tc.reembeds && (len(up.Embedding) != 2 || up.Embedding[1] != 1) {
				t.Fatalf("reused vector = %v, want the stored one", up.Embedding)
			}
			if tc.reembeds && up.Embedding[0] != 1 {
				t.Fatalf("vector = %v, want the fresh embedding", up.Embedding)
			}
		})
	}
}
