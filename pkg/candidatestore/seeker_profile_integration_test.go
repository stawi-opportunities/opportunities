//go:build integration

package candidatestore_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
)

type stubEmbedder struct {
	vec  []float32
	err  error
	last string
}

func (s *stubEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	s.last = text
	return s.vec, s.err
}

func TestSeekerForMatch_EmbedsTheCurrentProfile(t *testing.T) {
	db, ctx := setupDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, current_title, seniority, preferred_locations)
		VALUES ('cand_sk1', 'ICU Nurse', 'Senior', 'Nairobi, Kenya')`)
	require.NoError(t, err)
	stored := []float32{9, 9}

	emb := &stubEmbedder{vec: []float32{1, 2}}
	seeker, vec := candidatestore.SeekerForMatch(ctx, db, emb, stored, "missing", "cand_sk1")
	require.NotNil(t, seeker)
	require.Equal(t, "KE", seeker.HomeCountry)
	require.Equal(t, []float32{1, 2}, vec, "the profile query vector replaces the stored one")
	require.Contains(t, emb.last, "ICU Nurse (senior)")

	seeker, vec = candidatestore.SeekerForMatch(ctx, db, &stubEmbedder{err: errors.New("down")}, stored, "cand_sk1")
	require.NotNil(t, seeker, "rules still apply when the embedder is down")
	require.Equal(t, stored, vec)

	seeker, vec = candidatestore.SeekerForMatch(ctx, db, emb, stored, "nobody")
	require.Nil(t, seeker)
	require.Equal(t, stored, vec)
}

// Concurrent preferred-country widenings all land: the update is a
// compare-and-set on the stored CSV and a loser retries from the committed
// value instead of overwriting it.
func TestAddPreferredCountries_ConcurrentWideningsAllLand(t *testing.T) {
	db, ctx := setupDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('cand_pc1', 'cand_pc1')`)
	require.NoError(t, err)
	countries := []string{"KE", "UG", "TZ", "RW", "ZA", "NG", "GH", "EG", "ET", "SO"}
	var wg sync.WaitGroup
	errs := make(chan error, len(countries))
	for _, c := range countries {
		wg.Add(1)
		go func(c string) {
			defer wg.Done()
			errs <- candidatestore.AddPreferredCountries(ctx, db, "cand_pc1", []string{c})
		}(c)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var raw string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT COALESCE(preferred_countries,'') FROM candidate_profiles WHERE id = 'cand_pc1'`).Scan(&raw))
	got := map[string]bool{}
	for _, c := range strings.Split(raw, ",") {
		if c = strings.TrimSpace(c); c != "" {
			require.False(t, got[c], "duplicate country %q in %q", c, raw)
			got[c] = true
		}
	}
	require.Len(t, got, len(countries), "all concurrent widenings should land: %q", raw)
	for _, c := range countries {
		require.True(t, got[c], "missing %s in %q", c, raw)
	}
}
