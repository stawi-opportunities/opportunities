package emailinsight

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

// signalOutcomeFor maps a linked email signal to a ledger outcome and event
// type. Interviews, offers, rejections and interview cancellations are ledger
// events; acknowledgements, screening and recruiter replies do not invent an
// outcome. An explicit candidate stage override on confirmation is honoured.
func signalOutcomeFor(sig *Signal, stageOverride string) (applications.Outcome, applications.OutcomeEventType, bool) {
	if sig == nil {
		return "", "", false
	}
	if raw := strings.TrimSpace(stageOverride); raw != "" {
		return outcomeForStage(raw)
	}
	switch sig.SignalKind {
	case KindInterviewInvite, KindInterviewChange:
		return applications.OutcomeInterview, applications.OutcomeEventInterview, true
	case KindInterviewCancel:
		return applications.OutcomeInterviewCancelled, applications.OutcomeEventInterviewCancelled, true
	case KindOffer:
		return applications.OutcomeOffer, applications.OutcomeEventOffer, true
	case KindRejection:
		return applications.OutcomeNotSelected, applications.OutcomeEventOutcome, true
	default:
		return "", "", false
	}
}

func outcomeForStage(raw string) (applications.Outcome, applications.OutcomeEventType, bool) {
	stage := normalizeStage(raw)
	if stage == "" {
		return "", "", false
	}
	canonical, ok := applications.CanonicalSeekerStage(stage)
	if !ok {
		return "", "", false
	}
	outcome := applications.Outcome(canonical)
	if !outcome.Valid() {
		return "", "", false
	}
	switch outcome {
	case applications.OutcomeInterview:
		return outcome, applications.OutcomeEventInterview, true
	case applications.OutcomeOffer:
		return outcome, applications.OutcomeEventOffer, true
	case applications.OutcomeApplied:
		return outcome, applications.OutcomeEventApplied, true
	default:
		if outcome.Terminal() {
			return outcome, applications.OutcomeEventOutcome, true
		}
		return outcome, applications.OutcomeEventStageChanged, true
	}
}

func signalDedupeBase(sig *Signal) string {
	base := strings.TrimSpace(sig.ID)
	if conn, msg := strings.TrimSpace(sig.ConnectionID), strings.TrimSpace(sig.MailboxMessageID); conn != "" && msg != "" {
		base = conn + ":" + msg
	}
	return base
}

// emailSignalDedupeKey is stable per signal and evidence level, so worker and
// confirmation retries record each step once while a confirmation can still
// upgrade a detected signal to email_confirmed.
func emailSignalDedupeKey(sig *Signal, verification applications.OutcomeVerification) string {
	suffix := "detected"
	if applications.NormalizeOutcomeVerification(verification) == applications.VerificationEmailConfirmed {
		suffix = "confirmed"
	}
	return "email_signal:" + signalDedupeBase(sig) + ":" + suffix
}

// emailSignalCorrectionDedupeKey is stable per signal and corrected stage, so
// a repeated or replayed correction records one ledger event.
func emailSignalCorrectionDedupeKey(sig *Signal, stage applications.SeekerStage) string {
	return "email_signal:" + signalDedupeBase(sig) + ":corrected:" + string(stage)
}

// recordSignalOutcome writes one derived email evidence event. It records only
// the signal kind, confidence and ids, never a raw mailbox body or sender
// address. The ledger's dedupe key makes retries idempotent.
func recordSignalOutcome(ctx context.Context, outcomes *applications.OutcomeStore, sig *Signal, app *CandidateApplication, stageOverride string, verification applications.OutcomeVerification, fallback time.Time) error {
	if outcomes == nil || sig == nil || app == nil {
		return nil
	}
	if strings.TrimSpace(sig.ApplicationID) == "" || sig.ApplicationID != app.ApplicationID {
		return nil
	}
	outcome, eventType, ok := signalOutcomeFor(sig, stageOverride)
	if !ok {
		return nil
	}
	src := applications.Source(app.Source)
	if !src.Valid() {
		src = applications.SourceExternal
	}
	occurred := sig.ReceivedAt
	if occurred.IsZero() {
		occurred = fallback
	}
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	var appliedAt *time.Time
	if !app.AppliedAt.IsZero() {
		at := app.AppliedAt.UTC()
		appliedAt = &at
	}
	actor := applications.ActorSystem
	if verification == applications.VerificationEmailConfirmed && sig.ConfirmationSource == ConfirmationCandidate {
		actor = applications.ActorUser
	}
	_, err := outcomes.Record(ctx, applications.OutcomeEventInput{
		CandidateID:         sig.CandidateID,
		ApplicationID:       sig.ApplicationID,
		EventType:           eventType,
		Outcome:             outcome,
		Verification:        verification,
		Source:              src,
		Channel:             app.Channel,
		JobSource:           app.JobSource,
		Actor:               actor,
		OccurredAt:          occurred,
		AppliedAt:           appliedAt,
		DedupeKey:           emailSignalDedupeKey(sig, verification),
		MailboxConnectionID: sig.ConnectionID,
		MailboxMessageID:    sig.MailboxMessageID,
		Data: map[string]any{
			"kind":           sig.SignalKind,
			"confidence":     sig.Confidence,
			"signal_id":      sig.ID,
			"application_id": sig.ApplicationID,
		},
	})
	if err != nil {
		return fmt.Errorf("emailinsight: record signal outcome: %w", err)
	}
	return nil
}

// recordSignalCorrection writes the seeker's correction as a ledger correction
// event at candidate_reported level: the email signal did not prove the
// corrected outcome, so it must not claim email evidence. It stores only
// derived metadata, never mailbox content, sender addresses or tokens.
func recordSignalCorrection(ctx context.Context, outcomes *applications.OutcomeStore, sig *Signal, app *CandidateApplication, stage applications.SeekerStage, fallback time.Time) error {
	if outcomes == nil || sig == nil || app == nil {
		return nil
	}
	if strings.TrimSpace(sig.ApplicationID) == "" || sig.ApplicationID != app.ApplicationID {
		return nil
	}
	canonical, ok := applications.CanonicalSeekerStage(string(stage))
	if !ok {
		return fmt.Errorf("%w: unknown application stage %q", ErrInvalid, stage)
	}
	outcome := applications.Outcome(canonical)
	if !outcome.Valid() {
		return fmt.Errorf("%w: unknown application stage %q", ErrInvalid, stage)
	}
	src := applications.Source(app.Source)
	if !src.Valid() {
		src = applications.SourceExternal
	}
	occurred := sig.ReceivedAt
	if occurred.IsZero() {
		occurred = fallback
	}
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	var appliedAt *time.Time
	if !app.AppliedAt.IsZero() {
		at := app.AppliedAt.UTC()
		appliedAt = &at
	}
	_, err := outcomes.Record(ctx, applications.OutcomeEventInput{
		CandidateID:         sig.CandidateID,
		ApplicationID:       sig.ApplicationID,
		EventType:           applications.OutcomeEventCorrection,
		Outcome:             outcome,
		Verification:        applications.VerificationCandidateReported,
		Source:              src,
		Channel:             app.Channel,
		JobSource:           app.JobSource,
		Actor:               applications.ActorUser,
		OccurredAt:          occurred,
		AppliedAt:           appliedAt,
		DedupeKey:           emailSignalCorrectionDedupeKey(sig, canonical),
		MailboxConnectionID: sig.ConnectionID,
		MailboxMessageID:    sig.MailboxMessageID,
		Data: map[string]any{
			"kind":            sig.SignalKind,
			"confidence":      sig.Confidence,
			"signal_id":       sig.ID,
			"application_id":  sig.ApplicationID,
			"corrected_stage": string(canonical),
		},
	})
	if err != nil {
		return fmt.Errorf("emailinsight: record signal correction: %w", err)
	}
	return nil
}
