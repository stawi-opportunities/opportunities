package applications_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

func TestManagedSLAAge(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		since    time.Time
		wantAge  time.Duration
		wantOver bool
	}{
		{"not started", time.Time{}, 0, false},
		{"future clamps to zero", now.Add(time.Hour), 0, false},
		{"within target", now.Add(-4 * time.Hour), 4 * time.Hour, false},
		{"exactly target is not overdue", now.Add(-applications.ManagedSLATarget), applications.ManagedSLATarget, false},
		{"over target", now.Add(-30 * time.Hour), 30 * time.Hour, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			age, overdue := applications.ManagedSLAAge(now, tc.since)
			require.Equal(t, tc.wantAge, age)
			require.Equal(t, tc.wantOver, overdue)
		})
	}
}

func TestManagedEligibleUsesRealPlanState(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)
	past := now.Add(-time.Minute)
	tests := []struct {
		name         string
		planID       string
		subscription string
		periodEnd    *time.Time
		want         bool
	}{
		{"active managed", "managed", "paid", &future, true},
		{"legacy pro maps to managed", "pro", "paid", &future, true},
		{"trial managed is entitled", "managed", "trial", &future, true},
		{"nil period end still entitled", "managed", "paid", nil, true},
		{"starter excluded", "starter", "paid", &future, false},
		{"free excluded", "managed", "free", &future, false},
		{"past due excluded", "managed", "past_due", &future, false},
		{"cancelled excluded", "managed", "cancelled", &future, false},
		{"expired period excluded", "managed", "paid", &past, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, applications.ManagedEligible(tc.planID, tc.subscription, tc.periodEnd, now))
		})
	}
}

func TestValidateStaffApplicationInput(t *testing.T) {
	valid := applications.StaffApplicationInput{
		CandidateKey: "prof_1", ActorID: "staff_1", JobTitle: "Cook",
		EmployerName: "Kitchen", JobURL: "https://example.test/job/1",
		JobSource: "LinkedIn", Channel: applications.ChannelOnline,
	}
	require.NoError(t, applications.ValidateStaffApplicationInput(valid))

	cases := []struct {
		name string
		edit func(*applications.StaffApplicationInput)
	}{
		{"missing actor", func(in *applications.StaffApplicationInput) { in.ActorID = " " }},
		{"missing candidate", func(in *applications.StaffApplicationInput) { in.CandidateKey = "" }},
		{"missing title", func(in *applications.StaffApplicationInput) { in.JobTitle = " " }},
		{"bad url", func(in *applications.StaffApplicationInput) { in.JobURL = "javascript:alert(1)" }},
		{"bad channel", func(in *applications.StaffApplicationInput) { in.Channel = "carrier_pigeon" }},
		{"long idempotency key", func(in *applications.StaffApplicationInput) { in.IdempotencyKey = string(make([]byte, 201)) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := valid
			tc.edit(&in)
			err := applications.ValidateStaffApplicationInput(in)
			require.Error(t, err)
			require.True(t, errors.Is(err, applications.ErrInvalidManagedInput))
		})
	}
}

func TestValidateStaffOutcomeInputCanonicalisesStage(t *testing.T) {
	for _, tc := range []struct {
		in   applications.SeekerStage
		want applications.SeekerStage
	}{
		{"interview", applications.SeekerInterview},
		{"responded", applications.SeekerInReview},
		{"rejected", applications.SeekerNotSelected},
	} {
		got, err := applications.ValidateStaffOutcomeInput(applications.StaffOutcomeInput{
			CandidateKey: "cand", ApplicationID: "app", ActorID: "staff",
			Stage: tc.in,
		})
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}

	_, err := applications.ValidateStaffOutcomeInput(applications.StaffOutcomeInput{
		CandidateKey: "cand", ApplicationID: "app", ActorID: "staff", Stage: "nonsense",
	})
	require.ErrorIs(t, err, applications.ErrInvalidManagedInput)
}
