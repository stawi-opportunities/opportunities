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

// NewID returns a new tracker/application id.
func NewID() string { return xid.New().String() }

// Source is where a candidate-tracked application came from. It is shown as
// provenance (Stawi Hire or External), never as a separate dashboard.
type Source string

const (
	SourceExternal  Source = "external"
	SourceStawiHire Source = "stawi_hire"
)

// Valid reports whether s is a known application source.
func (s Source) Valid() bool { return s == SourceExternal || s == SourceStawiHire }

// Label is the candidate-facing source label.
func (s Source) Label() string {
	switch Source(s) {
	case SourceStawiHire:
		return "Stawi Hire"
	default:
		return "External"
	}
}

// ErrSubmissionNotConfirmed means an external application was only opened;
// the candidate has not confirmed that they submitted it.
var ErrSubmissionNotConfirmed = errors.New("applications: confirm you submitted this application first")

// ErrNotExternal means the operation only applies to external applications.
var ErrNotExternal = errors.New("applications: not an external application")

// CanonicalSeekerStage maps stored or legacy stage names to the clean
// candidate-visible stage set: applied, in_review, interview, offer, hired,
// not_selected, withdrawn.
func CanonicalSeekerStage(raw string) (SeekerStage, bool) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case string(SeekerApplied):
		return SeekerApplied, true
	case string(SeekerInReview), string(SeekerResponded), "screen":
		return SeekerInReview, true
	case string(SeekerInterview):
		return SeekerInterview, true
	case string(SeekerOffer):
		return SeekerOffer, true
	case string(SeekerHired):
		return SeekerHired, true
	case string(SeekerNotSelected), string(SeekerRejected):
		return SeekerNotSelected, true
	case string(SeekerWithdrawn):
		return SeekerWithdrawn, true
	default:
		return "", false
	}
}

// CanonicalTrackerStage is the stage the unified Stawi CV tracker shows.
// The candidate's own correction wins; otherwise the platform status maps to
// the candidate-visible stage.
func CanonicalTrackerStage(seekerStage string, status Status) SeekerStage {
	if st, ok := CanonicalSeekerStage(seekerStage); ok {
		return st
	}
	switch status {
	case StatusScreening:
		return SeekerInReview
	case StatusInterview:
		return SeekerInterview
	case StatusOffer:
		return SeekerOffer
	case StatusAccepted:
		return SeekerHired
	case StatusRejected:
		return SeekerNotSelected
	case StatusWithdrawn:
		return SeekerWithdrawn
	default:
		return SeekerApplied
	}
}

// IsTerminalSeekerStage reports whether a candidate-visible stage is final.
func IsTerminalSeekerStage(st SeekerStage) bool {
	switch st {
	case SeekerHired, SeekerNotSelected, SeekerWithdrawn:
		return true
	}
	return false
}

// IsTerminalTrackerApplication reports whether a tracker row has ended, either
// through its stored status or its candidate-visible stage.
func IsTerminalTrackerApplication(seekerStage string, status Status) bool {
	if status.IsTerminal() {
		return true
	}
	if st, ok := CanonicalSeekerStage(seekerStage); ok && IsTerminalSeekerStage(st) {
		return true
	}
	return IsTerminalSeekerStage(CanonicalTrackerStage(seekerStage, status))
}

// ExternalApplicationInput creates one manually tracked external application.
type ExternalApplicationInput struct {
	ApplicationID string
	CandidateID   string
	OpportunityID string
	JobTitle      string
	EmployerName  string
	JobURL        string
	JobSource     string
	Channel       Channel
	Confirmed     bool
	Stage         SeekerStage
	AppliedAt     *time.Time
	// Deadline is a real application deadline from the listing or the
	// candidate, when one exists.
	Deadline *time.Time
}

// CreateExternal inserts a manually tracked external application. When the
// application is not confirmed submitted its status is new and it has no
// applied timestamp, so nothing claims a submission that did not happen.
func (s *Store) CreateExternal(ctx context.Context, in ExternalApplicationInput) (*Application, error) {
	now := time.Now().UTC()
	if in.ApplicationID == "" {
		in.ApplicationID = xid.New().String()
	}
	if in.OpportunityID == "" {
		in.OpportunityID = "external:" + xid.New().String()
	}
	stage := ""
	status := StatusNew
	var appliedAt *time.Time
	var confirmedAt *time.Time
	if in.Confirmed {
		if in.Stage == "" {
			in.Stage = SeekerApplied
		}
		canonical, ok := CanonicalSeekerStage(string(in.Stage))
		if !ok {
			return nil, fmt.Errorf("%w: unknown stage %q", ErrInvalidStageUpdate, in.Stage)
		}
		stage = string(canonical)
		status = StatusSubmitted
		at := now
		if in.AppliedAt != nil && !in.AppliedAt.IsZero() {
			at = in.AppliedAt.UTC()
		}
		appliedAt = &at
		confirmedAt = &at
	}
	md := map[string]any{"method": "manual", "external": true}
	if in.JobSource != "" {
		md["job_source"] = in.JobSource
	}
	if in.Deadline != nil && !in.Deadline.IsZero() {
		md["deadline"] = in.Deadline.UTC().Format(time.RFC3339)
	}
	app := Application{
		ApplicationID:         in.ApplicationID,
		CandidateID:           in.CandidateID,
		OpportunityID:         in.OpportunityID,
		MatchID:               "manual_" + in.ApplicationID,
		Status:                status,
		CurrentStage:          stage,
		SeekerStage:           stage,
		Channel:               string(in.Channel),
		Source:                string(SourceExternal),
		JobTitle:              in.JobTitle,
		EmployerName:          in.EmployerName,
		JobURL:                in.JobURL,
		JobSource:             in.JobSource,
		Metadata:              md,
		SubmissionConfirmedAt: confirmedAt,
		SubmittedAt:           appliedAt,
	}
	return s.Create(ctx, app)
}

// ConfirmSubmission marks an external application as submitted and moves it
// to applied unless a stage is given. Idempotent.
func (s *Store) ConfirmSubmission(ctx context.Context, candidateID, applicationID string, at time.Time, stage *SeekerStage) (*Application, error) {
	cur, err := s.GetByID(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if cur.CandidateID != candidateID {
		return nil, ErrNotFound
	}
	if cur.Source != string(SourceExternal) {
		return nil, ErrNotExternal
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	confirmedStage := SeekerApplied
	if st, ok := CanonicalSeekerStage(cur.SeekerStage); ok {
		confirmedStage = st
	}
	if stage != nil {
		c, ok := CanonicalSeekerStage(string(*stage))
		if !ok {
			return nil, fmt.Errorf("%w: unknown stage %q", ErrInvalidStageUpdate, *stage)
		}
		confirmedStage = c
	}
	_, err = s.db.ExecContext(ctx, `
UPDATE applications
   SET submission_confirmed_at = COALESCE(submission_confirmed_at, $2),
       submitted_at            = COALESCE(submitted_at, $2),
       seeker_stage            = $3,
       status                  = CASE WHEN status IN ('new', 'applying') THEN 'submitted' ELSE status END,
       current_stage           = COALESCE(NULLIF(current_stage, ''), 'applied'),
       updated_at              = now()
 WHERE application_id = $1 AND candidate_id = $4`,
		applicationID, at.UTC(), string(confirmedStage), candidateID)
	if err != nil {
		return nil, fmt.Errorf("applications: confirm submission: %w", err)
	}
	return s.GetByID(ctx, applicationID)
}

// SetStageByID changes the candidate-visible stage and/or channel of one of
// the candidate's applications. External applications must be confirmed
// submitted first.
func (s *Store) SetStageByID(ctx context.Context, candidateID, applicationID string, u StageUpdate) (StageResult, error) {
	if err := u.Validate(); err != nil {
		return StageResult{}, err
	}
	cur, err := s.GetByID(ctx, applicationID)
	if err != nil {
		return StageResult{}, err
	}
	if cur.CandidateID != candidateID {
		return StageResult{}, ErrNotFound
	}
	if cur.Source == string(SourceExternal) && cur.SubmissionConfirmedAt == nil && cur.SubmittedAt == nil {
		return StageResult{}, ErrSubmissionNotConfirmed
	}
	var stage, channel any
	if u.Stage != nil {
		canonical, ok := CanonicalSeekerStage(string(*u.Stage))
		if !ok {
			return StageResult{}, fmt.Errorf("%w: unknown stage %q", ErrInvalidStageUpdate, *u.Stage)
		}
		stage = string(canonical)
	}
	if u.Channel != nil {
		channel = string(*u.Channel)
	}
	q := `
UPDATE applications
   SET seeker_stage = CASE WHEN $1::text IS NULL OR ($3 AND NULLIF(seeker_stage, '') IS NOT NULL) THEN seeker_stage ELSE $1::text END,
       channel       = CASE WHEN $2::text IS NULL OR ($3 AND NULLIF(channel, '') IS NOT NULL) THEN channel ELSE $2::text END,
       updated_at    = now()
 WHERE application_id = $4 AND candidate_id = $5
   AND (
        ($1::text IS NOT NULL AND (NULLIF(seeker_stage, '') IS NULL OR (NOT $3 AND seeker_stage <> $1::text)))
     OR ($2::text IS NOT NULL AND (NULLIF(channel, '') IS NULL OR (NOT $3 AND channel <> $2::text)))
   )
`
	res, err := s.db.ExecContext(ctx, q, stage, channel, u.IfUnset, applicationID, candidateID)
	if err != nil {
		return StageResult{}, fmt.Errorf("applications: set stage: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return StageResult{}, fmt.Errorf("applications: set stage rows: %w", err)
	}
	app, err := s.GetByID(ctx, applicationID)
	if err != nil {
		return StageResult{}, err
	}
	return StageResult{
		ApplicationID: app.ApplicationID,
		OpportunityID: app.OpportunityID,
		Stage:         CanonicalTrackerStage(app.SeekerStage, app.Status),
		Channel:       Channel(app.Channel),
		Updated:       n > 0,
	}, nil
}

// ExternalDetailsPatch updates candidate-entered fields of an external job.
type ExternalDetailsPatch struct {
	JobTitle     *string
	EmployerName *string
	JobURL       *string
	JobSource    *string
}

// UpdateExternalDetails corrects the job snapshot of an external application.
func (s *Store) UpdateExternalDetails(ctx context.Context, candidateID, applicationID string, p ExternalDetailsPatch) (*Application, error) {
	cur, err := s.GetByID(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if cur.CandidateID != candidateID {
		return nil, ErrNotFound
	}
	if cur.Source != string(SourceExternal) {
		return nil, ErrNotExternal
	}
	title, employer, url, source := cur.JobTitle, cur.EmployerName, cur.JobURL, cur.JobSource
	if p.JobTitle != nil {
		title = *p.JobTitle
	}
	if p.EmployerName != nil {
		employer = *p.EmployerName
	}
	if p.JobURL != nil {
		url = *p.JobURL
	}
	if p.JobSource != nil {
		source = *p.JobSource
	}
	if title == cur.JobTitle && employer == cur.EmployerName && url == cur.JobURL && source == cur.JobSource {
		return cur, nil
	}
	_, err = s.db.ExecContext(ctx, `
UPDATE applications
   SET job_title = $2, employer_name = $3, job_url = $4, job_source = $5, updated_at = now()
 WHERE application_id = $1 AND candidate_id = $6`,
		applicationID, title, employer, url, source, candidateID)
	if err != nil {
		return nil, fmt.Errorf("applications: update external details: %w", err)
	}
	return s.GetByID(ctx, applicationID)
}

// ListTrackerByCandidate returns every application the candidate tracks in
// the unified tracker, newest applied/opened first. Older catalogue-based
// rows borrow title/employer/url from the opportunities row when their own
// snapshot is empty.
func (s *Store) ListTrackerByCandidate(ctx context.Context, candidateID string) ([]Application, error) {
	q := `
SELECT
    a.application_id, a.candidate_id, a.opportunity_id, a.match_id,
    a.status, COALESCE(a.current_stage,''), COALESCE(a.seeker_stage,''), COALESCE(a.channel,''),
    COALESCE(NULLIF(a.source,''),'external'), COALESCE(a.source_ref,''),
    COALESCE(NULLIF(a.job_title,''), COALESCE(o.title,'')),
    COALESCE(NULLIF(a.employer_name,''), COALESCE(o.issuing_entity,'')),
    COALESCE(NULLIF(a.job_url,''), COALESCE(o.apply_url,'')),
    COALESCE(a.job_source,''),
    a.metadata, a.submission_confirmed_at, a.submitted_at, a.last_employer_event_at,
    COALESCE(a.last_event_id,''), a.created_at, a.updated_at
FROM applications a
LEFT JOIN opportunities o ON o.canonical_id = a.opportunity_id
WHERE a.candidate_id = $1
ORDER BY COALESCE(a.submitted_at, a.created_at) DESC, a.application_id ASC`
	rows, err := s.db.QueryContext(ctx, q, candidateID)
	if err != nil {
		return nil, fmt.Errorf("applications: list tracker: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Application, 0)
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			return nil, fmt.Errorf("applications: list tracker scan: %w", err)
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// HireApplicationSync is the candidate-visible projection of one Stawi Hire
// application. It carries no employer-only fields (notes, score, panel,
// other applicants).
type HireApplicationSync struct {
	ApplicationID string
	JobID         string
	// OpportunityID optionally links the tracker row to a catalogue
	// opportunity (canonical id/slug) when applying from a job page.
	OpportunityID string
	JobTitle      string
	EmployerName  string
	Stage         string
	Status        string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// HireStageToStatus maps Stawi Hire's pipeline stage/status to the local
// tracker state. Only candidate-visible values are accepted; anything
// unknown falls back to applied.
func HireStageToStatus(stage, status string) (Status, string) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "rejected":
		return StatusRejected, "rejected"
	case "withdrawn":
		return StatusWithdrawn, "withdrawn"
	case "hired":
		return StatusAccepted, "hired"
	}
	switch strings.ToLower(strings.TrimSpace(stage)) {
	case "screen", "screening":
		return StatusScreening, "screen"
	case "interview":
		return StatusInterview, "interview"
	case "offer":
		return StatusOffer, "offer"
	case "hired":
		return StatusAccepted, "hired"
	case "rejected":
		return StatusRejected, "rejected"
	case "withdrawn":
		return StatusWithdrawn, "withdrawn"
	default:
		return StatusSubmitted, "applied"
	}
}

// HireOutcome maps a Stawi Hire employer-visible stage/status to a candidate
// outcome for the metrics pipeline. Unknown values fall back to applied;
// internal employer stages are never invented.
func HireOutcome(stage, status string) (Outcome, bool) {
	st, _ := HireStageToStatus(stage, status)
	switch st {
	case StatusScreening:
		return OutcomeInReview, true
	case StatusInterview:
		return OutcomeInterview, true
	case StatusOffer:
		return OutcomeOffer, true
	case StatusAccepted:
		return OutcomeHired, true
	case StatusRejected:
		return OutcomeNotSelected, true
	case StatusWithdrawn:
		return OutcomeWithdrawn, true
	default:
		return OutcomeApplied, true
	}
}

// SyncHireApplication upserts the candidate-side tracker record for one
// Stawi Hire application, keyed by (candidate, job) with source_ref pointing
// at the employer applicant record. Candidate notes/stage corrections are
// preserved; no employer-private field is ever written here.
func (s *Store) SyncHireApplication(ctx context.Context, candidateID string, h HireApplicationSync) (*Application, bool, error) {
	if strings.TrimSpace(h.ApplicationID) == "" || strings.TrimSpace(h.JobID) == "" {
		return nil, false, fmt.Errorf("%w: hire application_id and job_id required", ErrInvalidStageUpdate)
	}
	key := "stawi_hire:" + h.JobID
	preferredOpp := strings.TrimSpace(h.OpportunityID)
	if preferredOpp == "" {
		preferredOpp = key
	}
	q := `SELECT ` + applicationColumns + `
FROM applications a
WHERE a.candidate_id = $1
  AND ((a.source = 'stawi_hire' AND a.source_ref = $2) OR a.opportunity_id IN ($3, $4, $5))
ORDER BY CASE WHEN a.source_ref = $2 THEN 0 WHEN a.opportunity_id = $5 THEN 1 ELSE 2 END
LIMIT 1`
	existing, err := scanApplication(s.db.QueryRowContext(ctx, q, candidateID, h.ApplicationID, key, h.JobID, preferredOpp))
	if errors.Is(err, sql.ErrNoRows) {
		existing = nil
	} else if err != nil {
		return nil, false, fmt.Errorf("applications: sync hire lookup: %w", err)
	}
	status, currentStage := HireStageToStatus(h.Stage, h.Status)
	createdAt := h.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	var lastEvent *time.Time
	if !h.UpdatedAt.IsZero() {
		t := h.UpdatedAt.UTC()
		lastEvent = &t
	}
	if existing == nil {
		app := Application{
			ApplicationID:         xid.New().String(),
			CandidateID:           candidateID,
			OpportunityID:         preferredOpp,
			MatchID:               "hire_" + h.ApplicationID,
			Status:                status,
			CurrentStage:          currentStage,
			Source:                string(SourceStawiHire),
			SourceRef:             h.ApplicationID,
			JobTitle:              h.JobTitle,
			EmployerName:          h.EmployerName,
			Metadata:              map[string]any{"method": "stawi_hire"},
			SubmissionConfirmedAt: &createdAt,
			SubmittedAt:           &createdAt,
			LastEmployerEventAt:   lastEvent,
		}
		created, err := s.Create(ctx, app)
		if errors.Is(err, ErrAlreadyExists) {
			// A concurrent tracker read/apply inserted the pair first: update it.
			return s.SyncHireApplication(ctx, candidateID, h)
		}
		if err != nil {
			return nil, false, err
		}
		return created, true, nil
	}
	title := existing.JobTitle
	if strings.TrimSpace(h.JobTitle) != "" {
		title = h.JobTitle
	}
	employer := existing.EmployerName
	if strings.TrimSpace(h.EmployerName) != "" {
		employer = h.EmployerName
	}
	targetOpp := existing.OpportunityID
	if existing.Source != string(SourceStawiHire) && strings.TrimSpace(h.OpportunityID) != "" {
		targetOpp = preferredOpp
	} else if targetOpp == "" {
		targetOpp = preferredOpp
	}
	changed := existing.Source != string(SourceStawiHire) || existing.SourceRef != h.ApplicationID ||
		existing.OpportunityID != targetOpp || existing.Status != status || existing.CurrentStage != currentStage ||
		existing.JobTitle != title || existing.EmployerName != employer ||
		existing.SubmittedAt == nil || existing.SubmissionConfirmedAt == nil
	if !changed && (lastEvent == nil || (existing.LastEmployerEventAt != nil && !existing.LastEmployerEventAt.Before(*lastEvent))) {
		return existing, false, nil
	}
	_, err = s.db.ExecContext(ctx, `
UPDATE applications
   SET source                  = 'stawi_hire',
       source_ref              = $2,
       opportunity_id          = $3,
       match_id                = CASE WHEN match_id = '' OR match_id LIKE 'manual_%' THEN $4 ELSE match_id END,
       job_title               = $5,
       employer_name           = $6,
       status                  = $7,
       current_stage           = $8,
       submission_confirmed_at = COALESCE(submission_confirmed_at, $9),
       submitted_at            = COALESCE(submitted_at, $9),
       last_employer_event_at  = CASE WHEN $10::timestamptz IS NULL THEN last_employer_event_at
                                       WHEN last_employer_event_at IS NULL OR $10::timestamptz > last_employer_event_at THEN $10::timestamptz
                                       ELSE last_employer_event_at END,
       updated_at              = CASE WHEN $10::timestamptz IS NULL THEN updated_at
                                       WHEN $10::timestamptz > updated_at THEN $10::timestamptz ELSE updated_at END
 WHERE application_id = $1 AND candidate_id = $11`,
		existing.ApplicationID, h.ApplicationID, targetOpp, "hire_"+h.ApplicationID,
		title, employer, string(status), currentStage, createdAt, nullableTime(lastEvent), candidateID)
	if err != nil {
		return nil, false, fmt.Errorf("applications: sync hire update: %w", err)
	}
	updated, err := s.GetByID(ctx, existing.ApplicationID)
	if err != nil {
		return nil, false, err
	}
	return updated, changed, nil
}
