//go:build integration

package matching_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// The seeker fit rules read listing facts the reverse-KNN and fan-out
// lookups now return from the opportunities row (location text, remote,
// language, description); a GapFill against real pgvector keeps only the
// listing a Nairobi ICU nurse can take.
func TestSeekerGapFill_RealPGVectorListingFacts(t *testing.T) {
	db, ctx := setupStoreDB(t)
	now := time.Now().UTC()
	seed := func(id, title, country, attrs string, remote bool, axis int) {
		_, err := db.ExecContext(ctx, `
			INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, embedding, country, remote, attributes, first_seen_at)
			VALUES ($1::varchar(20), $1::text, 'job', $2, 'https://example.test/' || $1::text, 'active', false, $3::vector, $4, $5, $6::jsonb, $7)`,
			id, title, vectorLiteralFor(unitVec(1024, axis)), country, remote, attrs, now)
		require.NoError(t, err)
	}
	seed("icu_nbo", "Critical Care Nurse", "KE", `{"location_text":"Nairobi, Kenya","language":"en","description":"Join our ICU team."}`, false, 0)
	seed("icu_ldn", "ICU Nurse", "", `{"location_text":"London","language":"en"}`, false, 0)
	seed("icu_de", "Intensivpfleger", "", `{"location_text":"Berlin","language":"de"}`, true, 0)
	seed("icu_us", "Remote Nurse Reviewer", "", `{"language":"en","description":"<p>You must be based in the United States.</p>"}`, true, 0)

	knn := matching.NewKNN(db)
	facts, ok, err := knn.OpportunityFacts(ctx, "icu_us")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, facts.Remote)
	require.Contains(t, facts.Description, "United States")
	_, ok, err = knn.OpportunityFacts(ctx, "missing")
	require.NoError(t, err)
	require.False(t, ok)

	store := &fakeStore{}
	_, err = matching.GapFill(ctx, matching.GapFillInput{
		CandidateID: "nurse", Embedding: unitVec(1024, 0), Kinds: []string{"job"},
		Since: now.Add(-time.Hour), MinScore: 0.45, Seeker: nairobiNurse(),
	}, matching.GapFillDeps{
		KNN: knn, Store: store, EventLog: &fakeEventLog{}, Reranker: matching.NoopReranker{},
		Weights: matching.DefaultWeights(),
		Titles:  fixedTitles{sims: map[string]float64{"Critical Care Nurse": 0.88}},
	})
	require.NoError(t, err)
	require.Len(t, store.ms, 1)
	require.Equal(t, "icu_nbo", store.ms[0].OpportunityID)
	fit, _ := store.ms[0].Metadata["fit"].(map[string]any)
	require.Equal(t, matching.LocationMatch, fit["location"], "the fit signals are recorded on the match")
}
