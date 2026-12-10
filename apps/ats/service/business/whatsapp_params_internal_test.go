package business

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// The candidate messages carry every WhatsApp template parameter, none
// empty (Meta rejects an empty one), and the booked time as the seeker reads
// it in their country's zone; older outbox rows without a country show UTC.
func TestCandidateMessages_WhatsAppParams(t *testing.T) {
	tests := []struct {
		name     string
		msg      notify.Message
		employer string
		job      string
		slot     string
	}{
		{name: "interview booked in Kenya",
			msg: interviewMessage("", "id1", map[string]any{"profile_id": "p1", "job_title": "Cook",
				"employer_name": "Mama Oliech", "slot_start": "2026-12-14T07:00:00Z", "country": "KE"}),
			employer: "Mama Oliech", job: "Cook", slot: "Mon 14 Dec 2026, 10:00 EAT"},
		{name: "interview booked, older row without a country",
			msg: interviewMessage("", "id2", map[string]any{"profile_id": "p1", "job_title": "Cook",
				"slot_start": "2026-12-14T07:00:00Z"}),
			employer: notify.WAFallbackEmployer, job: "Cook", slot: "Mon 14 Dec 2026, 07:00 UTC"},
		{name: "interview proposed without employer or job",
			msg:      proposedMessage("", "id3", map[string]any{"profile_id": "p1", "job_title": "", "employer_name": ""}),
			employer: notify.WAFallbackEmployer, job: notify.WAFallbackJobTitle},
		{name: "application update",
			msg: applicationMessage("", "id4", map[string]any{"profile_id": "p1", "status": "received",
				"job_title": "Watchman", "employer_name": "Acme"}),
			employer: "Acme", job: "Watchman"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vars := tt.msg.Variables
			require.Equal(t, tt.employer, vars[notify.WAKeyEmployerName])
			require.Equal(t, tt.job, vars[notify.WAKeyJobTitle])
			if tt.slot == "" {
				require.NotContains(t, vars, notify.WAKeySlotLocal)
			} else {
				require.Equal(t, tt.slot, vars[notify.WAKeySlotLocal])
			}
		})
	}
}

// The outbox payload itself is left as stored.
func TestWithWhatsAppParams_DoesNotChangeThePayload(t *testing.T) {
	payload := map[string]any{"job_title": ""}
	_ = withWhatsAppParams(payload)
	require.Equal(t, map[string]any{"job_title": ""}, payload)
}
