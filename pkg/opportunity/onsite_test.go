package opportunity

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Work done at a home, a farm, a gate or a kitchen cannot be done remotely:
// a remote flag on it (NEAIMS sends workStyle "Remote" for live-in
// housemaids in Riyadh) is not believed unless the title itself says the
// job is remote.
func TestRemoteImplausible(t *testing.T) {
	tests := []struct {
		name  string
		kind  string
		title string
		attrs map[string]any
		want  bool
	}{
		{"housemaid abroad", "job", "Housemaid - Saudi Arabia", nil, true},
		{"house maids shouted", "job", "HOUSE MAIDS", nil, true},
		{"house help", "job", "House Help Needed in Kilimani", nil, true},
		{"nanny", "job", "Nanny", nil, true},
		{"cook", "job", "Cook", nil, true},
		{"chef", "job", "Head Chef", nil, true},
		{"driver", "job", "FAMILY DRIVER", nil, true},
		{"watchman", "job", "Night Watchman", nil, true},
		{"security guard", "job", "Security Guard - Doha", nil, true},
		{"farm worker", "job", "Farm Worker", nil, true},
		{"cleaner", "job", "Commercial Cleaner", nil, true},
		{"caregiver", "job", "Caregiver for elderly", nil, true},
		{"care giver", "job", "Care Giver", nil, true},
		{"waitress", "job", "WAITRESS", nil, true},
		{"labourer", "job", "General Labourer", nil, true},
		{"plumber", "job", "Plumber", nil, true},
		{"swahili maid", "job", "Dada wa kazi", nil, true},
		{"security agent", "job", "Security Agent", nil, true},
		{"french guard", "job", "Agent de sécurité", nil, true},
		{"french cleaner", "job", "Agent d'entretien", nil, true},
		{"french cleaning agent", "job", "Agent de nettoyage", nil, true},
		{"chef de cuisine", "job", "Chef de cuisine", nil, true},
		{"chef de partie", "job", "Chef de Partie", nil, true},
		{"chef de rang", "job", "Chef de rang", nil, true},
		{"chef de chantier", "job", "Chef de chantier", nil, true},
		{"cctv operator", "job", "CCTV Operator", nil, true},
		{"hotel reservations agent", "job", "Hotel Reservations Agent", nil, false},
		{"store detective", "job", "Store Detective", nil, true},
		{"special agent", "job", "Special Agent", nil, true},
		{"home-based caregiver", "job", "Home-based Caregiver", nil, true},
		{"remote-areas driver", "job", "Driver - Remote-Areas", nil, true},
		{"remote-capable title beats occupation", "job", "Software Engineer", map[string]any{"occupation": "Driver"}, false},
		// The source's own occupation field names the job when the title
		// does not ("support worker" filed under Housekeeper).
		{"occupation field", "job", "support worker", map[string]any{"occupation": "Housekeeper"}, true},
		// The title says the job is remote: believed.
		{"remote title", "job", "Remote Customer Care Agent", nil, false},
		{"work from home cook", "job", "Recipe Developer / Cook (Work from Home)", nil, false},
		{"remote driver dispatcher", "job", "Remote Driver Support", nil, false},
		// A remote place in the title is not a remote job.
		{"remote area driver", "job", "Driver - Remote Areas", nil, true},
		// Not on-site occupations.
		{"software engineer", "job", "Senior Software Engineer", nil, false},
		{"device driver", "job", "Linux Device Driver Engineer", nil, false},
		{"travel consultant", "job", "Travel Consultant", nil, false},
		{"intelligence analyst", "job", "Threat Intelligence Analyst", nil, false},
		{"chef de projet", "job", "Chef de projet digital", nil, false},
		{"data entry", "job", "Data Entry Clerk", nil, false},
		{"empty title", "job", "", nil, false},
		// Other kinds are never jobs at a place.
		{"scholarship", "scholarship", "Housemaid Scholarship", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, RemoteImplausible(tc.kind, tc.title, tc.attrs))
		})
	}
}
