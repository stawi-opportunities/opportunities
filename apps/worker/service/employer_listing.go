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
	ApplyEmployerListing(ctx context.Context, l eventsv1.EmployerListingV1) (jobqueue.EmployerListingResult, error)
	ClearEmployerEmbedPending(ctx context.Context, jobID string, revision int64) error
}

// EmployerListingHandler consumes SubjectEmployerListing: each message is
// the full public state of one Stawi CV Hire job (or free post) at a
// revision, applied to the opportunities table (newer revisions only). A
// listing that is visible afterwards is queued for embedding, so it reaches
// candidate matching like a crawled listing does; a held or
// moderator-hidden one is not (EmployerEmbedSweep queues it once a
// moderator releases it).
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
	log := util.Log(ctx).WithField("job_id", l.JobID).WithField("revision", l.Revision).WithField("listed", l.Listed).
		WithField("post", l.Post != nil)
	res, err := h.store.ApplyEmployerListing(ctx, l)
	if errors.Is(err, jobqueue.ErrInvalidEmployerListing) {
		log.WithError(err).Error("employer listing: invalid message dropped")
		return nil
	}
	if err != nil {
		return fmt.Errorf("employer listing: %w", err)
	}
	if !res.Applied {
		log.Debug("employer listing: older or repeated revision skipped")
		return nil
	}
	log.WithField("visible", res.Visible).Info("employer listing applied")
	if !l.Listed || !res.Visible || h.embed == nil {
		return nil
	}
	job := eventsv1.OpportunityEmbedV1{
		OpportunityID: l.JobID, Title: l.Title, IssuingEntity: l.EmployerName,
		Description: l.Description, Kind: "job", PostedAt: l.PublishedAt,
	}
	if p := l.Post; p != nil {
		job.Country = p.Country
		if p.PayMax > 0 {
			v := float64(p.PayMax)
			job.AmountMax = &v
		}
	}
	if job.PostedAt == "" {
		job.PostedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := h.embed.PublishEmbed(ctx, job); err != nil {
		// The listing is live and still marked pending: the sweep retries.
		log.WithError(err).Warn("employer listing: embed not queued")
		return nil
	}
	if err := h.store.ClearEmployerEmbedPending(ctx, l.JobID, l.Revision); err != nil {
		// Only costs a second embed from the sweep.
		log.WithError(err).Warn("employer listing: embed pending not cleared")
	}
	return nil
}

// EmployerEmbedStore is the slice of jobqueue.Store the embed sweep uses.
type EmployerEmbedStore interface {
	ClaimPendingEmployerEmbeds(ctx context.Context, limit int) ([]jobqueue.PendingEmployerEmbed, error)
	ClearEmployerEmbedPending(ctx context.Context, jobID string, revision int64) error
}

// EmployerEmbedSweep queues embeds for employer listings that became
// visible after their listing message was applied (a moderator approved a
// held post) or whose live embed publish failed: every interval it reads
// at most batch pending, visible listings, publishes their embeds and
// clears them.
type EmployerEmbedSweep struct {
	store    EmployerEmbedStore
	embed    EmbedPublisher
	batch    int
	interval time.Duration
}

// NewEmployerEmbedSweep builds the loop (defaults: 50 listings every 30s).
func NewEmployerEmbedSweep(store EmployerEmbedStore, embed EmbedPublisher, batch int, interval time.Duration) *EmployerEmbedSweep {
	if batch <= 0 {
		batch = 50
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &EmployerEmbedSweep{store: store, embed: embed, batch: batch, interval: interval}
}

// Run sweeps until ctx ends.
func (s *EmployerEmbedSweep) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		n, err := s.Step(ctx)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("employer embed sweep: tick aborted; retrying next tick")
		} else if n > 0 {
			util.Log(ctx).WithField("listings", n).Info("employer embed sweep: embeds queued")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Step queues one batch and returns how many listings it cleared. A
// publish failure stops the batch (the queue is likely down); the rest stay
// pending for the next tick.
func (s *EmployerEmbedSweep) Step(ctx context.Context) (int, error) {
	rows, err := s.store.ClaimPendingEmployerEmbeds(ctx, s.batch)
	if err != nil {
		return 0, fmt.Errorf("employer embed sweep: %w", err)
	}
	done := 0
	for _, r := range rows {
		if err := s.embed.PublishEmbed(ctx, r.Embed); err != nil {
			return done, fmt.Errorf("employer embed sweep: publish %s: %w", r.Embed.OpportunityID, err)
		}
		if err := s.store.ClearEmployerEmbedPending(ctx, r.Embed.OpportunityID, r.Revision); err != nil {
			return done, fmt.Errorf("employer embed sweep: %w", err)
		}
		done++
	}
	return done, nil
}

// ContactRevealPurger is the store slice the reveal purge uses.
type ContactRevealPurger interface {
	PurgeContactReveals(ctx context.Context, now time.Time) (int64, error)
}

// ContactRevealPurge deletes old contact reveals (who saw which post's
// number, and from which network) every interval.
func ContactRevealPurge(store ContactRevealPurger, interval time.Duration) func(context.Context) error {
	return func(ctx context.Context) error {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if n, err := store.PurgeContactReveals(ctx, time.Now().UTC()); err != nil {
				util.Log(ctx).WithError(err).Warn("contact reveal purge failed; retrying next tick")
			} else if n > 0 {
				util.Log(ctx).WithField("deleted", n).Info("contact reveal purge: old reveals deleted")
			}
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
			}
		}
	}
}
