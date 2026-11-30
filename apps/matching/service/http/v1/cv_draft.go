package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

// OnboardingDraftCAS is the compare-and-set write a draft store may offer
// (repository.CandidateRepository does).
type OnboardingDraftCAS interface {
	CompareAndSetOnboardingDraft(ctx context.Context, id string, prev, next []byte) (bool, error)
	// GetOnboardingDraftPrimary reads the draft from the primary, so the
	// compare-and-set compares against what is really stored.
	GetOnboardingDraftPrimary(ctx context.Context, id string) ([]byte, error)
	// EnsureOnboardingDraftRow creates the candidate row if it is missing,
	// leaving any draft alone.
	EnsureOnboardingDraftRow(ctx context.Context, id string) error
}

// CVDraftAdapter exposes the chat draft (onboarding envelope) to the CV
// upload business layer.
type CVDraftAdapter struct {
	Drafts OnboardingDraftStore
	Now    func() time.Time
}

var _ cvupload.DraftStore = CVDraftAdapter{}

// maxDraftMergeAttempts bounds compare-and-set retries against chat
// turns; draftMergeBackoff grows linearly between them.
const (
	maxDraftMergeAttempts = 5
	draftMergeBackoff     = 20 * time.Millisecond
)

// PlacementFields returns the draft's placement fields with the CV text.
func (a CVDraftAdapter) PlacementFields(ctx context.Context, candidateID, text string) (placement.Fields, error) {
	env, err := loadOnboardingEnvelope(ctx, a.Drafts, candidateID)
	if err != nil {
		return placement.Fields{ExtraInfo: text}, err
	}
	pf := toPlacementFields(fieldsFromEnvelope(env))
	pf.ExtraInfo = text
	return pf, nil
}

// MergeCV applies m to the draft. With a compare-and-set store the write
// only lands on the draft it was computed from, so a chat turn saved in
// between is re-read and kept.
func (a CVDraftAdapter) MergeCV(ctx context.Context, candidateID string, m cvupload.DraftMerge) error {
	cas, hasCAS := a.Drafts.(OnboardingDraftCAS)
	read := a.Drafts.GetOnboardingDraft
	if hasCAS {
		read = cas.GetOnboardingDraftPrimary
	}
	ensured := false
	for attempt := range maxDraftMergeAttempts {
		if attempt > 0 {
			// Brief backoff: a chat turn is mid-write.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * draftMergeBackoff):
			}
		}
		prev, err := read(ctx, candidateID)
		if err != nil {
			return fmt.Errorf("read draft: %w", err)
		}
		next, changed, err := a.merged(prev, m)
		if err != nil || !changed {
			return err
		}
		if !hasCAS {
			return a.Drafts.SetOnboardingDraft(ctx, candidateID, next)
		}
		ok, err := cas.CompareAndSetOnboardingDraft(ctx, candidateID, normalisedDraft(prev), next)
		if err != nil {
			return fmt.Errorf("write draft: %w", err)
		}
		if ok {
			return nil
		}
		// Lost the race (re-read and retry), or there is no row yet to
		// compare against: create the row without a draft, never by
		// writing one, so a first chat turn landing now is not wiped.
		if string(normalisedDraft(prev)) == "{}" && !ensured {
			if err := cas.EnsureOnboardingDraftRow(ctx, candidateID); err != nil {
				return fmt.Errorf("ensure draft row: %w", err)
			}
			ensured = true
		}
	}
	return errors.New("draft kept changing; CV merge skipped")
}

func normalisedDraft(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte("{}")
	}
	return raw
}

// merged returns the draft with m applied, and whether anything changed.
func (a CVDraftAdapter) merged(prevRaw []byte, m cvupload.DraftMerge) ([]byte, bool, error) {
	prior := onboardingEnvelope{Step: 1, Fields: json.RawMessage(`{}`)}
	if s := string(prevRaw); s != "" && s != "{}" {
		if err := json.Unmarshal(prevRaw, &prior); err != nil {
			prior = onboardingEnvelope{Step: 1, Fields: json.RawMessage(`{}`)}
		}
	}
	fields := fieldsFromEnvelope(prior)
	changed := false
	if m.SetText && fields.ExtraInfo != m.Text {
		fields.ExtraInfo = m.Text // full CV text for chat/matching, untruncated
		changed = true
	}
	if fields.TargetJobTitle == "" && m.TargetJobTitle != "" {
		fields.TargetJobTitle = m.TargetJobTitle
		changed = true
	}
	if fields.ExperienceLevel == "" && m.ExperienceLevel != "" {
		fields.ExperienceLevel = m.ExperienceLevel
		changed = true
	}
	if !changed {
		return nil, false, nil
	}
	fieldsJSON, err := json.Marshal(fields)
	if err != nil {
		return nil, false, err
	}
	step := max(prior.Step, 1)
	if len(missingFromStatus(assessFieldStatus(fields))) == 0 && step < 2 {
		step = 2
	}
	now := time.Now()
	if a.Now != nil {
		now = a.Now()
	}
	next, err := json.Marshal(onboardingEnvelope{
		Step: step, Fields: mergeRawFields(prior.Fields, fieldsJSON), Messages: prior.Messages, UpdatedAt: &now,
	})
	return next, true, err
}
