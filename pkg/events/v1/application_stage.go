package eventsv1

import (
	"strconv"
	"time"
)

// SubjectApplicationStageChanged carries one seeker-visible Stawi Hire (ATS)
// application stage change. The ATS publishes it from its transactional
// outbox through the Frame queue; the matching consumer records it in the
// outcome ledger. The payload deliberately omits employer notes, internal
// scores, summaries, cover notes and actor ids.
const SubjectApplicationStageChanged = "svc.opportunities.ats.application.stage_changed.v1"

// ApplicationStageChangedV1 is the seeker-visible payload of one ATS stage
// change. Revision is monotonic per application, so consumers can apply a
// newer revision only and replaying an event is harmless.
type ApplicationStageChangedV1 struct {
	EventID       string    `json:"event_id"`
	TenantID      string    `json:"tenant_id"`
	PartitionID   string    `json:"partition_id"`
	ApplicationID string    `json:"application_id"`
	ProfileID     string    `json:"profile_id"`
	JobID         string    `json:"job_id"`
	FromStage     string    `json:"from_stage"`
	ToStage       string    `json:"to_stage"`
	Revision      int64     `json:"revision"`
	OccurredAt    time.Time `json:"occurred_at"`
}

// ApplicationStageDedupeKey is the stable outcome-ledger dedupe key for one
// outbox event revision. Retries and replay of the same event yield the same
// key, so each milestone is recorded once.
func ApplicationStageDedupeKey(eventID string, revision int64) string {
	return "ats_stage:" + eventID + ":" + strconv.FormatInt(revision, 10)
}
