package applications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/xid"
)

const outcomeEvidenceCols = `evidence_id, evidence_key, candidate_id, application_id,
	outcome, verification, source_kind, source, provider, connection_id,
	external_event_id, mailbox_connection_id, mailbox_message_id, source_event_id,
	status, occurred_at, recorded_at, updated_at, version`

const outcomeMilestoneCols = `milestone_id, candidate_id, application_id, outcome,
	fused_verification, status, disputed, dispute_reason, counted, cancelled_at,
	first_occurred_at, latest_occurred_at, version, created_at, updated_at`

func scanOutcomeEvidence(row rowScanner) (*OutcomeEvidenceRecord, error) {
	var r OutcomeEvidenceRecord
	if err := row.Scan(&r.EvidenceID, &r.EvidenceKey, &r.CandidateID, &r.ApplicationID,
		&r.Outcome, &r.Verification, &r.SourceKind, &r.Source, &r.Provider, &r.ConnectionID,
		&r.ExternalEventID, &r.MailboxConnectionID, &r.MailboxMessageID, &r.SourceEventID,
		&r.Status, &r.OccurredAt, &r.RecordedAt, &r.UpdatedAt, &r.Version); err != nil {
		return nil, err
	}
	r.Verification = string(NormalizeOutcomeVerification(OutcomeVerification(r.Verification)))
	return &r, nil
}

func scanOutcomeMilestone(row rowScanner) (*OutcomeMilestoneRecord, error) {
	var r OutcomeMilestoneRecord
	var cancelled sql.NullTime
	if err := row.Scan(&r.MilestoneID, &r.CandidateID, &r.ApplicationID, &r.Outcome,
		&r.FusedVerification, &r.Status, &r.Disputed, &r.DisputeReason, &r.Counted, &cancelled,
		&r.FirstOccurredAt, &r.LatestOccurredAt, &r.Version, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	r.FusedVerification = string(NormalizeOutcomeVerification(OutcomeVerification(r.FusedVerification)))
	r.CancelledAt = nullTimePtr(cancelled)
	return &r, nil
}

// outcomeEvidenceSource is the deduplicated source identity for one evidence
// item. ATS items are keyed by provider, connection and external event id;
// email items by mailbox connection and message id; candidate reports and
// corrections by their stable ledger dedupe key.
type outcomeEvidenceSource struct {
	Key                 string
	Kind                string
	Provider            string
	ConnectionID        string
	ExternalEventID     string
	MailboxConnectionID string
	MailboxMessageID    string
	Verification        OutcomeVerification
}

func parseEmailSignalDedupe(dedupe string) (connectionID, messageID string, ok bool) {
	const prefix = "email_signal:"
	if !strings.HasPrefix(dedupe, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(dedupe, prefix)
	last := strings.LastIndex(rest, ":")
	if last <= 0 || last == len(rest)-1 {
		return "", "", false
	}
	suffix := rest[last+1:]
	if suffix != "detected" && suffix != "confirmed" {
		return "", "", false
	}
	base := rest[:last]
	first := strings.Index(base, ":")
	if first <= 0 || first == len(base)-1 {
		return "", "", false
	}
	return base[:first], base[first+1:], true
}

func buildOutcomeEvidenceSource(in OutcomeEventInput, dedupe string) outcomeEvidenceSource {
	ver := NormalizeOutcomeVerification(in.Verification)
	src := outcomeEvidenceSource{
		Verification:        ver,
		Provider:            strings.TrimSpace(in.Provider),
		ConnectionID:        strings.TrimSpace(in.ConnectionID),
		ExternalEventID:     strings.TrimSpace(in.ExternalEventID),
		MailboxConnectionID: strings.TrimSpace(in.MailboxConnectionID),
		MailboxMessageID:    strings.TrimSpace(in.MailboxMessageID),
	}
	isRetraction := strings.TrimSpace(in.RetractsEvidenceKey) != "" || strings.TrimSpace(in.RetractsEventID) != ""
	isCorrection := in.EventType == OutcomeEventCorrection && !isRetraction

	if src.MailboxConnectionID == "" || src.MailboxMessageID == "" {
		if conn, msg, ok := parseEmailSignalDedupe(dedupe); ok &&
			(ver == VerificationEmailDetected || ver == VerificationEmailConfirmed ||
				src.MailboxConnectionID != "" || src.MailboxMessageID != "") {
			if src.MailboxConnectionID == "" {
				src.MailboxConnectionID = conn
			}
			if src.MailboxMessageID == "" {
				src.MailboxMessageID = msg
			}
		}
	}

	if isCorrection {
		// A seeker report or correction is its own candidate_reported evidence
		// item and must never overwrite the mailbox/ATS item it corrects.
		src.Kind = EvidenceKindCandidate
		src.Key = "candidate:" + dedupe
		return src
	}
	if src.MailboxConnectionID != "" && src.MailboxMessageID != "" {
		src.Kind = EvidenceKindEmail
		if src.Provider == "" {
			src.Provider = "mailbox"
		}
		if src.ConnectionID == "" {
			src.ConnectionID = src.MailboxConnectionID
		}
		src.Key = "email:" + src.MailboxConnectionID + ":" + src.MailboxMessageID
		return src
	}
	if src.Provider != "" && src.ConnectionID != "" && src.ExternalEventID != "" {
		src.Kind = EvidenceKindATS
		src.Key = "ats:" + src.Provider + ":" + src.ConnectionID + ":" + src.ExternalEventID
		return src
	}
	if ver == VerificationATSReported || ver == VerificationCorroborated ||
		(in.Source == SourceStawiHire && (ver == VerificationATSReported || ver == VerificationCorroborated || in.EventType == OutcomeEventEmployer)) {
		src.Kind = EvidenceKindATS
		if src.Provider == "" {
			if in.Source == SourceStawiHire {
				src.Provider = "stawi_hire"
			} else {
				src.Provider = strings.TrimSpace(string(in.Source))
			}
			if src.Provider == "" {
				src.Provider = "unknown"
			}
		}
		if src.ConnectionID == "" {
			src.ConnectionID = "default"
		}
		if src.ExternalEventID == "" {
			src.ExternalEventID = dedupe
		}
		src.Key = "ats:" + src.Provider + ":" + src.ConnectionID + ":" + src.ExternalEventID
		return src
	}
	if ver == VerificationEmailDetected || ver == VerificationEmailConfirmed {
		src.Kind = EvidenceKindEmail
		if src.Provider == "" {
			src.Provider = "mailbox"
		}
		if src.MailboxConnectionID == "" {
			src.MailboxConnectionID = "default"
		}
		if src.MailboxMessageID == "" {
			src.MailboxMessageID = dedupe
		}
		if src.ConnectionID == "" {
			src.ConnectionID = src.MailboxConnectionID
		}
		src.Key = "email:" + src.MailboxConnectionID + ":" + src.MailboxMessageID
		return src
	}
	src.Kind = EvidenceKindCandidate
	src.Key = "candidate:" + dedupe
	return src
}

func evidenceTupleAfter(occurred, recorded time.Time, otherOccurred, otherRecorded time.Time) bool {
	if occurred.After(otherOccurred) {
		return true
	}
	if occurred.Before(otherOccurred) {
		return false
	}
	return !recorded.Before(otherRecorded)
}

// fuseOutcomeVerification applies the evidence ladder per milestone:
// independent ATS and email agreement becomes corroborated; two events from
// one family never do; otherwise the strongest active level wins. A weaker
// item can never lower a stronger one because fusion takes the maximum over
// active items. Removing evidence (retraction/cancellation/correction) is
// what recomputes a lower level.
func fuseOutcomeVerification(items []OutcomeEvidenceRecord) OutcomeVerification {
	if len(items) == 0 {
		return ""
	}
	best := OutcomeVerification("")
	hasATS := false
	hasEmail := false
	for i := range items {
		if items[i].Status != EvidenceStatusActive {
			continue
		}
		level := NormalizeOutcomeVerification(OutcomeVerification(items[i].Verification))
		if level == VerificationCorroborated {
			return VerificationCorroborated
		}
		if EvidencePriority(level) > EvidencePriority(best) {
			best = level
		}
		switch level {
		case VerificationATSReported:
			hasATS = true
		case VerificationEmailDetected, VerificationEmailConfirmed:
			hasEmail = true
		}
	}
	if hasATS && hasEmail {
		return VerificationCorroborated
	}
	return best
}

func upsertOutcomeEvidenceTx(ctx context.Context, tx *sql.Tx, in OutcomeEventInput, dedupe, eventID string, now time.Time) (oldOutcome string, retry bool, err error) {
	src := buildOutcomeEvidenceSource(in, dedupe)
	var existing *OutcomeEvidenceRecord
	row := tx.QueryRowContext(ctx, `SELECT `+outcomeEvidenceCols+`
FROM application_outcome_evidence WHERE evidence_key = $1`, src.Key)
	cur, scanErr := scanOutcomeEvidence(row)
	if scanErr == nil {
		existing = cur
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return "", false, fmt.Errorf("applications: read outcome evidence: %w", scanErr)
	}

	if existing == nil {
		evidenceID := xid.New().String()
		res, execErr := tx.ExecContext(ctx, `
INSERT INTO application_outcome_evidence
  (evidence_id, evidence_key, candidate_id, application_id, outcome, verification,
   source_kind, source, provider, connection_id, external_event_id,
   mailbox_connection_id, mailbox_message_id, source_event_id, status,
   occurred_at, recorded_at, updated_at, version)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,0)
ON CONFLICT (evidence_key) DO NOTHING`,
			evidenceID, src.Key, in.CandidateID, in.ApplicationID, string(in.Outcome),
			string(src.Verification), src.Kind, string(in.Source), src.Provider, src.ConnectionID,
			src.ExternalEventID, src.MailboxConnectionID, src.MailboxMessageID, eventID,
			EvidenceStatusActive, in.OccurredAt, now, now)
		if execErr != nil {
			return "", false, fmt.Errorf("applications: insert outcome evidence: %w", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return "", false, fmt.Errorf("applications: insert outcome evidence rows: %w", rowsErr)
		}
		if affected == 0 {
			return "", true, nil
		}
		return "", false, nil
	}
	if existing.CandidateID != in.CandidateID || existing.ApplicationID != in.ApplicationID {
		return "", false, fmt.Errorf("%w: evidence key belongs to another application", ErrInvalidStageUpdate)
	}

	oldOutcome = existing.Outcome
	next := *existing
	if EvidencePriority(src.Verification) > EvidencePriority(OutcomeVerification(existing.Verification)) {
		next.Verification = string(src.Verification)
	}
	if next.Outcome == "" {
		next.Outcome = string(in.Outcome)
	}
	if next.SourceKind == "" {
		next.SourceKind = src.Kind
	}
	if next.Source == "" {
		next.Source = string(in.Source)
	}
	if src.Provider != "" {
		next.Provider = src.Provider
	}
	if src.ConnectionID != "" {
		next.ConnectionID = src.ConnectionID
	}
	if src.ExternalEventID != "" {
		next.ExternalEventID = src.ExternalEventID
	}
	if src.MailboxConnectionID != "" {
		next.MailboxConnectionID = src.MailboxConnectionID
	}
	if src.MailboxMessageID != "" {
		next.MailboxMessageID = src.MailboxMessageID
	}
	occurredAdvanced := in.OccurredAt.After(existing.OccurredAt)
	if occurredAdvanced {
		next.OccurredAt = in.OccurredAt
	}
	// A confirmation upgrade or a newer event advances the source item. A
	// weaker replay for the same mailbox item or ATS event never lowers the
	// stored evidence level or rewrites its recency.
	verificationChanged := next.Verification != existing.Verification
	if !verificationChanged && !occurredAdvanced {
		return oldOutcome, false, nil
	}
	next.RecordedAt = now
	next.UpdatedAt = now
	next.SourceEventID = eventID
	next.Version = existing.Version + 1
	res, execErr := tx.ExecContext(ctx, `
UPDATE application_outcome_evidence
   SET outcome = $2, verification = $3, source_kind = $4, source = $5,
       provider = $6, connection_id = $7, external_event_id = $8,
       mailbox_connection_id = $9, mailbox_message_id = $10, source_event_id = $11,
       status = $12, occurred_at = $13, recorded_at = $14, updated_at = $15,
       version = $16
 WHERE evidence_id = $1 AND version = $17`,
		next.EvidenceID, next.Outcome, next.Verification, next.SourceKind, next.Source,
		next.Provider, next.ConnectionID, next.ExternalEventID, next.MailboxConnectionID,
		next.MailboxMessageID, next.SourceEventID, next.Status, next.OccurredAt,
		next.RecordedAt, next.UpdatedAt, next.Version, existing.Version)
	if execErr != nil {
		return "", false, fmt.Errorf("applications: update outcome evidence: %w", execErr)
	}
	affected, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return "", false, fmt.Errorf("applications: update outcome evidence rows: %w", rowsErr)
	}
	if affected == 0 {
		return "", true, nil
	}
	return oldOutcome, false, nil
}

func findOutcomeEvidenceForRetractionTx(ctx context.Context, tx *sql.Tx, in OutcomeEventInput) (*OutcomeEvidenceRecord, error) {
	key := strings.TrimSpace(in.RetractsEvidenceKey)
	eventRef := strings.TrimSpace(in.RetractsEventID)
	if key == "" && eventRef == "" {
		return nil, nil
	}
	var row *sql.Row
	if key != "" {
		row = tx.QueryRowContext(ctx, `SELECT `+outcomeEvidenceCols+`
FROM application_outcome_evidence
WHERE evidence_key = $1 AND candidate_id = $2 AND application_id = $3
ORDER BY version DESC LIMIT 1`, key, in.CandidateID, in.ApplicationID)
	} else {
		row = tx.QueryRowContext(ctx, `SELECT `+outcomeEvidenceCols+`
FROM application_outcome_evidence
WHERE candidate_id = $1 AND application_id = $2
  AND status = 'active'
  AND (external_event_id = $3 OR mailbox_message_id = $3 OR source_event_id = $3 OR evidence_id = $3)
ORDER BY occurred_at DESC, recorded_at DESC LIMIT 1`, in.CandidateID, in.ApplicationID, eventRef)
	}
	ev, err := scanOutcomeEvidence(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("applications: find retracted evidence: %w", err)
	}
	return ev, nil
}

func retractOutcomeEvidenceTx(ctx context.Context, tx *sql.Tx, ev *OutcomeEvidenceRecord, now time.Time) (retry bool, err error) {
	res, execErr := tx.ExecContext(ctx, `
UPDATE application_outcome_evidence
   SET status = $2, updated_at = $3, version = version + 1
 WHERE evidence_id = $1 AND version = $4 AND status = 'active'`,
		ev.EvidenceID, EvidenceStatusRetracted, now, ev.Version)
	if execErr != nil {
		return false, fmt.Errorf("applications: retract outcome evidence: %w", execErr)
	}
	affected, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false, fmt.Errorf("applications: retract outcome evidence rows: %w", rowsErr)
	}
	if affected == 0 {
		return true, nil
	}
	return false, nil
}

type interviewCancellation struct {
	OccurredAt time.Time
	RecordedAt time.Time
}

func latestInterviewCancellationTx(ctx context.Context, tx *sql.Tx, candidateID, applicationID string) (*interviewCancellation, error) {
	var c interviewCancellation
	err := tx.QueryRowContext(ctx, `
SELECT occurred_at, recorded_at
FROM application_outcome_events
WHERE candidate_id = $1 AND application_id = $2
  AND (outcome = $3 OR event_type = $4)
ORDER BY occurred_at DESC, recorded_at DESC, event_id DESC
LIMIT 1`, candidateID, applicationID, string(OutcomeInterviewCancelled), string(OutcomeEventInterviewCancelled)).
		Scan(&c.OccurredAt, &c.RecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("applications: read interview cancellation: %w", err)
	}
	return &c, nil
}

func activeEvidenceForMilestoneTx(ctx context.Context, tx *sql.Tx, candidateID, applicationID, outcome string) ([]OutcomeEvidenceRecord, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+outcomeEvidenceCols+`
FROM application_outcome_evidence
WHERE candidate_id = $1 AND application_id = $2 AND outcome = $3 AND status = 'active'
ORDER BY occurred_at ASC, recorded_at ASC, evidence_id ASC`, candidateID, applicationID, outcome)
	if err != nil {
		return nil, fmt.Errorf("applications: list milestone evidence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeEvidenceRecord
	for rows.Next() {
		ev, scanErr := scanOutcomeEvidence(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan milestone evidence: %w", scanErr)
		}
		out = append(out, *ev)
	}
	return out, rows.Err()
}

func getOutcomeMilestoneTx(ctx context.Context, tx *sql.Tx, applicationID, outcome string) (*OutcomeMilestoneRecord, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+outcomeMilestoneCols+`
FROM application_outcome_milestones
WHERE application_id = $1 AND outcome = $2`, applicationID, outcome)
	m, err := scanOutcomeMilestone(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("applications: read outcome milestone: %w", err)
	}
	return m, nil
}

func recomputeOutcomeMilestoneTx(ctx context.Context, tx *sql.Tx, candidateID, applicationID, outcome string, now time.Time) (retry bool, err error) {
	active, err := activeEvidenceForMilestoneTx(ctx, tx, candidateID, applicationID, outcome)
	if err != nil {
		return false, err
	}
	fused := fuseOutcomeVerification(active)
	if fused == "" {
		fused = VerificationCandidateReported
	}
	first := now
	latest := now
	if len(active) > 0 {
		first = active[0].OccurredAt
		latest = active[0].OccurredAt
		for i := range active {
			if active[i].OccurredAt.Before(first) {
				first = active[i].OccurredAt
			}
			if active[i].OccurredAt.After(latest) {
				latest = active[i].OccurredAt
			}
		}
	}
	status := MilestoneStatusActive
	counted := true
	var cancelledAt *time.Time
	if len(active) == 0 {
		status = MilestoneStatusRetracted
		counted = false
	}
	if outcome == string(OutcomeInterview) {
		cancel, cErr := latestInterviewCancellationTx(ctx, tx, candidateID, applicationID)
		if cErr != nil {
			return false, cErr
		}
		if cancel != nil {
			rescheduled := false
			if len(active) > 0 {
				latestEv := active[len(active)-1]
				rescheduled = evidenceTupleAfter(latestEv.OccurredAt, latestEv.RecordedAt, cancel.OccurredAt, cancel.RecordedAt)
			}
			if !rescheduled {
				status = MilestoneStatusCancelled
				counted = false
				at := cancel.OccurredAt
				cancelledAt = &at
			}
		}
	}

	existing, err := getOutcomeMilestoneTx(ctx, tx, applicationID, outcome)
	if err != nil {
		return false, err
	}
	if existing == nil {
		id := xid.New().String()
		res, execErr := tx.ExecContext(ctx, `
INSERT INTO application_outcome_milestones
  (milestone_id, candidate_id, application_id, outcome, fused_verification, status,
   disputed, dispute_reason, counted, cancelled_at, first_occurred_at,
   latest_occurred_at, version, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,false,'',$7,$8,$9,$10,0,$11,$12)
ON CONFLICT (application_id, outcome) DO NOTHING`,
			id, candidateID, applicationID, outcome, string(fused), status, counted,
			nullableTime(cancelledAt), first, latest, now, now)
		if execErr != nil {
			return false, fmt.Errorf("applications: insert outcome milestone: %w", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return false, fmt.Errorf("applications: insert outcome milestone rows: %w", rowsErr)
		}
		if affected == 0 {
			return true, nil
		}
		return false, nil
	}
	nextFirst := first
	if existing.FirstOccurredAt.Before(nextFirst) && !existing.FirstOccurredAt.IsZero() {
		nextFirst = existing.FirstOccurredAt
	}
	res, execErr := tx.ExecContext(ctx, `
UPDATE application_outcome_milestones
   SET fused_verification = $2, status = $3, counted = $4, cancelled_at = $5,
       first_occurred_at = $6, latest_occurred_at = $7, version = version + 1,
       updated_at = $8
 WHERE milestone_id = $1 AND version = $9`,
		existing.MilestoneID, string(fused), status, counted, nullableTime(cancelledAt),
		nextFirst, latest, now, existing.Version)
	if execErr != nil {
		return false, fmt.Errorf("applications: update outcome milestone: %w", execErr)
	}
	affected, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false, fmt.Errorf("applications: update outcome milestone rows: %w", rowsErr)
	}
	if affected == 0 {
		return true, nil
	}
	return false, nil
}

type outcomeConflictState struct {
	Disputed   bool
	Reason     string
	ATSOutcome string
}

func applyOutcomeConflictsTx(ctx context.Context, tx *sql.Tx, candidateID, applicationID string, now time.Time) (outcomeConflictState, bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+outcomeEvidenceCols+`
FROM application_outcome_evidence
WHERE candidate_id = $1 AND application_id = $2 AND status = 'active'
ORDER BY occurred_at DESC, recorded_at DESC, evidence_id DESC`, candidateID, applicationID)
	if err != nil {
		return outcomeConflictState{}, false, fmt.Errorf("applications: list evidence for conflicts: %w", err)
	}
	var latestATS, latestEmail *OutcomeEvidenceRecord
	for rows.Next() {
		ev, scanErr := scanOutcomeEvidence(rows)
		if scanErr != nil {
			_ = rows.Close()
			return outcomeConflictState{}, false, fmt.Errorf("applications: scan conflict evidence: %w", scanErr)
		}
		level := NormalizeOutcomeVerification(OutcomeVerification(ev.Verification))
		switch level {
		case VerificationATSReported, VerificationCorroborated:
			if latestATS == nil {
				copyEv := *ev
				latestATS = &copyEv
			}
		case VerificationEmailDetected, VerificationEmailConfirmed:
			if latestEmail == nil {
				copyEv := *ev
				latestEmail = &copyEv
			}
		}
	}
	if err := rows.Close(); err != nil {
		return outcomeConflictState{}, false, err
	}
	if err := rows.Err(); err != nil {
		return outcomeConflictState{}, false, err
	}

	reasons := map[string]string{}
	state := outcomeConflictState{}
	if latestATS != nil && latestEmail != nil &&
		latestATS.Outcome != "" && latestEmail.Outcome != "" &&
		latestATS.Outcome != latestEmail.Outcome &&
		latestATS.OccurredAt.Equal(latestEmail.OccurredAt) {
		reasons[latestATS.Outcome] = ConflictReasonEmailATSDisagreement
		reasons[latestEmail.Outcome] = ConflictReasonEmailATSDisagreement
		state.Disputed = true
		state.Reason = ConflictReasonEmailATSDisagreement
		state.ATSOutcome = latestATS.Outcome
	}

	milestones, err := loadOutcomeMilestonesTx(ctx, tx, candidateID, applicationID)
	if err != nil {
		return outcomeConflictState{}, false, err
	}
	for i := range milestones {
		m := milestones[i]
		reason := reasons[m.Outcome]
		disputed := reason != ""
		if m.Disputed == disputed && m.DisputeReason == reason {
			continue
		}
		res, execErr := tx.ExecContext(ctx, `
UPDATE application_outcome_milestones
   SET disputed = $2, dispute_reason = $3, version = version + 1, updated_at = $4
 WHERE milestone_id = $1 AND version = $5`,
			m.MilestoneID, disputed, reason, now, m.Version)
		if execErr != nil {
			return outcomeConflictState{}, false, fmt.Errorf("applications: update milestone dispute: %w", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return outcomeConflictState{}, false, fmt.Errorf("applications: update milestone dispute rows: %w", rowsErr)
		}
		if affected == 0 {
			return outcomeConflictState{}, true, nil
		}
	}
	return state, false, nil
}

func loadOutcomeMilestonesTx(ctx context.Context, tx *sql.Tx, candidateID, applicationID string) ([]OutcomeMilestoneRecord, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+outcomeMilestoneCols+`
FROM application_outcome_milestones
WHERE candidate_id = $1 AND application_id = $2
ORDER BY first_occurred_at ASC, outcome ASC`, candidateID, applicationID)
	if err != nil {
		return nil, fmt.Errorf("applications: list milestones: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeMilestoneRecord
	for rows.Next() {
		m, scanErr := scanOutcomeMilestone(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan milestone: %w", scanErr)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// ListMilestonesByApplication returns the candidate's own milestone rows for
// one application. Another candidate's application returns an empty list.
func (s *OutcomeStore) ListMilestonesByApplication(ctx context.Context, candidateID, applicationID string) ([]OutcomeMilestoneRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+outcomeMilestoneCols+`
FROM application_outcome_milestones
WHERE candidate_id = $1 AND application_id = $2
ORDER BY first_occurred_at ASC, outcome ASC`, candidateID, applicationID)
	if err != nil {
		return nil, fmt.Errorf("applications: list candidate milestones: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeMilestoneRecord
	for rows.Next() {
		m, scanErr := scanOutcomeMilestone(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan candidate milestone: %w", scanErr)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// ListEvidenceByApplication returns the candidate's own evidence rows for one
// application, active and retracted history included. Another candidate's
// application returns an empty list.
func (s *OutcomeStore) ListEvidenceByApplication(ctx context.Context, candidateID, applicationID string) ([]OutcomeEvidenceRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+outcomeEvidenceCols+`
FROM application_outcome_evidence
WHERE candidate_id = $1 AND application_id = $2
ORDER BY occurred_at ASC, recorded_at ASC, evidence_id ASC`, candidateID, applicationID)
	if err != nil {
		return nil, fmt.Errorf("applications: list candidate evidence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeEvidenceRecord
	for rows.Next() {
		ev, scanErr := scanOutcomeEvidence(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan candidate evidence: %w", scanErr)
		}
		out = append(out, *ev)
	}
	return out, rows.Err()
}
