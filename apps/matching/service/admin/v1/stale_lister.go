package v1

import (
	"context"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// InactiveRepo is the candidate store the CV nudge reads and claims.
// *repository.CandidateRepository implements it.
type InactiveRepo interface {
	ListCVNudgeDue(ctx context.Context, staleBefore, nudgedBefore time.Time, limit int) ([]*domain.CandidateProfile, error)
	CVNudgeClaimer
}

// RepoStaleLister adapts an InactiveRepo to the StaleLister interface
// expected by CVStaleNudgeHandler.
type RepoStaleLister struct {
	repo  InactiveRepo
	limit int
}

// NewRepoStaleLister wires the adapter.
func NewRepoStaleLister(repo InactiveRepo, limit int) *RepoStaleLister {
	if limit <= 0 {
		limit = 1000
	}
	return &RepoStaleLister{repo: repo, limit: limit}
}

// ListStale lists candidates whose CV is older than asOf and who were not
// nudged within CVNudgeGap of now. LastUploadAt is the profile's durable
// updated_at.
func (l *RepoStaleLister) ListStale(ctx context.Context, asOf, now time.Time) ([]StaleCandidate, error) {
	rows, err := l.repo.ListCVNudgeDue(ctx, asOf, now.Add(-CVNudgeGap), l.limit)
	if err != nil {
		return nil, err
	}
	out := make([]StaleCandidate, 0, len(rows))
	for _, r := range rows {
		out = append(out, StaleCandidate{
			CandidateID:  r.ID,
			LastUploadAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// ClaimCVNudge claims the candidate's nudge (see CVNudgeClaimer).
func (l *RepoStaleLister) ClaimCVNudge(ctx context.Context, candidateID string, at time.Time, gap time.Duration) (*time.Time, bool, error) {
	return l.repo.ClaimCVNudge(ctx, candidateID, at, gap)
}

// ReleaseCVNudge releases a claim whose nudge was not sent.
func (l *RepoStaleLister) ReleaseCVNudge(ctx context.Context, candidateID string, at time.Time, prev *time.Time) error {
	return l.repo.ReleaseCVNudge(ctx, candidateID, at, prev)
}
