package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// EmployerListingStore applies an ATS job's listing state to the catalog.
type EmployerListingStore interface {
	ApplyEmployerListing(ctx context.Context, l eventsv1.EmployerListingV1) (bool, error)
}

// EmployerListingHandler consumes SubjectEmployerListing: each message is
// the full public state of one Stawi CV Hire job at a revision, applied to
// the opportunities table (newer revisions only). A listed job is then
// queued for embedding, so it reaches candidate matching like a crawled
// listing does.
type EmployerListingHandler struct {
	store EmployerListingStore
	embed EmbedPublisher
}

// NewEmployerListingHandler builds the consumer; embed may be nil.
func NewEmployerListingHandler(store EmployerListingStore, embed EmbedPublisher) *EmployerListingHandler {
	return &EmployerListingHandler{store: store, embed: embed}
}

// Handle implements the Frame queue worker. A malformed message is logged
// and acknowledged (a retry cannot fix it); any other failure is returned
// so the queue redelivers it.
func (h *EmployerListingHandler) Handle(ctx context.Context, _ map[string]string, payload []byte) error {
	var env eventsv1.Envelope[eventsv1.EmployerListingV1]
	if err := json.Unmarshal(payload, &env); err != nil {
		util.Log(ctx).WithError(err).Error("employer listing: undecodable message dropped")
		return nil
	}
	l := env.Payload
	log := util.Log(ctx).WithField("job_id", l.JobID).WithField("revision", l.Revision).WithField("listed", l.Listed)
	applied, err := h.store.ApplyEmployerListing(ctx, l)
	if errors.Is(err, jobqueue.ErrInvalidEmployerListing) {
		log.WithError(err).Error("employer listing: invalid message dropped")
		return nil
	}
	if err != nil {
		return fmt.Errorf("employer listing: %w", err)
	}
	if !applied {
		log.Debug("employer listing: older or repeated revision skipped")
		return nil
	}
	log.Info("employer listing applied")
	if l.Listed && h.embed != nil {
		job := eventsv1.OpportunityEmbedV1{
			OpportunityID: l.JobID, Title: l.Title, IssuingEntity: l.EmployerName,
			Description: l.Description, Kind: "job", PostedAt: l.PublishedAt,
		}
		if job.PostedAt == "" {
			job.PostedAt = time.Now().UTC().Format(time.RFC3339)
		}
		if err := h.embed.PublishEmbed(ctx, job); err != nil {
			// The listing is live; matching's gap-fill picks it up later.
			log.WithError(err).Warn("employer listing: embed not queued")
		}
	}
	return nil
}
