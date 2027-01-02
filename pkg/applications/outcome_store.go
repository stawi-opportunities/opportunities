package applications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/xid"
)

// OutcomeEventInput is one outcome transition or milestone to record. The
// recorder computes the state projection and deduplicates retries.
type OutcomeEventInput struct {
	CandidateID   string
	ApplicationID string
	EventType     OutcomeEventType
	Outcome       Outcome
	Verification  OutcomeVerification
	Source        Source
	Channel       string
	JobSource     string
	Actor         Actor
	OccurredAt    time.Time
	// AppliedAt is the application's applied timestamp when known (useful
	// when a first observed platform milestone is already past applied).
	AppliedAt *time.Time
	// DedupeKey makes an event idempotent. Callers with a stable source
	// event (interview id, job closure) should supply one; otherwise a
	// deterministic key is derived from the transition.
	DedupeKey string
	Data      map[string]any
	// Source identity for evidence fusion. ATS callers set Provider,
	// ConnectionID and ExternalEventID; mailbox callers set
	// MailboxConnectionID and MailboxMessageID. When omitted the recorder
	// derives a stable key from DedupeKey so existing call sites stay valid.
	Provider            string
	ConnectionID        string
	ExternalEventID     string
	MailboxConnectionID string
	MailboxMessageID    string
	// Revision orders out-of-order ATS events for current-stage changes.
	Revision int64
	// RetractsEvidenceKey or RetractsEventID names the active evidence item
	// an employer/ATS retraction corrects. The event itself is appended as a
	// correction and the milestone level is recomputed from remaining active
	// evidence.
	RetractsEvidenceKey string
	RetractsEventID     string
}

// OutcomeState is the current projection of one application's outcome.
type OutcomeState struct {
	ApplicationID    string
	CandidateID      string
	Source           string
	Channel          string
	JobSource        string
	CurrentOutcome   Outcome
	Verification     OutcomeVerification
	AppliedAt        *time.Time
	FirstResponseAt  *time.Time
	FirstInterviewAt *time.Time
	FirstOfferAt     *time.Time
	TerminalOutcome  Outcome
	TerminalAt       *time.Time
	JobClosedAt      *time.Time
	LastEventID      string
	LastEventAt      time.Time
	LastRevision     int64
	Disputed         bool
	ConflictReason   string
	Provisional      bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// OutcomeRecordResult reports what Record changed.
type OutcomeRecordResult struct {
	State    OutcomeState
	Recorded bool
}

// OutcomeStore owns the durable outcome event ledger and its per-application
// state projection.
type OutcomeStore struct{ db *sql.DB }

// NewOutcomeStore wraps a database handle.
func NewOutcomeStore(db *sql.DB) *OutcomeStore { return &OutcomeStore{db: db} }

const outcomeStateCols = `application_id, candidate_id, source, channel, job_source,
 current_outcome, verification, applied_at, first_response_at, first_interview_at,
 first_offer_at, terminal_outcome, terminal_at, job_closed_at, last_event_id,
 last_event_at, last_revision, disputed, conflict_reason, provisional,
 created_at, updated_at`

func scanOutcomeState(row interface{ Scan(...any) error }) (*OutcomeState, error) {
	var (
		s                                                 OutcomeState
		applied, resp, interview, offer, terminal, closed sql.NullTime
	)
	if err := row.Scan(&s.ApplicationID, &s.CandidateID, &s.Source, &s.Channel, &s.JobSource,
		&s.CurrentOutcome, &s.Verification, &applied, &resp, &interview, &offer,
		&s.TerminalOutcome, &terminal, &closed, &s.LastEventID, &s.LastEventAt,
		&s.LastRevision, &s.Disputed, &s.ConflictReason, &s.Provisional,
		&s.CreatedAt, &s.UpdatedAt); err != nil {
		return nil, err
	}
	s.Verification = NormalizeOutcomeVerification(s.Verification)
	s.AppliedAt = nullTimePtr(applied)
	s.FirstResponseAt = nullTimePtr(resp)
	s.FirstInterviewAt = nullTimePtr(interview)
	s.FirstOfferAt = nullTimePtr(offer)
	s.TerminalAt = nullTimePtr(terminal)
	s.JobClosedAt = nullTimePtr(closed)
	return &s, nil
}

func nullTimePtr(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}

// GetState returns the current outcome projection for one application.
func (s *OutcomeStore) GetState(ctx context.Context, applicationID string) (*OutcomeState, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+outcomeStateCols+`
FROM application_outcome_states WHERE application_id = $1`, applicationID)
	st, err := scanOutcomeState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get outcome state: %w", err)
	}
	return st, nil
}

// GetStateForCandidate returns the current outcome projection for one
// application only when it belongs to candidateID. A missing row and a row
// owned by another candidate both return ErrNotFound, so candidate-facing
// reads cannot leak another seeker's evidence.
func (s *OutcomeStore) GetStateForCandidate(ctx context.Context, candidateID, applicationID string) (*OutcomeState, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+outcomeStateCols+`
FROM application_outcome_states WHERE candidate_id = $1 AND application_id = $2`,
		candidateID, applicationID)
	st, err := scanOutcomeState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get candidate outcome state: %w", err)
	}
	return st, nil
}

// ListStatesByCandidate returns the candidate's outcome projections keyed by
// application id. Only rows owned by candidateID are read.
func (s *OutcomeStore) ListStatesByCandidate(ctx context.Context, candidateID string) (map[string]OutcomeState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+outcomeStateCols+`
FROM application_outcome_states WHERE candidate_id = $1`, candidateID)
	if err != nil {
		return nil, fmt.Errorf("applications: list candidate outcome states: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]OutcomeState)
	for rows.Next() {
		st, scanErr := scanOutcomeState(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan candidate outcome state: %w", scanErr)
		}
		out[st.ApplicationID] = *st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("applications: iterate candidate outcome states: %w", err)
	}
	return out, nil
}

const outcomeRecordMaxAttempts = 16

// Record appends one idempotent outcome event and updates the application's
// state projection. It is safe to retry: a duplicate event or a stage write
// that does not change the outcome records nothing and returns Recorded false.
//
// Concurrency uses optimistic compare-and-set on the state row's last_event_id
// instead of advisory or row locks. The event ledger's unique dedupe_key keeps
// replays idempotent; if another writer changes the state between our read and
// write, the conditional write matches no row, the transaction rolls back, and
// the event is re-evaluated against the newer state.
func (s *OutcomeStore) Record(ctx context.Context, in OutcomeEventInput) (OutcomeRecordResult, error) {
	if strings.TrimSpace(in.CandidateID) == "" || strings.TrimSpace(in.ApplicationID) == "" {
		return OutcomeRecordResult{}, fmt.Errorf("%w: candidate_id and application_id required", ErrInvalidStageUpdate)
	}
	now := time.Now().UTC()
	if in.OccurredAt.IsZero() {
		in.OccurredAt = now
	} else {
		in.OccurredAt = in.OccurredAt.UTC()
	}
	applyOutcomeRetractionHints(&in)
	if in.Outcome == OutcomeInterviewCancelled {
		in.EventType = OutcomeEventInterviewCancelled
	}
	if in.EventType == OutcomeEventInterviewCancelled && in.Outcome == "" {
		in.Outcome = OutcomeInterviewCancelled
	}
	if in.EventType == "" {
		in.EventType = OutcomeEventStageChanged
	}
	if in.Outcome == OutcomeJobClosed {
		in.EventType = OutcomeEventJobClosed
	}
	if in.Outcome != "" && !in.Outcome.Valid() {
		return OutcomeRecordResult{}, fmt.Errorf("%w: unknown outcome %q", ErrInvalidStageUpdate, in.Outcome)
	}
	if in.Verification == "" {
		if in.Source == SourceStawiHire {
			in.Verification = VerificationATSReported
		} else {
			in.Verification = VerificationCandidateReported
		}
	}
	in.Verification = NormalizeOutcomeVerification(in.Verification)
	if in.Actor == "" {
		in.Actor = ActorSystem
	}
	if in.Data == nil {
		in.Data = map[string]any{}
	}
	if err := validateOutcomeEvent(in); err != nil {
		return OutcomeRecordResult{}, err
	}

	for attempt := 0; attempt < outcomeRecordMaxAttempts; attempt++ {
		res, retry, err := s.recordOutcomeAttempt(ctx, in, now)
		if err != nil {
			return OutcomeRecordResult{}, err
		}
		if !retry {
			return res, nil
		}
	}
	return OutcomeRecordResult{}, fmt.Errorf("applications: outcome record contention after %d attempts", outcomeRecordMaxAttempts)
}

func applyOutcomeRetractionHints(in *OutcomeEventInput) {
	if in.Data != nil {
		for _, key := range []string{"retracts_evidence_key", "retract_evidence_key"} {
			if in.RetractsEvidenceKey == "" {
				if v, ok := in.Data[key].(string); ok {
					in.RetractsEvidenceKey = strings.TrimSpace(v)
				}
			}
		}
		for _, key := range []string{"retracts_event_id", "retract_event_id"} {
			if in.RetractsEventID == "" {
				if v, ok := in.Data[key].(string); ok {
					in.RetractsEventID = strings.TrimSpace(v)
				}
			}
		}
	}
	if in.RetractsEvidenceKey != "" || in.RetractsEventID != "" {
		// Retraction is always a correction even when a caller left the
		// event type at its default.
		if in.EventType == "" || in.EventType == OutcomeEventStageChanged {
			in.EventType = OutcomeEventCorrection
		}
	}
}

func isOutcomeRetraction(in OutcomeEventInput) bool {
	return in.EventType == OutcomeEventCorrection &&
		(strings.TrimSpace(in.RetractsEvidenceKey) != "" || strings.TrimSpace(in.RetractsEventID) != "")
}

func isEventHistorical(existing *OutcomeState, ev OutcomeEventInput) bool {
	if existing == nil {
		return false
	}
	if ev.OccurredAt.Before(existing.LastEventAt) {
		return true
	}
	return ev.OccurredAt.Equal(existing.LastEventAt) && ev.Revision < existing.LastRevision
}

func (s *OutcomeStore) recordOutcomeAttempt(ctx context.Context, in OutcomeEventInput, now time.Time) (OutcomeRecordResult, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OutcomeRecordResult{}, false, fmt.Errorf("applications: outcome begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existing *OutcomeState
	row := tx.QueryRowContext(ctx, `SELECT `+outcomeStateCols+`
FROM application_outcome_states WHERE application_id = $1`, in.ApplicationID)
	st, scanErr := scanOutcomeState(row)
	if scanErr == nil {
		existing = st
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return OutcomeRecordResult{}, false, fmt.Errorf("applications: outcome read state: %w", scanErr)
	}

	noop := false
	if in.Outcome == OutcomeJobClosed {
		noop = existing != nil && existing.JobClosedAt != nil
	} else if in.EventType != OutcomeEventInterviewCancelled && !isOutcomeRetraction(in) {
		noop = existing != nil && existing.CurrentOutcome == in.Outcome &&
			existing.Verification == in.Verification && existing.Source == string(in.Source) &&
			in.EventType != OutcomeEventInterview && in.EventType != OutcomeEventOffer &&
			(in.EventType != OutcomeEventCorrection || strings.TrimSpace(in.DedupeKey) == "")
	}
	if noop {
		// No new event is needed, but the condition must still hold at commit.
		// This conditional write acts as the optimistic check: if another
		// writer changed the state since our read, it matches no row and we
		// retry against the fresh projection.
		var token string
		err := tx.QueryRowContext(ctx, `
UPDATE application_outcome_states
   SET updated_at = updated_at
 WHERE application_id = $1 AND last_event_id = $2
RETURNING last_event_id`, existing.ApplicationID, existing.LastEventID).Scan(&token)
		if errors.Is(err, sql.ErrNoRows) {
			return OutcomeRecordResult{}, true, nil
		}
		if err != nil {
			return OutcomeRecordResult{}, false, fmt.Errorf("applications: outcome noop check: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return OutcomeRecordResult{}, false, fmt.Errorf("applications: outcome commit: %w", err)
		}
		return OutcomeRecordResult{State: *existing, Recorded: false}, false, nil
	}

	ev := in
	retractionTarget, err := findOutcomeEvidenceForRetractionTxIfNeeded(ctx, tx, ev)
	if err != nil {
		return OutcomeRecordResult{}, false, err
	}
	if isOutcomeRetraction(ev) && retractionTarget != nil && ev.Outcome == "" {
		ev.Outcome = Outcome(retractionTarget.Outcome)
	}
	if existing != nil && ev.Outcome != "" && ev.Outcome != OutcomeJobClosed &&
		ev.Outcome != OutcomeInterviewCancelled && Outcome(existing.CurrentOutcome).Terminal() &&
		!ev.Outcome.Terminal() && ev.EventType != OutcomeEventCorrection && !isOutcomeRetraction(ev) {
		ev.EventType = OutcomeEventCorrection
	}
	dedupe := strings.TrimSpace(ev.DedupeKey)
	if dedupe == "" {
		switch ev.EventType {
		case OutcomeEventJobClosed:
			dedupe = "job_closed:" + ev.ApplicationID
		case OutcomeEventInterview, OutcomeEventOffer:
			dedupe = string(ev.EventType) + ":" + ev.ApplicationID + ":" + string(ev.Outcome) + ":" + ev.OccurredAt.Format(time.RFC3339Nano)
		default:
			dedupe = string(ev.EventType) + ":" + ev.ApplicationID + ":" + string(ev.Outcome) + ":" + string(ev.Verification) + ":" + ev.OccurredAt.Format(time.RFC3339Nano)
		}
	}
	eventID := xid.New().String()
	var insertedID string
	err = tx.QueryRowContext(ctx, `
INSERT INTO application_outcome_events
  (event_id, dedupe_key, candidate_id, application_id, event_type, outcome, previous_outcome,
   verification, source, channel, job_source, actor, occurred_at, recorded_at, data)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb)
ON CONFLICT (dedupe_key) DO NOTHING
RETURNING event_id`,
		eventID, dedupe, ev.CandidateID, ev.ApplicationID, string(ev.EventType), string(ev.Outcome),
		previousOutcome(existing), string(ev.Verification), string(ev.Source), ev.Channel,
		ev.JobSource, string(ev.Actor), ev.OccurredAt, now, mustEncodeJSON(ev.Data),
	).Scan(&insertedID)
	if errors.Is(err, sql.ErrNoRows) {
		if err := tx.Commit(); err != nil {
			return OutcomeRecordResult{}, false, fmt.Errorf("applications: outcome commit: %w", err)
		}
		// A duplicate event was already recorded by an earlier or concurrent
		// writer. Read the committed projection afresh; it may not have existed
		// in our initial read.
		current, getErr := s.GetState(ctx, ev.ApplicationID)
		if errors.Is(getErr, ErrNotFound) {
			return OutcomeRecordResult{}, false, nil
		}
		if getErr != nil {
			return OutcomeRecordResult{}, false, getErr
		}
		return OutcomeRecordResult{State: *current, Recorded: false}, false, nil
	}
	if err != nil {
		return OutcomeRecordResult{}, false, fmt.Errorf("applications: insert outcome event: %w", err)
	}

	isCancellation := ev.Outcome == OutcomeInterviewCancelled || ev.EventType == OutcomeEventInterviewCancelled
	isRetraction := isOutcomeRetraction(ev)
	affected := make([]string, 0, 3)
	if isCancellation {
		affected = append(affected, string(OutcomeInterview))
	} else if isRetraction {
		if retractionTarget != nil {
			retry, rErr := retractOutcomeEvidenceTx(ctx, tx, retractionTarget, now)
			if rErr != nil {
				return OutcomeRecordResult{}, false, rErr
			}
			if retry {
				return OutcomeRecordResult{}, true, nil
			}
			affected = append(affected, retractionTarget.Outcome)
		}
	} else {
		oldOutcome, retry, eErr := upsertOutcomeEvidenceTx(ctx, tx, ev, dedupe, insertedID, now)
		if eErr != nil {
			return OutcomeRecordResult{}, false, eErr
		}
		if retry {
			return OutcomeRecordResult{}, true, nil
		}
		if oldOutcome != "" && oldOutcome != string(ev.Outcome) {
			affected = append(affected, oldOutcome)
		}
		if ev.Outcome != "" && ev.Outcome != OutcomeInterviewCancelled {
			affected = append(affected, string(ev.Outcome))
		}
	}
	seenOutcome := map[string]bool{}
	for _, outcome := range affected {
		if outcome == "" || seenOutcome[outcome] {
			continue
		}
		seenOutcome[outcome] = true
		retry, rErr := recomputeOutcomeMilestoneTx(ctx, tx, ev.CandidateID, ev.ApplicationID, outcome, now)
		if rErr != nil {
			return OutcomeRecordResult{}, false, rErr
		}
		if retry {
			return OutcomeRecordResult{}, true, nil
		}
	}
	conflict, retry, cErr := applyOutcomeConflictsTx(ctx, tx, ev.CandidateID, ev.ApplicationID, now)
	if cErr != nil {
		return OutcomeRecordResult{}, false, cErr
	}
	if retry {
		return OutcomeRecordResult{}, true, nil
	}
	milestones, mErr := loadOutcomeMilestonesTx(ctx, tx, ev.CandidateID, ev.ApplicationID)
	if mErr != nil {
		return OutcomeRecordResult{}, false, mErr
	}
	milestoneByOutcome := make(map[string]OutcomeMilestoneRecord, len(milestones))
	for i := range milestones {
		milestoneByOutcome[milestones[i].Outcome] = milestones[i]
	}

	var next OutcomeState
	switch {
	case isCancellation:
		if existing != nil {
			next = *existing
		} else {
			next = OutcomeState{ApplicationID: ev.ApplicationID, CandidateID: ev.CandidateID, CreatedAt: now}
		}
		if next.Source == "" {
			next.Source = string(ev.Source)
		}
		if next.Channel == "" {
			next.Channel = ev.Channel
		}
		if next.JobSource == "" {
			next.JobSource = ev.JobSource
		}
		if m, ok := milestoneByOutcome[string(OutcomeInterview)]; ok {
			if m.Status == MilestoneStatusCancelled || !m.Counted {
				next.FirstInterviewAt = nil
			} else if next.FirstInterviewAt == nil {
				at := m.LatestOccurredAt
				next.FirstInterviewAt = &at
			}
		}
		next.LastEventID = insertedID
		if next.LastEventAt.IsZero() || ev.OccurredAt.After(next.LastEventAt) {
			next.LastEventAt = ev.OccurredAt
		}
		if ev.Revision > next.LastRevision {
			next.LastRevision = ev.Revision
		}
		next.UpdatedAt = now
	case isRetraction:
		if existing != nil {
			next = *existing
		} else {
			next = OutcomeState{ApplicationID: ev.ApplicationID, CandidateID: ev.CandidateID, CreatedAt: now}
		}
		if retractionTarget != nil && next.CurrentOutcome == Outcome(retractionTarget.Outcome) {
			if m, ok := milestoneByOutcome[retractionTarget.Outcome]; ok && m.Status == MilestoneStatusActive && m.Counted {
				next.Verification = OutcomeVerification(m.FusedVerification)
				if next.Verification == "" {
					next.Verification = VerificationCandidateReported
				}
			} else if best := latestActiveMilestone(milestones, retractionTarget.Outcome); best != nil {
				next.CurrentOutcome = Outcome(best.Outcome)
				next.Verification = OutcomeVerification(best.FusedVerification)
				if next.Verification == "" {
					next.Verification = VerificationCandidateReported
				}
				if next.CurrentOutcome.Terminal() {
					next.TerminalOutcome = next.CurrentOutcome
					at := best.LatestOccurredAt
					next.TerminalAt = &at
				} else {
					next.TerminalOutcome = ""
					next.TerminalAt = nil
				}
			} else {
				next.CurrentOutcome = ""
				next.Verification = ""
				next.TerminalOutcome = ""
				next.TerminalAt = nil
			}
		}
		next.LastEventID = insertedID
		if next.LastEventAt.IsZero() || ev.OccurredAt.After(next.LastEventAt) {
			next.LastEventAt = ev.OccurredAt
		}
		if ev.Revision > next.LastRevision {
			next.LastRevision = ev.Revision
		}
		next.UpdatedAt = now
	default:
		historical := isEventHistorical(existing, ev)
		next = buildOutcomeState(existing, ev, now)
		if historical {
			next.CurrentOutcome = existing.CurrentOutcome
			next.Verification = existing.Verification
			next.Source = existing.Source
			next.Channel = existing.Channel
			next.JobSource = existing.JobSource
			next.TerminalOutcome = existing.TerminalOutcome
			next.TerminalAt = existing.TerminalAt
			next.LastEventAt = existing.LastEventAt
			next.LastRevision = existing.LastRevision
		} else {
			if ev.Outcome != "" && ev.Outcome != OutcomeJobClosed {
				if m, ok := milestoneByOutcome[string(ev.Outcome)]; ok && m.FusedVerification != "" {
					next.Verification = OutcomeVerification(m.FusedVerification)
				} else if ev.Verification != "" {
					next.Verification = ev.Verification
				}
			}
			if existing == nil {
				next.LastRevision = ev.Revision
			} else if ev.OccurredAt.After(existing.LastEventAt) ||
				(ev.OccurredAt.Equal(existing.LastEventAt) && ev.Revision > existing.LastRevision) {
				next.LastRevision = ev.Revision
			} else {
				next.LastRevision = existing.LastRevision
			}
		}
		if preservesStrongerATSCorrection(existing, ev) {
			// A weaker seeker correction against a stronger ATS-reported
			// outcome stays in history, but must not overwrite the ATS
			// projection.
			next.CurrentOutcome = existing.CurrentOutcome
			next.Verification = existing.Verification
			next.Source = existing.Source
			next.Channel = existing.Channel
			next.JobSource = existing.JobSource
			next.TerminalOutcome = existing.TerminalOutcome
			next.TerminalAt = existing.TerminalAt
			if ev.OccurredAt.After(next.LastEventAt) {
				next.LastEventAt = ev.OccurredAt
			}
		}
		if existing != nil && ev.Outcome != "" && ev.Outcome != OutcomeJobClosed &&
			existing.CurrentOutcome == ev.Outcome &&
			verificationRank(existing.Verification) > verificationRank(ev.Verification) {
			if m, ok := milestoneByOutcome[string(ev.Outcome)]; !ok || m.FusedVerification == "" {
				next.Verification = existing.Verification
				if existing.Source != "" {
					next.Source = existing.Source
				}
			}
		}
		if conflict.Disputed && conflict.ATSOutcome != "" {
			if m, ok := milestoneByOutcome[conflict.ATSOutcome]; ok {
				next.CurrentOutcome = Outcome(conflict.ATSOutcome)
				if m.FusedVerification != "" {
					next.Verification = OutcomeVerification(m.FusedVerification)
				}
				if next.CurrentOutcome.Terminal() {
					next.TerminalOutcome = next.CurrentOutcome
					at := m.LatestOccurredAt
					next.TerminalAt = &at
				} else {
					next.TerminalOutcome = ""
					next.TerminalAt = nil
				}
			}
		}
	}
	if next.CurrentOutcome != "" {
		if m, ok := milestoneByOutcome[string(next.CurrentOutcome)]; ok && m.FusedVerification != "" {
			next.Verification = OutcomeVerification(m.FusedVerification)
		}
	}
	if conflict.Disputed && conflict.ATSOutcome != "" {
		if m, ok := milestoneByOutcome[conflict.ATSOutcome]; ok {
			next.CurrentOutcome = Outcome(conflict.ATSOutcome)
			if m.FusedVerification != "" {
				next.Verification = OutcomeVerification(m.FusedVerification)
			}
		}
	}
	next.Disputed = conflict.Disputed
	next.ConflictReason = conflict.Reason
	next.Provisional = conflict.Disputed
	next.LastEventID = insertedID
	next.UpdatedAt = now

	if existing == nil {
		res, err := tx.ExecContext(ctx, `
INSERT INTO application_outcome_states
  (application_id, candidate_id, source, channel, job_source, current_outcome, verification,
   applied_at, first_response_at, first_interview_at, first_offer_at, terminal_outcome,
   terminal_at, job_closed_at, last_event_id, last_event_at, last_revision, disputed,
   conflict_reason, provisional, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22)
ON CONFLICT (application_id) DO NOTHING`,
			next.ApplicationID, next.CandidateID, next.Source, next.Channel, next.JobSource,
			string(next.CurrentOutcome), string(next.Verification), nullableTime(next.AppliedAt),
			nullableTime(next.FirstResponseAt), nullableTime(next.FirstInterviewAt), nullableTime(next.FirstOfferAt),
			string(next.TerminalOutcome), nullableTime(next.TerminalAt), nullableTime(next.JobClosedAt),
			next.LastEventID, next.LastEventAt, next.LastRevision, next.Disputed, next.ConflictReason,
			next.Provisional, next.CreatedAt, next.UpdatedAt)
		if err != nil {
			return OutcomeRecordResult{}, false, fmt.Errorf("applications: save outcome state: %w", err)
		}
		affectedRows, err := res.RowsAffected()
		if err != nil {
			return OutcomeRecordResult{}, false, fmt.Errorf("applications: save outcome state: %w", err)
		}
		if affectedRows == 0 {
			// Another writer created the state after our read; roll back the
			// ledger insert and re-evaluate against its state.
			return OutcomeRecordResult{}, true, nil
		}
	} else {
		res, err := tx.ExecContext(ctx, `
UPDATE application_outcome_states
   SET source = $2, channel = $3, job_source = $4, current_outcome = $5, verification = $6,
       applied_at = $7, first_response_at = $8, first_interview_at = $9, first_offer_at = $10,
       terminal_outcome = $11, terminal_at = $12, job_closed_at = $13, last_event_id = $14,
       last_event_at = $15, last_revision = $16, disputed = $17, conflict_reason = $18,
       provisional = $19, updated_at = $20
 WHERE application_id = $1 AND last_event_id = $21`,
			next.ApplicationID, next.Source, next.Channel, next.JobSource, string(next.CurrentOutcome),
			string(next.Verification), nullableTime(next.AppliedAt), nullableTime(next.FirstResponseAt),
			nullableTime(next.FirstInterviewAt), nullableTime(next.FirstOfferAt), string(next.TerminalOutcome),
			nullableTime(next.TerminalAt), nullableTime(next.JobClosedAt), next.LastEventID,
			next.LastEventAt, next.LastRevision, next.Disputed, next.ConflictReason, next.Provisional,
			next.UpdatedAt, existing.LastEventID)
		if err != nil {
			return OutcomeRecordResult{}, false, fmt.Errorf("applications: save outcome state: %w", err)
		}
		affectedRows, err := res.RowsAffected()
		if err != nil {
			return OutcomeRecordResult{}, false, fmt.Errorf("applications: save outcome state: %w", err)
		}
		if affectedRows == 0 {
			// Another writer changed the state after our read; roll back the
			// ledger insert and re-evaluate against its state.
			return OutcomeRecordResult{}, true, nil
		}
	}
	if err := tx.Commit(); err != nil {
		return OutcomeRecordResult{}, false, fmt.Errorf("applications: outcome commit: %w", err)
	}
	return OutcomeRecordResult{State: next, Recorded: true}, false, nil
}

func findOutcomeEvidenceForRetractionTxIfNeeded(ctx context.Context, tx *sql.Tx, in OutcomeEventInput) (*OutcomeEvidenceRecord, error) {
	if !isOutcomeRetraction(in) {
		return nil, nil
	}
	return findOutcomeEvidenceForRetractionTx(ctx, tx, in)
}

func latestActiveMilestone(milestones []OutcomeMilestoneRecord, excludeOutcome string) *OutcomeMilestoneRecord {
	var best *OutcomeMilestoneRecord
	for i := range milestones {
		m := milestones[i]
		if m.Outcome == excludeOutcome || m.Status != MilestoneStatusActive || !m.Counted {
			continue
		}
		if best == nil || m.LatestOccurredAt.After(best.LatestOccurredAt) ||
			(m.LatestOccurredAt.Equal(best.LatestOccurredAt) && m.Outcome < best.Outcome) {
			best = &m
		}
	}
	return best
}

func previousOutcome(st *OutcomeState) string {
	if st == nil {
		return ""
	}
	return string(st.CurrentOutcome)
}

// preservesStrongerATSCorrection reports whether a seeker correction would
// replace a different outcome already established by stronger ATS evidence.
// The correction event is still written to the ledger, but the projection
// keeps the ATS-confirmed outcome.
func preservesStrongerATSCorrection(existing *OutcomeState, ev OutcomeEventInput) bool {
	if existing == nil || ev.EventType != OutcomeEventCorrection ||
		ev.Outcome == "" || ev.Outcome == OutcomeJobClosed {
		return false
	}
	if existing.CurrentOutcome == ev.Outcome {
		return false
	}
	existingVerification := NormalizeOutcomeVerification(OutcomeVerification(existing.Verification))
	switch existingVerification {
	case VerificationATSReported, VerificationCorroborated:
	default:
		return false
	}
	return verificationRank(existingVerification) > verificationRank(ev.Verification)
}

// verificationRank orders the evidence ladder from weakest (candidate report)
// to strongest (corroborated). Unknown levels rank lowest so malformed input
// can never override a known level.
func verificationRank(v OutcomeVerification) int {
	switch NormalizeOutcomeVerification(v) {
	case VerificationCandidateReported:
		return 1
	case VerificationEmailDetected:
		return 2
	case VerificationEmailConfirmed:
		return 3
	case VerificationATSReported:
		return 4
	case VerificationCorroborated:
		return 5
	default:
		return 0
	}
}

func validateOutcomeEvent(in OutcomeEventInput) error {
	switch in.EventType {
	case OutcomeEventApplied, OutcomeEventStageChanged, OutcomeEventCorrection, OutcomeEventInterview,
		OutcomeEventOffer, OutcomeEventOutcome, OutcomeEventEmployer, OutcomeEventJobClosed,
		OutcomeEventInterviewCancelled:
	default:
		return fmt.Errorf("%w: unknown outcome event type %q", ErrInvalidStageUpdate, in.EventType)
	}
	if in.EventType == OutcomeEventJobClosed || in.Outcome == OutcomeJobClosed {
		return nil
	}
	if in.EventType == OutcomeEventInterviewCancelled || in.Outcome == OutcomeInterviewCancelled {
		return nil
	}
	if isOutcomeRetraction(in) {
		return nil
	}
	if in.Outcome == "" {
		return fmt.Errorf("%w: outcome required", ErrInvalidStageUpdate)
	}
	if !in.Verification.Valid() {
		return fmt.Errorf("%w: unknown verification %q", ErrInvalidStageUpdate, in.Verification)
	}
	return nil
}

func buildOutcomeState(existing *OutcomeState, in OutcomeEventInput, now time.Time) OutcomeState {
	var st OutcomeState
	if existing != nil {
		st = *existing
	} else {
		st = OutcomeState{ApplicationID: in.ApplicationID, CandidateID: in.CandidateID, CreatedAt: now}
	}
	if st.CandidateID == "" {
		st.CandidateID = in.CandidateID
	}
	if in.Source != "" {
		st.Source = string(in.Source)
	}
	if in.Channel != "" {
		st.Channel = in.Channel
	}
	if in.JobSource != "" {
		st.JobSource = in.JobSource
	}
	st.LastEventAt = in.OccurredAt
	st.UpdatedAt = now

	if in.AppliedAt != nil && !in.AppliedAt.IsZero() {
		at := in.AppliedAt.UTC()
		if st.AppliedAt == nil || at.Before(*st.AppliedAt) {
			st.AppliedAt = &at
		}
	}

	if in.Outcome == OutcomeJobClosed || in.Outcome == "" {
		if in.Outcome == OutcomeJobClosed && st.JobClosedAt == nil {
			at := in.OccurredAt
			st.JobClosedAt = &at
		}
		return st
	}
	if in.Outcome == OutcomeInterviewCancelled {
		return st
	}

	prev := st.CurrentOutcome
	// A move out of a terminal outcome is a correction: the previous
	// terminal result must stop counting as the current outcome.
	if prev.Terminal() && !in.Outcome.Terminal() {
		in.EventType = OutcomeEventCorrection
		st.TerminalOutcome = ""
		st.TerminalAt = nil
	}
	st.CurrentOutcome = in.Outcome
	st.Verification = in.Verification

	at := in.OccurredAt
	if in.Outcome == OutcomeApplied {
		if st.AppliedAt == nil || at.Before(*st.AppliedAt) {
			st.AppliedAt = &at
		}
	} else if st.AppliedAt == nil {
		st.AppliedAt = &at
	}
	response := in.Outcome == OutcomeInReview || in.Outcome == OutcomeInterview ||
		in.Outcome == OutcomeOffer || in.Outcome == OutcomeHired || in.Outcome == OutcomeNotSelected
	if response && st.FirstResponseAt == nil {
		st.FirstResponseAt = &at
	}
	if in.Outcome == OutcomeInterview && st.FirstInterviewAt == nil {
		st.FirstInterviewAt = &at
	}
	if (in.Outcome == OutcomeOffer || in.Outcome == OutcomeHired) && st.FirstOfferAt == nil {
		st.FirstOfferAt = &at
	}
	if in.Outcome.Terminal() {
		st.TerminalOutcome = in.Outcome
		st.TerminalAt = &at
	}
	return st
}

const outcomeEventCols = `event_id, dedupe_key, candidate_id, application_id, event_type, outcome, previous_outcome,
       verification, source, channel, job_source, actor, occurred_at, recorded_at, data`

func scanOutcomeEvent(row rowScanner) (OutcomeEventRecord, error) {
	var (
		r    OutcomeEventRecord
		data []byte
	)
	if err := row.Scan(&r.EventID, &r.DedupeKey, &r.CandidateID, &r.ApplicationID, &r.EventType,
		&r.Outcome, &r.PreviousOutcome, &r.Verification, &r.Source, &r.Channel, &r.JobSource,
		&r.Actor, &r.OccurredAt, &r.RecordedAt, &data); err != nil {
		return r, err
	}
	r.Verification = string(NormalizeOutcomeVerification(OutcomeVerification(r.Verification)))
	if len(data) > 0 {
		r.Data = json.RawMessage(data)
	} else {
		r.Data = json.RawMessage(`{}`)
	}
	return r, nil
}

// ListEventsByCandidate returns outcome events for account export/tests.
func (s *OutcomeStore) ListEventsByCandidate(ctx context.Context, candidateID string, limit int) ([]OutcomeEventRecord, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+outcomeEventCols+`
FROM application_outcome_events
WHERE candidate_id = $1
ORDER BY occurred_at DESC, event_id ASC
LIMIT $2`, candidateID, limit)
	if err != nil {
		return nil, fmt.Errorf("applications: list outcome events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeEventRecord
	for rows.Next() {
		r, scanErr := scanOutcomeEvent(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan outcome event: %w", scanErr)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListEventsByApplication returns the outcome ledger rows for one candidate's
// application. Both candidate and application are in the predicate, so a
// candidate-facing read can never return another seeker's evidence.
func (s *OutcomeStore) ListEventsByApplication(ctx context.Context, candidateID, applicationID string, limit int) ([]OutcomeEventRecord, error) {
	if limit <= 0 || limit > 5000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+outcomeEventCols+`
FROM application_outcome_events
WHERE candidate_id = $1 AND application_id = $2
ORDER BY occurred_at DESC, recorded_at DESC, event_id ASC
LIMIT $3`, candidateID, applicationID, limit)
	if err != nil {
		return nil, fmt.Errorf("applications: list application outcome events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeEventRecord
	for rows.Next() {
		r, scanErr := scanOutcomeEvent(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan application outcome event: %w", scanErr)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountEvents returns the number of recorded outcome events for an
// application (used by idempotency tests).
func (s *OutcomeStore) CountEvents(ctx context.Context, applicationID string) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM application_outcome_events WHERE application_id = $1`,
		applicationID).Scan(&n); err != nil {
		return 0, fmt.Errorf("applications: count outcome events: %w", err)
	}
	return n, nil
}
