package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// CVFixesSaver stores a candidate's latest CV fixes
// (candidatestore.CVFixesRepository).
type CVFixesSaver interface {
	Save(ctx context.Context, candidateID string, cvVersion int, fixes []candidatestore.CVFix, modelVersion string) (bool, error)
}

// CVFixesStoreHandler consumes CVImprovedV1 from the events queue and
// keeps each candidate's latest fixes for GET /me/cv/fixes. Redelivery is
// idempotent and a late older version never replaces a newer one (the
// repository decides).
type CVFixesStoreHandler struct {
	store CVFixesSaver
}

// NewCVFixesStoreHandler wires the handler.
func NewCVFixesStoreHandler(store CVFixesSaver) *CVFixesStoreHandler {
	return &CVFixesStoreHandler{store: store}
}

// Name is the topic this handler consumes.
func (h *CVFixesStoreHandler) Name() string { return eventsv1.TopicCVImproved }

// PayloadType returns the raw JSON envelope.
func (h *CVFixesStoreHandler) PayloadType() any {
	var raw json.RawMessage
	return &raw
}

// Validate rejects an empty payload.
func (h *CVFixesStoreHandler) Validate(_ context.Context, payload any) error {
	raw, ok := payload.(*json.RawMessage)
	if !ok || raw == nil || len(*raw) == 0 {
		return errors.New("cv-fixes: empty payload")
	}
	return nil
}

// Execute saves the event's fixes. A store failure is returned so the
// queue redelivers; an undecodable event or one without a candidate can
// never be stored and is acknowledged.
func (h *CVFixesStoreHandler) Execute(ctx context.Context, payload any) error {
	raw, ok := payload.(*json.RawMessage)
	if !ok || raw == nil {
		return errors.New("cv-fixes: unexpected payload type")
	}
	var env eventsv1.Envelope[eventsv1.CVImprovedV1]
	if err := json.Unmarshal(*raw, &env); err != nil {
		// Redelivery cannot fix a malformed message.
		util.Log(ctx).WithError(err).Warn("cv-fixes: undecodable event; dropped")
		return nil
	}
	in := env.Payload
	log := util.Log(ctx).WithField("candidate_id", in.CandidateID).WithField("cv_version", in.CVVersion)
	if in.CandidateID == "" {
		log.Warn("cv-fixes: event without candidate_id; dropped")
		return nil
	}
	fixes := make([]candidatestore.CVFix, 0, len(in.Fixes))
	for _, f := range in.Fixes {
		fixes = append(fixes, candidatestore.CVFix{
			ID:          f.FixID,
			Title:       f.Title,
			Impact:      f.ImpactLevel,
			Category:    f.Category,
			Why:         f.Why,
			Rewrite:     f.Rewrite,
			Suggestions: f.Suggestions,
		})
	}
	stored, err := h.store.Save(ctx, in.CandidateID, in.CVVersion, fixes, in.ModelVersion)
	if err != nil {
		return fmt.Errorf("cv-fixes: save: %w", err)
	}
	log.WithField("fixes", len(fixes)).WithField("stored", stored).Info("cv-fixes: saved")
	return nil
}
