package business

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pitabwire/frame/v3"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// FrameListingPublisher publishes listing changes to the catalog queue
// (eventsv1.SubjectEmployerListing, registered with
// frame.WithRegisterPublisher under that reference).
type FrameListingPublisher struct {
	Svc *frame.Service
}

// PublishListing wraps one outbox payload (an EmployerListingV1) in the
// event envelope and publishes it.
func (p FrameListingPublisher) PublishListing(ctx context.Context, body []byte) error {
	if p.Svc == nil || p.Svc.QueueManager() == nil {
		return fmt.Errorf("ats: listing queue not configured")
	}
	var l eventsv1.EmployerListingV1
	if err := json.Unmarshal(body, &l); err != nil {
		return fmt.Errorf("ats: listing payload: %w", err)
	}
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectEmployerListing, l))
	if err != nil {
		return fmt.Errorf("ats: listing envelope: %w", err)
	}
	if err := p.Svc.QueueManager().Publish(ctx, eventsv1.SubjectEmployerListing, raw); err != nil {
		return fmt.Errorf("ats: publish listing: %w", err)
	}
	return nil
}

// StagePublisher carries one seeker-visible application stage change
// (an ApplicationStageChangedV1 JSON body) to the matching outcome consumer.
type StagePublisher interface {
	PublishApplicationStage(ctx context.Context, body []byte) error
}

// FrameApplicationStagePublisher publishes application stage changes to the
// matching queue (eventsv1.SubjectApplicationStageChanged, registered with
// frame.WithRegisterPublisher under that reference).
type FrameApplicationStagePublisher struct {
	Svc *frame.Service
}

// PublishApplicationStage wraps one outbox payload
// (an ApplicationStageChangedV1) in the event envelope and publishes it.
func (p FrameApplicationStagePublisher) PublishApplicationStage(ctx context.Context, body []byte) error {
	if p.Svc == nil || p.Svc.QueueManager() == nil {
		return fmt.Errorf("ats: stage queue not configured")
	}
	var ev eventsv1.ApplicationStageChangedV1
	if err := json.Unmarshal(body, &ev); err != nil {
		return fmt.Errorf("ats: stage payload: %w", err)
	}
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectApplicationStageChanged, ev))
	if err != nil {
		return fmt.Errorf("ats: stage envelope: %w", err)
	}
	if err := p.Svc.QueueManager().Publish(ctx, eventsv1.SubjectApplicationStageChanged, raw); err != nil {
		return fmt.Errorf("ats: publish stage change: %w", err)
	}
	return nil
}
