package applyengine_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
)

func TestBuildPreparedPack_GroundedFromStoredFactsOnly(t *testing.T) {
	t.Parallel()
	deadline := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	opp := applyengine.Opportunity{
		ID: "opp_1", Title: "Operations Supervisor", Employer: "Acme Logistics",
		ApplyURL: "https://careers.acme.test/jobs/1", HowToApply: "Apply on the employer site",
		Deadline: &deadline,
	}
	plan := applyengine.Plan{
		OpportunityID: "opp_1", JobID: "opp_1", JobTitle: opp.Title, Employer: opp.Employer,
		TargetKind: applyengine.TargetExternal, AdapterKey: "external",
		Mode: applyengine.ModeExternalDeeplink, Eligible: true,
		ApplyURL: opp.ApplyURL, Instructions: opp.HowToApply,
		RequiredInfo:      []string{"Explicit confirmation before leaving Stawi CV"},
		RequiredDocuments: []string{"CV/profile pack"},
		Missing:           []string{"Your name"},
		Warnings:          []string{"Stawi CV does not submit this application."},
		Pack: &applyengine.CandidatePack{
			Name: "Amina", Headline: "Operations lead", Summary: "Eight years in logistics",
			Skills: []string{"Scheduling", "Fleet"}, Education: "Diploma in Logistics",
			Certifications: "Forklift licence", Languages: []string{"English", "Swahili"},
		},
	}
	pack := applyengine.BuildPreparedPack(plan, opp, now)

	require.Equal(t, now, pack.GeneratedAt)
	require.NotNil(t, pack.Deadline)
	require.True(t, pack.Deadline.Equal(deadline))
	require.NotEmpty(t, pack.Facts)
	require.NotEmpty(t, pack.Checklist)
	require.Contains(t, pack.Text, "Amina")
	require.Contains(t, pack.Text, "Operations Supervisor")
	require.Contains(t, pack.Text, "Acme Logistics")
	require.Contains(t, pack.Text, "Diploma in Logistics")
	require.Contains(t, pack.Text, "Scheduling, Fleet")
	require.Contains(t, pack.Text, "Stawi CV does not submit this application.")
	require.Contains(t, pack.Text, "Your name")
	require.Contains(t, pack.Text, "Stawi CV prepared this pack from your stored profile/CV")
	require.Contains(t, pack.Text, "has not submitted anything")
	// No invented contact details or experience facts.
	require.NotContains(t, pack.Text, "@")
	require.NotContains(t, pack.Text, "phone")
	require.NotContains(t, pack.Text, "years of experience")
	for _, fact := range pack.Facts {
		require.NotEmpty(t, fact.Label)
		require.NotEmpty(t, fact.Value)
		require.Contains(t, []string{"job_listing", "profile"}, fact.Source)
	}
}

func TestBuildPreparedPack_EmptyCandidateDoesNotInventFacts(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	opp := applyengine.Opportunity{
		ID: "opp_2", Title: "Clerk", Employer: "Beta Ltd",
		ApplyURL: "https://beta.test/jobs/9",
	}
	plan := applyengine.Plan{
		OpportunityID: "opp_2", JobTitle: opp.Title, Employer: opp.Employer,
		TargetKind: applyengine.TargetExternal, AdapterKey: "external",
		Mode: applyengine.ModeExternalDeeplink, Eligible: true, ApplyURL: opp.ApplyURL,
		RequiredInfo:      []string{"Explicit confirmation before leaving Stawi CV"},
		RequiredDocuments: []string{"CV/profile pack"},
		Missing:           []string{"Your name", "Current or target job title", "CV summary or skills"},
		Warnings:          []string{"This is an external job."},
	}
	pack := applyengine.BuildPreparedPack(plan, opp, now)

	require.Nil(t, pack.Candidate)
	for _, fact := range pack.Facts {
		require.Equal(t, "job_listing", fact.Source, "no candidate facts should exist")
	}
	require.Contains(t, pack.Text, "No profile or CV facts are stored yet")
	require.Contains(t, pack.Text, "Your name")
	require.Contains(t, pack.Checklist, "Add from your profile: Your name")
	require.NotContains(t, pack.Text, "Amina")
	require.NotContains(t, pack.Text, "experience")
	require.NotContains(t, pack.Text, "@")
}
