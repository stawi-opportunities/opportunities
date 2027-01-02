//go:build integration

package fairness_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/fairness"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestStoreReport_RealTablesAggregateSuppressionAndEvidence(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	now := time.Now().UTC().Truncate(time.Second)

	insertProfile := func(id, profileID, title, education string, createdAt time.Time) {
		t.Helper()
		_, err := db.ExecContext(ctx, `
INSERT INTO candidate_profiles (id, profile_id, target_job_title, education_history, created_at, updated_at)
VALUES ($1, $2, $3, $4::jsonb, $5, $5)`, id, profileID, title, education, createdAt)
		require.NoError(t, err)
	}
	insertListing := func(id, title, seniority, country string, remote bool) {
		t.Helper()
		_, err := db.ExecContext(ctx, `
INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, seniority, country, remote)
VALUES ($1::text, $1::text, 'job', $2, 'https://x.test/' || $1::text, 'active', false, $3, $4, $5)`,
			id, title, seniority, country, remote)
		require.NoError(t, err)
	}
	insertMatch := func(candidateID, opportunityID, matchID string, score float64) {
		t.Helper()
		_, err := db.ExecContext(ctx, `
INSERT INTO candidate_matches
  (match_id, candidate_id, opportunity_id, status, score, rerank_score, metadata, created_at, updated_at, last_matched_at)
VALUES ($1, $2, $3, 'new', $4, $4, '{}'::jsonb, $5, $5, $5)`,
			matchID, candidateID, opportunityID, score, now.Add(-30*time.Minute))
		require.NoError(t, err)
	}

	insertListing("job-nurse-a", "Nurse", "mid", "KE", false)
	insertListing("job-nurse-b", "Nurse", "mid", "KE", false)

	// 10 nurses with a structured 2023 graduation year, all matched across two
	// comparable listings and applied to; 5 have ATS interviews and 5 have
	// email-only detected interviews.
	for i := 1; i <= 10; i++ {
		id := fmt.Sprintf("cand-n%02d", i)
		pid := fmt.Sprintf("prof-n%02d", i)
		insertProfile(id, pid, "Nurse", `[{"school":"Example University","degree":"BSc","end_date":"2023"}]`, now.Add(-2*time.Hour))
		if i <= 7 {
			insertMatch(pid, "job-nurse-a", "match-"+id, 0.91)
		} else {
			insertMatch(pid, "job-nurse-b", "match-"+id, 0.89)
		}
	}
	// 6 nurses from the 2015-2019 band, 5 matched on job-nurse-a, no interviews.
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("cand-o%02d", i)
		pid := fmt.Sprintf("prof-o%02d", i)
		insertProfile(id, pid, "Nurse", `[{"school":"Example University","end_date":"2018"}]`, now.Add(-2*time.Hour))
		if i <= 5 {
			insertMatch(pid, "job-nurse-a", "match-"+id, 0.9)
		}
	}
	// A 4-seeker occupation that must be withheld and quarantine its cells.
	for i := 1; i <= 4; i++ {
		insertProfile(fmt.Sprintf("cand-c%02d", i), fmt.Sprintf("prof-c%02d", i), "Clerk", `[]`, now.Add(-2*time.Hour))
	}

	outcomes := applications.NewOutcomeStore(db)
	record := func(candidate, appID string, stage applications.Outcome, verification applications.OutcomeVerification, source applications.Source, dedupe string) {
		t.Helper()
		_, err := outcomes.Record(ctx, applications.OutcomeEventInput{
			CandidateID: candidate, ApplicationID: appID, Source: source, Channel: "online",
			Actor: applications.ActorUser, Verification: verification,
			OccurredAt: now.Add(-20 * time.Minute), DedupeKey: dedupe,
			EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		})
		if err != nil {
			t.Fatalf("record applied %s: %v", appID, err)
		}
		if stage != "" {
			eventType := applications.OutcomeEventStageChanged
			if stage == applications.OutcomeInterview {
				eventType = applications.OutcomeEventInterview
			}
			_, err = outcomes.Record(ctx, applications.OutcomeEventInput{
				CandidateID: candidate, ApplicationID: appID, Source: source, Channel: "online",
				Actor: applications.ActorUser, Verification: verification,
				OccurredAt: now.Add(-10 * time.Minute), DedupeKey: dedupe + ":" + string(stage),
				EventType: eventType, Outcome: stage,
			})
			require.NoError(t, err)
		}
	}
	for i := 1; i <= 10; i++ {
		candidate := fmt.Sprintf("prof-n%02d", i)
		appID := fmt.Sprintf("app-n%02d", i)
		if i <= 5 {
			record(candidate, appID, applications.OutcomeInterview, applications.VerificationATSReported, applications.SourceStawiHire, "ats-"+appID)
		} else {
			record(candidate, appID, applications.OutcomeInterview, applications.VerificationEmailDetected, applications.SourceExternal, "email-"+appID)
		}
	}
	for i := 1; i <= 6; i++ {
		record(fmt.Sprintf("prof-o%02d", i), fmt.Sprintf("app-o%02d", i), "", applications.VerificationCandidateReported, applications.SourceExternal, "apply-"+appIDFor("o", i))
	}

	// A not-for-me vote hides cand-n01's only match and exposure.
	_, err := db.ExecContext(ctx, `
INSERT INTO candidate_match_feedback (candidate_id, opportunity_id, match_id, match_score, vote, source, listing_country)
VALUES ('prof-n01', 'job-nurse-a', 'match-cand-n01', 0.91, 'not_for_me', 'shortlist', 'KE')`)
	require.NoError(t, err)

	store := fairness.NewStore(db, 0.7)
	store.Now = func() time.Time { return now }
	report, err := store.Report(ctx, 90)
	require.NoError(t, err)
	require.Equal(t, fairness.StatusMeasured, report.Status)

	// Graduation year bands derived from stored education_history.
	var nurse2020, nurse2015 fairness.GroupCell
	found2020, found2015 := false, false
	for _, dim := range report.Dimensions {
		if dim.Dimension != fairness.DimensionGraduationYearBand {
			continue
		}
		for _, cell := range dim.Cells {
			require.NotEqual(t, "clerk", cell.Occupation, "small occupation must be quarantined")
			if cell.Occupation == "nurse" && cell.Group == fairness.GraduationBand2020_2024 {
				nurse2020, found2020 = cell, true
			}
			if cell.Occupation == "nurse" && cell.Group == fairness.GraduationBand2015_2019 {
				nurse2015, found2015 = cell, true
			}
		}
	}
	require.True(t, found2020)
	require.True(t, found2015)
	// Not-for-me hides prof-n01's only match: 9 of 10 matched.
	require.Equal(t, 10, nurse2020.Match.Denominator)
	require.Equal(t, 9, nurse2020.Match.Numerator)
	require.Equal(t, 10, nurse2020.VerifiedInterview.Denominator)
	require.Equal(t, 5, nurse2020.VerifiedInterview.Numerator)
	require.InDelta(t, 0.5, nurse2020.VerifiedInterview.Rate, 1e-9)
	// Email-only interviews are separate, not added to the verified headline.
	require.Equal(t, 5, nurse2020.EmailOnlyInterview.Numerator)
	require.InDelta(t, 0.5, nurse2020.EmailOnlyInterview.Rate, 1e-9)
	require.Equal(t, 6, nurse2015.Match.Denominator)
	require.Equal(t, 5, nurse2015.Match.Numerator)
	require.Equal(t, 6, nurse2015.VerifiedInterview.Denominator)
	require.Equal(t, 0, nurse2015.VerifiedInterview.Numerator)

	// A verified interview gap and a match gap generate auditable candidates.
	require.NotEmpty(t, report.Gaps)
	require.NotEmpty(t, report.Mitigations)
	seenInterviewGap := false
	for _, m := range report.Mitigations {
		require.False(t, m.Applied)
		require.Equal(t, "candidate_review", m.Status)
		if m.Kind == "verified_interview_gap_review" && m.Occupation == "nurse" {
			seenInterviewGap = true
			require.InDelta(t, -50.0, m.GapPP, 0.01)
		}
	}
	require.True(t, seenInterviewGap)

	// Exposure: job-nurse-a had 12 exposures before not-for-me, so 11 vs 3.
	require.Len(t, report.Exposure.Cells, 1)
	cell := report.Exposure.Cells[0]
	require.Equal(t, "nurse", cell.Occupation)
	require.Equal(t, "mid", cell.Seniority)
	require.Equal(t, "KE", cell.Location)
	require.Equal(t, 14, cell.Exposures)
	require.Equal(t, 2, cell.Listings)
	require.InDelta(t, 57.14, cell.ExposureGapPP, 0.01)
	require.True(t, cell.ExceedsThreshold)

	// No identifiers leak through JSON.
	body, err := json.Marshal(report)
	require.NoError(t, err)
	text := string(body)
	for _, forbidden := range []string{"prof-n01", "cand-n01", "match-cand", "job-nurse-a", "job-nurse-b"} {
		require.NotContains(t, text, forbidden)
	}
}

func appIDFor(prefix string, i int) string { return fmt.Sprintf("%s%02d", prefix, i) }
