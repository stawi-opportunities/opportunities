package v1

import (
	"context"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// PendingRecommendationReleaser clears a candidate's pending recommendation
// when they progress, release or finish a job. *matching.Store implements it.
type PendingRecommendationReleaser interface {
	ReleasePendingForOpportunity(ctx context.Context, candidateID, opportunityID, status, reason string) error
}

// releasePendingRecommendation is best-effort after the candidate's own
// action has succeeded: a failed release must not fail the save/apply/vote,
// and the pending row still expires when its listing closes.
func releasePendingRecommendation(ctx context.Context, rel PendingRecommendationReleaser, candidateID, opportunityID, status, reason string) {
	if rel == nil || candidateID == "" || opportunityID == "" {
		return
	}
	if err := rel.ReleasePendingForOpportunity(ctx, candidateID, opportunityID, status, reason); err != nil {
		util.Log(ctx).WithError(err).
			WithField("candidate_id", candidateID).
			WithField("opportunity_id", opportunityID).
			Warn("me: release pending recommendation failed")
	}
}

// progressedRecommendation marks the pending recommendation cleared because
// the candidate saved, prepared or applied to the offered job.
func progressedRecommendation(ctx context.Context, rel PendingRecommendationReleaser, candidateID, opportunityID, reason string) {
	releasePendingRecommendation(ctx, rel, candidateID, opportunityID, matching.RecommendationProgressed, reason)
}
