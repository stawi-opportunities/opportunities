//go:build integration

package v1

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvfixes"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvreport"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/cv"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type paidTier struct{}

func (paidTier) Paid(context.Context, string) (bool, error) { return true, nil }

type storedFixes struct{ rec *candidatestore.CVFixesRecord }

func (s storedFixes) Latest(context.Context, string) (*candidatestore.CVFixesRecord, error) {
	return s.rec, nil
}

// The paid report scores the CV for the job the seeker asked for, not the
// matching summary built around it, and the site gives the same advice.
func TestATSReport_ScoresTheCVAndAgreesWithTheSite(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, current_title, target_job_title, strong_skills, work_history)
		VALUES ('c', 'c', 'Shop attendant', 'Registered nurse', '{triage,wound care}',
		'[{"company":"City Hospital","title":"Nurse","start_date":"2021","summary":"Cared for 24 patients a shift."}]'),
		('empty', 'empty', '', 'Nurse', '{}', '[]')`)
	require.NoError(t, err)
	cvText := strings.Repeat("Nurse with skills in triage and wound care. Work experience: City Hospital. Education: diploma in nursing. ", 6)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_placement_profiles (candidate_id, summary_text, qualifications_text)
		VALUES ('c', $1, $2), ('empty', $1, '## Qualifications' || chr(10) || '(CV not yet provided)')`,
		"# Matching persona v1\nAbout: immunisation, giving medicines, infection control", "## Qualifications\n"+cvText)
	require.NoError(t, err)

	reports := &cvreport.Service{DB: db, Scorer: cv.NewScorer()}
	report, read, err := reports.Report(ctx, "c")
	require.NoError(t, err)
	require.Equal(t, strings.TrimSpace(cvText), read.Text)
	require.Equal(t, "Registered nurse", report.TargetRole)
	require.Equal(t, "nurse", report.RoleFamily)
	var words []string
	for _, f := range report.PriorityFixes {
		words = append(words, f.Suggestions...)
	}
	require.Contains(t, words, "giving medicines", "our own matching notes are not the CV")
	require.NotContains(t, words, "wound care")

	fulfil := &ATSReportFulfiller{Deps: ATSReportDeps{DB: db, Scorer: cv.NewScorer()}}
	require.NoError(t, fulfil.FulfillOneTime(ctx, "c", string(billing.ProductATSReport), "p"))
	var raw []byte
	require.NoError(t, db.QueryRowContext(ctx, `SELECT cv_report_json FROM candidate_profiles WHERE id = 'c'`).Scan(&raw))
	var mailed cv.MatchAwareReport
	require.NoError(t, json.Unmarshal(raw, &mailed))
	require.Equal(t, report.OverallScore, mailed.Overall.OverallScore)
	require.Equal(t, report.PriorityFixes, mailed.Overall.PriorityFixes)

	// Stored at upload, for another job title: the site shows today's advice.
	stored := storedFixes{&candidatestore.CVFixesRecord{CVVersion: 1, Fixes: []candidatestore.CVFix{{ID: "add-keywords", Title: "Add missing keywords: teamwork"}}}}
	view, err := (&cvfixes.Service{Store: stored, Tier: paidTier{}, Advisor: reports}).For(ctx, "c")
	require.NoError(t, err)
	require.True(t, view.Present)
	require.Len(t, view.Fixes, len(mailed.Overall.PriorityFixes))
	for i, f := range mailed.Overall.PriorityFixes {
		require.Equal(t, candidatestore.CVFix{ID: f.ID, Title: f.Title, Impact: f.Impact, Category: f.Category, Why: f.Why, Suggestions: f.Suggestions}, view.Fixes[i])
	}

	// No CV: nothing to score, and nothing to sell a report on.
	none, read, err := reports.Report(ctx, "empty")
	require.NoError(t, err)
	require.Nil(t, none)
	require.False(t, read.Scorable())
}

// Without a CV text the report reads what the seeker filled in on the CV page.
func TestCVReport_ReadsTheCVPageWithoutAnUpload(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, name, current_title, bio, strong_skills, work_history)
		VALUES ('c', 'c', 'Suresh', 'Farm worker', 'Ten years on dairy farms.', '{milking}',
		'[{"company":"Green Farm","title":"Farm worker","summary":"Milked 12 cows twice a day."}]')`)
	require.NoError(t, err)
	got, err := (&cvreport.Service{DB: db, Scorer: cv.NewScorer()}).Read(ctx, "c")
	require.NoError(t, err)
	require.Equal(t, "Suresh\nFarm worker\n\nProfile\nTen years on dairy farms.\n\nSkills\nmilking\n\nWork experience\nFarm worker, Green Farm\nMilked 12 cows twice a day.", got.Text)
	require.Equal(t, "Farm worker", got.TargetRole)
}
