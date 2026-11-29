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
