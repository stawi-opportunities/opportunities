//go:build integration

package matching_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestRecommendations_ActiveJobLimitDefaultAndPersist(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)

	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('rec-c1', 'rec-c1')`)
	require.NoError(t, err)

	limit, err := s.ActiveJobLimit(ctx, "rec-c1")
	require.NoError(t, err)
	require.Equal(t, matching.DefaultActiveJobLimit, limit, "default active_job_limit is 1")

	require.NoError(t, s.SetActiveJobLimit(ctx, "rec-c1", 3))
	limit, err = s.ActiveJobLimit(ctx, "rec-c1")
	require.NoError(t, err)
	require.Equal(t, 3, limit)

	require.ErrorIs(t, s.SetActiveJobLimit(ctx, "no-such-candidate", 2), matching.ErrNotFound)
}

func TestRecommendations_ActiveJobsFromSavedAndNonTerminalApplications(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	const cand = "rec-c2"
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ($1, $1)`, cand)
	require.NoError(t, err)

	seedJobs := []string{"saved-open", "app-open", "app-terminal", "both", "closed", "interview"}
	for _, id := range seedJobs {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
			VALUES ($1::varchar(20), $1::text, 'job', 'Job '||$1::text, 'https://x.test/'||$1::text, 'active', false)`, id)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET status='closed' WHERE canonical_id='closed'`)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES
		($1, 'saved-open'), ($1, 'both'), ($1, 'closed')`, cand)
	require.NoError(t, err)
	insertApp := func(id, opp, status, seekerStage string) {
		_, err := db.ExecContext(ctx, `INSERT INTO applications
			(application_id, candidate_id, opportunity_id, match_id, status, seeker_stage)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))`,
			id, cand, opp, "m_"+id, status, seekerStage)
		require.NoError(t, err)
	}
	insertApp("a-open", "app-open", "submitted", "")
	insertApp("a-terminal", "app-terminal", "rejected", "")
	insertApp("a-both", "both", "applying", "")
	insertApp("a-interview", "interview", "submitted", "interview")

	// saved-open, app-open, both (deduped), interview = 4; closed and
	// rejected-terminal do not occupy slots.
	n, err := s.ActiveJobsCount(ctx, cand)
	require.NoError(t, err)
	require.Equal(t, 4, n)

	// Mark the active interview application terminal: the slot frees.
	_, err = db.ExecContext(ctx, `UPDATE applications SET seeker_stage='hired' WHERE application_id='a-interview'`)
	require.NoError(t, err)
	n, err = s.ActiveJobsCount(ctx, cand)
	require.NoError(t, err)
	require.Equal(t, 3, n)

	// Lowering the limit never deletes active jobs.
	require.NoError(t, s.SetActiveJobLimit(ctx, cand, 1))
	n, err = s.ActiveJobsCount(ctx, cand)
	require.NoError(t, err)
	require.Equal(t, 3, n)
	var saved int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_saved_jobs WHERE candidate_id=$1`, cand).Scan(&saved))
	require.Equal(t, 3, saved)
}

func TestRecommendations_SinglePendingAndActiveJobGating(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	const cand = "rec-c3"
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ($1, $1)`, cand)
	require.NoError(t, err)
	for _, id := range []string{"o1", "o2", "o3", "o4"} {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
			VALUES ($1::varchar(20), $1::text, 'job', 'Job '||$1::text, 'https://x.test/'||$1::text, 'active', false)`, id)
		require.NoError(t, err)
	}

	// First offer reserves the single pending slot; a second is blocked.
	recID, ok, err := s.ReserveRecommendation(ctx, cand, "o1", "m1", "b1")
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, recID)
	_, ok, err = s.ReserveRecommendation(ctx, cand, "o2", "m2", "b2")
	require.NoError(t, err)
	require.False(t, ok, "a pending recommendation blocks a second offer")

	pending, err := s.PendingRecommendation(ctx, cand)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.Equal(t, "o1", pending.OpportunityID)
	require.Equal(t, recID, pending.ID)

	// Progressing/releasing the offer clears the pending slot.
	require.NoError(t, s.ReleasePendingForOpportunity(ctx, cand, "o1", matching.RecommendationProgressed, "saved"))
	pending, err = s.PendingRecommendation(ctx, cand)
	require.NoError(t, err)
	require.Nil(t, pending)

	// Saving o1 fills the default 1 active-job slot: new offers are blocked.
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ($1, 'o1')`, cand)
	require.NoError(t, err)
	recID2, ok, err := s.ReserveRecommendation(ctx, cand, "o2", "m2", "b2")
	require.NoError(t, err)
	require.False(t, ok, "active jobs at the limit block a new recommendation")
	require.Empty(t, recID2)

	// Raising the limit unblocks the next offer.
	require.NoError(t, s.SetActiveJobLimit(ctx, cand, 2))
	recID3, ok, err := s.ReserveRecommendation(ctx, cand, "o2", "m2", "b2")
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, recID3)
	confirmed, err := s.ConfirmRecommendation(ctx, recID3, cand, "o2", "m2")
	require.NoError(t, err)
	require.True(t, confirmed)
	pending, err = s.PendingRecommendation(ctx, cand)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.Equal(t, "o2", pending.OpportunityID)

	// Lowering the limit back to 1 keeps the existing saved job; offers
	// pause until active jobs fall below the limit.
	require.NoError(t, s.ReleasePendingForOpportunity(ctx, cand, "o2", matching.RecommendationProgressed, "saved"))
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ($1, 'o2')`, cand)
	require.NoError(t, err)
	require.NoError(t, s.SetActiveJobLimit(ctx, cand, 1))
	n, err := s.ActiveJobsCount(ctx, cand)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	_, ok, err = s.ReserveRecommendation(ctx, cand, "o3", "m3", "b3")
	require.NoError(t, err)
	require.False(t, ok, "lowering the limit pauses recommendations without deleting active jobs")

	// Completing one active job frees a slot.
	require.NoError(t, s.SetActiveJobLimit(ctx, cand, 1))
	for _, opp := range []string{"o1", "o2"} {
		_, err = db.ExecContext(ctx, `INSERT INTO applications
			(application_id, candidate_id, opportunity_id, match_id, status)
			VALUES ($1, $2, $3, $4, 'submitted')`, "app-"+opp, cand, opp, "m-"+opp)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, `UPDATE applications SET status='rejected' WHERE application_id='app-o1'`)
	require.NoError(t, err)
	// o1 still has its saved row, so it remains active until archived; remove it
	// by unstarring, freeing the slot.
	_, err = db.ExecContext(ctx, `DELETE FROM candidate_saved_jobs WHERE candidate_id=$1 AND opportunity_id='o1'`, cand)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE applications SET status='rejected' WHERE application_id='app-o2'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM candidate_saved_jobs WHERE candidate_id=$1 AND opportunity_id='o2'`, cand)
	require.NoError(t, err)
	n, err = s.ActiveJobsCount(ctx, cand)
	require.NoError(t, err)
	require.Zero(t, n)
	_, ok, err = s.ReserveRecommendation(ctx, cand, "o3", "m3", "b3")
	require.NoError(t, err)
	require.True(t, ok)
}

func TestRecommendations_ClosedListingReleasesPending(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	const cand = "rec-c4"
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ($1, $1)`, cand)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, deadline)
		VALUES ('soon', 'soon', 'job', 'Soon closed', 'https://x.test/soon', 'active', false, now() + interval '1 hour'),
		       ('other', 'other', 'job', 'Other', 'https://x.test/other', 'active', false, now() + interval '1 hour')`)
	require.NoError(t, err)

	recID, ok, err := s.ReserveRecommendation(ctx, cand, "soon", "m-soon", "b1")
	require.NoError(t, err)
	require.True(t, ok)

	// Closing the offered job releases its pending slot.
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET status='closed' WHERE canonical_id='soon'`)
	require.NoError(t, err)
	pending, err := s.PendingRecommendation(ctx, cand)
	require.NoError(t, err)
	require.Nil(t, pending)
	var status, reason string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT status, release_reason FROM candidate_recommendations WHERE id=$1`, recID).Scan(&status, &reason))
	require.Equal(t, matching.RecommendationExpired, status)
	require.Equal(t, "job_closed", reason)

	// The next open job can occupy the pending slot.
	_, ok, err = s.ReserveRecommendation(ctx, cand, "other", "m-other", "b2")
	require.NoError(t, err)
	require.True(t, ok)
}

func TestRecommendations_ExpireClosedRecommendationsSweep(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	const cand = "rec-c5"
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ($1, $1)`, cand)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
		VALUES ('exp', 'exp', 'job', 'Expired', 'https://x.test/exp', 'active', false)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_recommendations
		(id, candidate_id, opportunity_id, match_id, batch_id, status, offered_at)
		VALUES ('r-exp', $1, 'exp', 'm-exp', 'b', 'pending', now())`, cand)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET hidden=true WHERE canonical_id='exp'`)
	require.NoError(t, err)
	n, err := s.ExpireClosedRecommendations(ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	var status string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status FROM candidate_recommendations WHERE id='r-exp'`).Scan(&status))
	require.Equal(t, matching.RecommendationExpired, status)

}
