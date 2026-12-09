//go:build integration

package v1_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// A PUT that sends only some fields (the preferences screen, the name in
// Settings) changes only those: the CV sections the reading filled stay.
// The occupation answers (work_details) round-trip, allow-listed.
func TestProfileFields_PartialPutKeepsTheRestAndWorkDetails(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	_, err := db.ExecContext(ctx, `
INSERT INTO candidate_profiles (id, current_title, target_job_title, skills, bio, education,
    work_history, preferred_countries, work_details)
VALUES ('u_part', 'Staff Nurse', 'Nurse', ARRAY['Triage','Wound care']::text[], 'Eight years on wards.',
    'Diploma in Nursing', '[{"title":"Staff Nurse","company":"KNH"}]', 'KE', '{"years":"gt5"}')`)
	require.NoError(t, err)

	tests := []struct {
		name  string
		body  map[string]any
		check func(t *testing.T, got map[string]any)
	}{
		{
			name: "preferences only",
			body: map[string]any{"target_job_title": "Midwife", "preferred_countries": []string{"UG"}},
			check: func(t *testing.T, got map[string]any) {
				require.Equal(t, "Midwife", got["target_job_title"])
				require.Equal(t, []any{"UG"}, got["preferred_countries"])
				require.Equal(t, "Staff Nurse", got["current_title"])
				require.Equal(t, []any{"Triage", "Wound care"}, got["skills"])
				require.Equal(t, "Eight years on wards.", got["bio"])
				require.Equal(t, "Diploma in Nursing", got["education"])
				require.Len(t, got["work_history"], 1)
			},
		},
		{
			name: "work details merge, unknown answers dropped",
			body: map[string]any{"work_details": map[string]string{"live_in": "either", "colour": "blue", "years": "forever"}},
			check: func(t *testing.T, got map[string]any) {
				require.Equal(t, map[string]any{"years": "gt5", "live_in": "either"}, got["work_details"])
				require.Equal(t, "Midwife", got["target_job_title"], "earlier PUT kept")
			},
		},
		{
			name: "a sent empty value clears it",
			body: map[string]any{"bio": ""},
			check: func(t *testing.T, got map[string]any) {
				_, has := got["bio"]
				require.False(t, has)
				require.Equal(t, []any{"Triage", "Wound care"}, got["skills"])
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := doMe(t, mux, "PUT", "/api/me/profile-fields", tc.body, "u_part", "")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			w = doMe(t, mux, "GET", "/api/me/profile-fields", nil, "u_part", "")
			require.Equal(t, http.StatusOK, w.Code)
			var got map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			tc.check(t, got)
		})
	}
}

// A body that is not a profile-fields object is a 400; a seeker with no
// profile a 404; and a merged write applies on the real row (a removed work
// row keeps no old keys, a cleared answer stays cleared).
func TestProfileFields_PutErrorsAndWholeLists(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	_, err := db.ExecContext(ctx, `
INSERT INTO candidate_profiles (id, work_history, work_details)
VALUES ('u_lists', '[{"title":"A","description":"old A"},{"title":"B"}]', '{"years":"1to2","live_in":"no"}')`)
	require.NoError(t, err)

	w := doMe(t, mux, "PUT", "/api/me/profile-fields", []string{"not", "an", "object"}, "u_lists", "")
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = doMe(t, mux, "PUT", "/api/me/profile-fields", map[string]any{"bio": "x"}, "u_nobody", "")
	require.Equal(t, http.StatusNotFound, w.Code)

	w = doMe(t, mux, "PUT", "/api/me/profile-fields", map[string]any{
		"work_history": []map[string]any{{"title": "B", "summary": "s"}},
		"work_details": map[string]any{"live_in": ""},
	}, "u_lists", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = doMe(t, mux, "GET", "/api/me/profile-fields", nil, "u_lists", "")
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, []any{map[string]any{"title": "B", "summary": "s"}}, got["work_history"])
	require.Equal(t, map[string]any{"years": "1to2"}, got["work_details"])
	require.EqualValues(t, 1, got["years_experience"], "the years answer floors years_experience")
}
