package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRelatedTerms(t *testing.T) {
	cases := []struct {
		name, title, entity string
		want                []string
	}{
		{
			name:  "role tokens without stop and seniority words",
			title: "Senior Backend Engineer (Remote) — Go / PostgreSQL", entity: "Acme",
			want: []string{"backend", "engineer", "postgresql"},
		},
		{
			name:  "at most five tokens",
			title: "Nurse Midwife Pharmacist Surgeon Dentist Radiologist", entity: "",
			want: []string{"nurse", "midwife", "pharmacist", "surgeon", "dentist"},
		},
		{
			name:  "entity phrase when the title has no token",
			title: "II - of", entity: "  World Health Org ",
			want: []string{"World Health Org"},
		},
		{name: "nothing to match", title: "", entity: "", want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := relatedTerms(tc.title, tc.entity)
			if len(tc.want) == 0 {
				require.Empty(t, got)
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}
