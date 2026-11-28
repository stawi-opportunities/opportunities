//go:build integration

package matching_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// A candidate who states no country preference (nil or empty slice) must
// still get an index row ("no country" = any country) and be matched by
// opportunities from every country. pq.Array(nil) is SQL NULL; writing it
// into the NOT NULL countries/kinds columns used to fail the upsert, so the
// candidate had no index row and never received any matches.
func TestIndexStore_NoCountryPreferenceMeansAnyCountry(t *testing.T) {
	cases := []struct {
		name      string
		countries []string
		kinds     []string
		wantKinds []string
	}{
		{name: "nil countries", countries: nil, kinds: []string{"job"}, wantKinds: []string{"job"}},
		{name: "empty countries", countries: []string{}, kinds: []string{"job"}, wantKinds: []string{"job"}},
		{name: "blank country entries", countries: []string{"", "  "}, kinds: []string{"job"}, wantKinds: []string{"job"}},
		{name: "nil kinds default to job", countries: nil, kinds: nil, wantKinds: []string{"job"}},
	}
	db, ctx := setupStoreDB(t)
	idx := matching.NewIndexStore(db)
	knn := matching.NewKNN(db)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, `DELETE FROM candidate_match_indexes`)
			require.NoError(t, err)

			require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{
				CandidateID: "c_any", Embedding: unitVec(1024, 0),
				MinScore: 0.5, DailyCap: 25, WeeklyCap: 100,
				Kinds: tc.kinds, Countries: tc.countries, Enabled: true,
			}), "upsert must accept a candidate without a country preference")

			got, err := idx.Get(ctx, "c_any")
			require.NoError(t, err)
			require.Empty(t, got.Countries)
			require.Equal(t, tc.wantKinds, got.Kinds)

			for _, country := range []string{"KE", "NG", ""} {
				hits, err := knn.FanOutKNN(ctx, matching.FanOutKNNParams{
					OppEmbedding: unitVec(1024, 0), OppKind: "job", OppCountry: country, Limit: 10,
				})
				require.NoError(t, err)
				require.Len(t, hits, 1, "opportunity in %q must reach a no-country candidate", country)
				require.Equal(t, "c_any", hits[0].CandidateID)
			}
		})
	}
}

func TestIndexStore_UpsertFiltersClearsCountriesToAny(t *testing.T) {
	db, ctx := setupStoreDB(t)
	idx := matching.NewIndexStore(db)

	require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{
		CandidateID: "c1", Embedding: unitVec(1024, 0),
		MinScore: 0.5, DailyCap: 25, WeeklyCap: 100,
		Kinds: []string{"job"}, Countries: []string{"KE"}, Enabled: true,
	}))

	require.NoError(t, idx.UpsertFilters(ctx, "c1", matching.IndexFilters{Countries: nil}),
		"clearing the country preference must not write NULL")

	got, err := idx.Get(ctx, "c1")
	require.NoError(t, err)
	require.Empty(t, got.Countries)
	require.Equal(t, []string{"job"}, got.Kinds)
}

// With HardCountries on, a candidate with no country preference must not
// filter opportunities out (cardinality(NULL) is NULL, not 0).
func TestReverseKNN_HardCountriesWithoutPreferenceReturnsAllCountries(t *testing.T) {
	db, ctx := setupStoreDB(t)
	knn := matching.NewKNN(db)

	_, err := db.ExecContext(ctx, `
		ALTER TABLE opportunities
			ADD COLUMN IF NOT EXISTS embedding vector(1024),
			ADD COLUMN IF NOT EXISTS kind TEXT,
			ADD COLUMN IF NOT EXISTS country TEXT,
			ADD COLUMN IF NOT EXISTS first_seen_at TIMESTAMPTZ DEFAULT now()
	`)
	require.NoError(t, err)
	now := time.Now().UTC()
	for i, c := range []string{"KE", "NG"} {
		_, err := db.ExecContext(ctx, `
			INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at, status, hidden, embedding, country, first_seen_at)
			VALUES ($1::varchar(20), $1::text, 'job', $1::text, 'https://example.test/apply/' || $1::text, now(), 'active', false, $2::vector, $3, $4)
		`, "opp_"+c, vectorLiteralFor(unitVec(1024, i)), c, now)
		require.NoError(t, err)
	}

	for _, countries := range [][]string{nil, {}} {
		hits, err := knn.ReverseKNN(ctx, matching.ReverseKNNParams{
			CandidateEmbedding: unitVec(1024, 0),
			Countries:          countries,
			HardCountries:      true,
			Since:              now.Add(-time.Hour),
			Limit:              10,
		})
		require.NoError(t, err)
		ids := make([]string, 0, len(hits))
		for _, h := range hits {
			ids = append(ids, h.OpportunityID)
		}
		require.ElementsMatch(t, []string{"opp_KE", "opp_NG"}, ids, "countries=%#v", countries)
	}
}

// HardCountries must treat the candidate's "remote" entry and opportunities
// with an empty country the way fan-out does: "remote" accepts any country,
// and an opportunity without a country is not excluded.
func TestReverseKNN_HardCountriesRemoteAndEmptyCountry(t *testing.T) {
	db, ctx := setupStoreDB(t)
	knn := matching.NewKNN(db)

	_, err := db.ExecContext(ctx, `
		ALTER TABLE opportunities
			ADD COLUMN IF NOT EXISTS embedding vector(1024),
			ADD COLUMN IF NOT EXISTS kind TEXT,
			ADD COLUMN IF NOT EXISTS country TEXT,
			ADD COLUMN IF NOT EXISTS first_seen_at TIMESTAMPTZ DEFAULT now()
	`)
	require.NoError(t, err)
	now := time.Now().UTC()
	for i, c := range []string{"KE", "NG", ""} {
		id := "opp_" + c
		if c == "" {
			id = "opp_none"
		}
		_, err := db.ExecContext(ctx, `
			INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at, status, hidden, embedding, country, first_seen_at)
			VALUES ($1::varchar(20), $1::text, 'job', $1::text, 'https://example.test/apply/' || $1::text, now(), 'active', false, $2::vector, $3, $4)
		`, id, vectorLiteralFor(unitVec(1024, i)), c, now)
		require.NoError(t, err)
	}

	cases := []struct {
		name      string
		countries []string
		want      []string
	}{
		{name: "remote accepts every country", countries: []string{"remote"}, want: []string{"opp_KE", "opp_NG", "opp_none"}},
		{name: "country filter keeps opportunities without a country", countries: []string{"KE"}, want: []string{"opp_KE", "opp_none"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hits, err := knn.ReverseKNN(ctx, matching.ReverseKNNParams{
				CandidateEmbedding: unitVec(1024, 0),
				Countries:          tc.countries,
				HardCountries:      true,
				Since:              now.Add(-time.Hour),
				Limit:              10,
			})
			require.NoError(t, err)
			ids := make([]string, 0, len(hits))
			for _, h := range hits {
				ids = append(ids, h.OpportunityID)
			}
			require.ElementsMatch(t, tc.want, ids)
		})
	}
}
