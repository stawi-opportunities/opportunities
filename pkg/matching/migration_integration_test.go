//go:build integration

package matching_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The greenfield product schema (models + capability SQL, as the setup Job
// builds it) gives candidate_match_indexes a required pgvector embedding.
func TestCandidateStateUsesGORMWithVectorCapabilities(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)

	_, err := db.ExecContext(ctx, `INSERT INTO candidate_match_indexes
		(candidate_id,embedding) VALUES ('candidate-1', array_fill(0::real, ARRAY[1024])::vector)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_match_indexes (candidate_id) VALUES ('candidate-2')`)
	require.Error(t, err, "embedding must remain required")

	_, err = db.ExecContext(ctx, `INSERT INTO applications
		(application_id,candidate_id,opportunity_id,match_id,status)
		VALUES ('app-1','candidate-1','opportunity-1','match-1','new')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs
		(candidate_id,opportunity_id) VALUES ('candidate-1','opportunity-1')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_checkouts
		(prompt_id,candidate_id,plan_id) VALUES ('prompt-1','candidate-1','pro')`)
	require.NoError(t, err)
}
