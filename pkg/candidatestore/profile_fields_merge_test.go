package candidatestore_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func storedFields() *candidatestore.ProfileFields {
	return &candidatestore.ProfileFields{
		CurrentTitle:    "Staff Nurse",
		TargetJobTitle:  "Nurse",
		Bio:             "Eight years on wards.",
		Skills:          []string{"Triage"},
		YearsExperience: 2,
		WorkHistory: []map[string]any{
			{"title": "A", "description": "old A", "x": 1.0},
			{"title": "B"},
		},
		WorkDetails: domain.WorkDetails{"years": "1to2", "live_in": "no"},
	}
}

func TestMergeProfileFields(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		check func(t *testing.T, got *candidatestore.ProfileFields)
	}{
		{
			name: "only sent keys change",
			body: `{"target_job_title":"Midwife"}`,
			check: func(t *testing.T, got *candidatestore.ProfileFields) {
				require.Equal(t, "Midwife", got.TargetJobTitle)
				require.Equal(t, "Staff Nurse", got.CurrentTitle)
				require.Equal(t, []string{"Triage"}, got.Skills)
				require.Len(t, got.WorkHistory, 2)
			},
		},
		{
			name: "empty and null clear",
			body: `{"bio":"","current_title":null,"skills":null}`,
			check: func(t *testing.T, got *candidatestore.ProfileFields) {
				require.Empty(t, got.Bio)
				require.Empty(t, got.CurrentTitle)
				require.Empty(t, got.Skills)
				require.Equal(t, "Nurse", got.TargetJobTitle)
			},
		},
		{
			name: "a list replaces the list whole: a removed row keeps no old keys",
			body: `{"work_history":[{"title":"B","summary":"s"}]}`,
			check: func(t *testing.T, got *candidatestore.ProfileFields) {
				require.Equal(t, []map[string]any{{"title": "B", "summary": "s"}}, got.WorkHistory)
			},
		},
		{
			name: "work answers: set, clear, ignore unknown",
			body: `{"work_details":{"years":"3to5","live_in":"","colour":"blue","own_motorbike":"maybe"}}`,
			check: func(t *testing.T, got *candidatestore.ProfileFields) {
				require.Equal(t, domain.WorkDetails{"years": "3to5"}, got.WorkDetails)
				require.Equal(t, 3, got.YearsExperience, "the years answer raises years_experience")
			},
		},
		{
			name: "years_experience sent wins over the floor",
			body: `{"work_details":{"years":"gt5"},"years_experience":4}`,
			check: func(t *testing.T, got *candidatestore.ProfileFields) {
				require.Equal(t, 4, got.YearsExperience)
			},
		},
		{
			name: "a null answer clears it",
			body: `{"work_details":{"live_in":null}}`,
			check: func(t *testing.T, got *candidatestore.ProfileFields) {
				require.Equal(t, domain.WorkDetails{"years": "1to2"}, got.WorkDetails)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stored := storedFields()
			got, err := candidatestore.MergeProfileFields(stored, []byte(tc.body))
			require.NoError(t, err)
			tc.check(t, got)
			require.Equal(t, storedFields(), stored, "the stored fields are never changed in place")
		})
	}
}

func TestMergeProfileFields_RejectsANonObject(t *testing.T) {
	for _, body := range []string{`[]`, `"x"`, `{`, `{"skills":"not a list"}`} {
		_, err := candidatestore.MergeProfileFields(storedFields(), []byte(body))
		require.ErrorIs(t, err, candidatestore.ErrInvalidProfileFields, body)
	}
}
