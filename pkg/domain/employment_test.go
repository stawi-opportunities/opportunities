package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Stored employment types are the snake_case keys the SPA labels and the
// listing filters match exactly (ui/app/src/utils/labels.ts EMPLOYMENT_TYPE),
// whatever spelling the board used.
func TestNormalizeEmploymentType_SpellingsShareOneKey(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"full time", "full_time"},
		{"full_time", "full_time"},
		{"full-time", "full_time"},
		{"Full-Time", "full_time"},
		{"FULL_TIME", "full_time"},
		{"Full Time", "full_time"},
		{"fulltime", "full_time"},
		{" Full-time ", "full_time"},
		{"Full Time Permanent", "full_time"},
		{"Permanent - Full time", "full_time"},
		{"part time", "part_time"},
		{"Part-Time", "part_time"},
		{"PART_TIME", "part_time"},
		{"parttime", "part_time"},
		{"Contract", "contract"},
		{"contractor", "contract"},
		{"CONTRACTOR", "contract"},
		{"Contractual", "contract"},
		{"Fixed-term contract", "contract"},
		{"Fixed Term", "contract"},
		{"Temporary", "temporary"},
		{"temp", "temporary"},
		{"Internship", "internship"},
		{"intern", "internship"},
		{"INTERN", "internship"},
		{"Volunteer", "volunteer"},
		{"Voluntary", "volunteer"},
		{"Freelance", "freelance"},
		{"freelancer", "freelance"},
		{"Apprenticeship", "apprenticeship"},
		{"Per Diem", "per_diem"},
		{"PER_DIEM", "per_diem"},
		{"Casual", "casual"},
		{"Other", "other"},
		// A list keeps its first known type (schema.org allows several).
		{"FULL_TIME, PART_TIME", "full_time"},
		{"Part-time / Full-time", "part_time"},
		// Unknown values keep their own key, in the stored form.
		{"Permanent", "permanent"},
		{"Seasonal Work", "seasonal_work"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, NormalizeEmploymentType(tc.in))
		})
	}
}

func TestNormalizeEmploymentType_Idempotent(t *testing.T) {
	for _, in := range []string{"Full-Time", "contractor", "Per Diem", "Seasonal Work", "FULL_TIME, PART_TIME"} {
		once := NormalizeEmploymentType(in)
		require.Equal(t, once, NormalizeEmploymentType(once), in)
	}
}

// The stored keys are exactly the values NormalizeEmploymentType returns
// for the types it knows, so a backfill can skip rows already holding one.
func TestEmploymentTypeKeys_AreTheirOwnKey(t *testing.T) {
	keys := EmploymentTypeKeys()
	require.ElementsMatch(t, []string{"full_time", "part_time", "contract", "temporary", "internship",
		"volunteer", "freelance", "apprenticeship", "per_diem", "casual", "other"}, keys)
	for _, k := range keys {
		require.Equal(t, k, NormalizeEmploymentType(k))
	}
}
