package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// HireApplicationSyncer upserts the candidate's tracker row for a Stawi Hire
// application (*applications.Store in production). It returns the tracker
// application whose id keys the outcome ledger.
type HireApplicationSyncer interface {
	SyncHireApplication(ctx context.Context, candidateID string, h applications.HireApplicationSync) (*applications.Application, bool, error)
}

// OutcomeRecorder records one idempotent outcome ledger event
// (*applications.OutcomeStore in production).
type OutcomeRecorder interface {
	Record(ctx context.Context, in applications.OutcomeEventInput) (applications.OutcomeRecordResult, error)
}

// ApplicationStageConsumerDeps wires the Hire stage stream consumer.
type ApplicationStageConsumerDeps struct {
	Store    HireApplicationSyncer
	Outcomes OutcomeRecorder
	// DLQ moves a message to the matching dead-letter subject after the
	// redelivery budget is exhausted. nil returns the error directly.
	DLQ *DLQGuard
	// Now supplies the clock when a payload has no occurrence time.
	Now func() time.Time
}

// ApplicationStageConsumer consumes SubjectApplicationStageChanged: one
// seeker-visible Stawi Hire stage change per message. It keeps the seeker's
// tracker projection current and records the milestone in the outcome ledger
// with ats_reported verification. Retries and replays are idempotent through
// the outbox event id/revision dedupe key.
type ApplicationStageConsumer struct {
	deps ApplicationStageConsumerDeps
}

// NewApplicationStageConsumer constructs the queue consumer.
func NewApplicationStageConsumer(d ApplicationStageConsumerDeps) *ApplicationStageConsumer {
	return &ApplicationStageConsumer{deps: d}
}

// Name implements queue.SubscribeWorker: the queue subject this consumer
// drains.
func (c *ApplicationStageConsumer) Name() string {
	return eventsv1.SubjectApplicationStageChanged
}

// Handle implements queue.SubscribeWorker. Transient failures are returned so
// Frame redelivers; after the DLQ threshold the payload is dead-lettered and
// acknowledged.
func (c *ApplicationStageConsumer) Handle(ctx context.Context, headers map[string]string, payload []byte) error {
	work := func() error { return c.handleOnce(ctx, payload) }
	if c.deps.DLQ == nil {
		return work()
	}
	return c.deps.DLQ.Run(ctx, parseRedeliveryHeader(headers), payload, work)
}

func (c *ApplicationStageConsumer) handleOnce(ctx context.Context, payload []byte) error {
	if len(payload) == 0 {
		return errors.New("application_stage: empty payload")
	}
	var env eventsv1.Envelope[eventsv1.ApplicationStageChangedV1]
	if err := json.Unmarshal(payload, &env); err != nil {
		return fmt.Errorf("application_stage: decode: %w", err)
	}
	ev := env.Payload
	if err := validateApplicationStageEvent(ev); err != nil {
		return err
	}
	if c.deps.Store == nil || c.deps.Outcomes == nil {
		return errors.New("application_stage: tracker store and outcome store are required")
	}

	occurredAt := ev.OccurredAt.UTC()
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
		if c.deps.Now != nil {
			occurredAt = c.deps.Now().UTC()
		}
	}

	// The tracker row links the employer's ATS application id (source_ref)
	// to the candidate's application id used by the outcome ledger. Unknown
	// employer-private values are not part of the payload and never reach
	// this projection.
	synced, _, err := c.deps.Store.SyncHireApplication(ctx, ev.ProfileID, applications.HireApplicationSync{
		ApplicationID: ev.ApplicationID,
		JobID:         ev.JobID,
		Stage:         ev.ToStage,
		UpdatedAt:     occurredAt,
	})
	if err != nil {
		return fmt.Errorf("application_stage: sync tracker: %w", err)
	}
	if synced == nil {
		return errors.New("application_stage: tracker sync returned no application")
	}

	outcome, ok := applications.HireOutcome(ev.ToStage, "")
	if !ok {
		return fmt.Errorf("application_stage: unknown stage %q", ev.ToStage)
	}
	dedupeKey := eventsv1.ApplicationStageDedupeKey(ev.ApplicationID, ev.Revision)
	connectionID := strings.TrimSpace(ev.TenantID) + ":" + strings.TrimSpace(ev.PartitionID)
	if connectionID == ":" {
		connectionID = "default"
	}
	res, err := c.deps.Outcomes.Record(ctx, applications.OutcomeEventInput{
		CandidateID:     synced.CandidateID,
		ApplicationID:   synced.ApplicationID,
		EventType:       applications.OutcomeEventEmployer,
		Outcome:         outcome,
		Verification:    applications.VerificationATSReported,
		Source:          applications.SourceStawiHire,
		Channel:         synced.Channel,
		JobSource:       synced.JobSource,
		Actor:           applications.ActorSystem,
		OccurredAt:      occurredAt,
		AppliedAt:       synced.SubmittedAt,
		DedupeKey:       dedupeKey,
		Provider:        "stawi_hire",
		ConnectionID:    connectionID,
		ExternalEventID: ev.EventID,
		Revision:        ev.Revision,
		Data: map[string]any{
			"source":     "stawi_hire_platform",
			"from_stage": ev.FromStage,
			"to_stage":   ev.ToStage,
			"revision":   ev.Revision,
		},
	})
	if err != nil {
		return fmt.Errorf("application_stage: record outcome: %w", err)
	}
	util.Log(ctx).WithField("application_id", synced.ApplicationID).
		WithField("ats_application_id", ev.ApplicationID).
		WithField("revision", ev.Revision).
		WithField("outcome", string(outcome)).
		WithField("recorded", res.Recorded).
		Info("application_stage: hire stage recorded")
	return nil
}

func validateApplicationStageEvent(ev eventsv1.ApplicationStageChangedV1) error {
	switch {
	case strings.TrimSpace(ev.EventID) == "":
		return errors.New("application_stage: event_id required")
	case strings.TrimSpace(ev.ApplicationID) == "":
		return errors.New("application_stage: application_id required")
	case strings.TrimSpace(ev.ProfileID) == "":
		return errors.New("application_stage: profile_id required")
	case strings.TrimSpace(ev.JobID) == "":
		return errors.New("application_stage: job_id required")
	case ev.Revision <= 0:
		return errors.New("application_stage: revision must be positive")
	}
	switch strings.ToLower(strings.TrimSpace(ev.ToStage)) {
	case "applied", "screen", "screening", "interview", "offer", "hired", "rejected", "withdrawn":
		return nil
	default:
		return fmt.Errorf("application_stage: unknown to_stage %q", ev.ToStage)
	}
}
