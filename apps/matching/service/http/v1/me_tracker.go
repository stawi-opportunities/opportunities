package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// HireApplicationLister reads the signed-in candidate's own Stawi Hire
// applications (candidate-visible projection only: no employer notes, score,
// panel or other applicants).
type HireApplicationLister interface {
	List(ctx context.Context, profileID string) ([]account.OnSiteApplication, bool, error)
}

// TrackerDeps wires the unified Stawi CV candidate tracker.
type TrackerDeps struct {
	Store            *applications.Store
	EventLog         *applications.EventLog
	NotesStore       *applications.NotesStore
	RemindersStore   *applications.RemindersStore
	DraftsStore      *applications.DraftStore
	InterviewsStore  *applications.InterviewStore
	PrepsStore       *applications.PrepStore
	OffersStore      *applications.OfferStore
	Outcomes         *applications.OutcomeStore
	HireApplications HireApplicationLister
	// ApplyService powers explicit external application pack preparation.
	ApplyService *applyengine.Service
	// FollowupLLM is the in-cluster LLM gateway used only when the candidate
	// finally requests a follow-up draft; nil falls back to deterministic.
	FollowupLLM   applications.TextCompleter
	FollowupModel string
	Now           func() time.Time
	NewID         func() string
}

func (d *TrackerDeps) now() time.Time {
	if d != nil && d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d *TrackerDeps) newID() string {
	if d != nil && d.NewID != nil {
		return d.NewID()
	}
	return newTrackerID()
}

func (d *TrackerDeps) writeEvent(ctx context.Context, kind applications.EventKind, app *applications.Application, actor applications.Actor, data map[string]any) {
	if d == nil || d.EventLog == nil || app == nil {
		return
	}
	if err := d.EventLog.Write(ctx, applications.Event{
		EventID:       d.newID(),
		OccurredAt:    d.now(),
		ApplicationID: app.ApplicationID,
		CandidateID:   app.CandidateID,
		Kind:          kind,
		FromStatus:    app.Status,
		ToStatus:      app.Status,
		Actor:         actor,
		Data:          data,
	}); err != nil {
		util.Log(ctx).WithError(err).Warn("me/applications: write event failed")
	}
}

// recordOutcome writes one idempotent outcome metric event for a tracker
// transition. It is best-effort: a metrics write must never break the
// candidate-facing tracker write that already succeeded.
func (d *TrackerDeps) recordOutcome(ctx context.Context, app *applications.Application, eventType applications.OutcomeEventType, outcome applications.Outcome, verification applications.OutcomeVerification, actor applications.Actor, at time.Time, dedupeKey string, data map[string]any) {
	if d == nil || d.Outcomes == nil || app == nil {
		return
	}
	if at.IsZero() {
		at = d.now()
	}
	src := applications.Source(app.Source)
	if !src.Valid() {
		src = applications.SourceExternal
	}
	if verification == "" {
		if src == applications.SourceStawiHire {
			verification = applications.VerificationPlatformConfirmed
		} else {
			verification = applications.VerificationCandidateReported
		}
	}
	if data == nil {
		data = map[string]any{}
	}
	if _, err := d.Outcomes.Record(ctx, applications.OutcomeEventInput{
		CandidateID: app.CandidateID, ApplicationID: app.ApplicationID,
		EventType: eventType, Outcome: outcome, Verification: verification,
		Source: src, Channel: app.Channel, JobSource: app.JobSource,
		Actor: actor, OccurredAt: at, AppliedAt: app.SubmittedAt,
		DedupeKey: dedupeKey, Data: data,
	}); err != nil {
		util.Log(ctx).WithError(err).WithField("application_id", app.ApplicationID).
			Warn("me/applications: outcome metric event failed")
	}
}

func (d *TrackerDeps) recordStageOutcome(ctx context.Context, app *applications.Application, stage applications.SeekerStage, actor applications.Actor, at time.Time) {
	if app == nil {
		return
	}
	outcome := applications.Outcome(stage)
	verification := applications.VerificationCandidateReported
	if actor == applications.ActorSystem && applications.Source(app.Source) == applications.SourceStawiHire {
		verification = applications.VerificationPlatformConfirmed
	}
	eventType := applications.OutcomeEventStageChanged
	if outcome.Terminal() {
		eventType = applications.OutcomeEventOutcome
	}
	d.recordOutcome(ctx, app, eventType, outcome, verification, actor, at, "", map[string]any{"stage": string(outcome)})
}

func (d *TrackerDeps) outcomeStateFor(ctx context.Context, candidateID, applicationID string) *applications.OutcomeState {
	if d == nil || d.Outcomes == nil {
		return nil
	}
	state, err := d.Outcomes.GetStateForCandidate(ctx, candidateID, applicationID)
	if errors.Is(err, applications.ErrNotFound) {
		return nil
	}
	if err != nil {
		util.Log(ctx).WithError(err).WithField("application_id", applicationID).
			Warn("me/applications: load outcome state failed")
		return nil
	}
	return state
}

func (d *TrackerDeps) trackerAppDTO(ctx context.Context, candidateID string, app *applications.Application) trackerApplicationDTO {
	return toTrackerApplicationDTO(app, d.outcomeStateFor(ctx, candidateID, app.ApplicationID))
}

func (d *TrackerDeps) followupContextFor(ctx context.Context, app *applications.Application, extra string) applications.FollowupContext {
	stage := string(trackerStageOf(app))
	in := applications.FollowupContext{
		Application: applications.FollowupApplication{
			ApplicationID: app.ApplicationID, JobTitle: app.JobTitle, Employer: app.EmployerName,
			Source: app.Source, Stage: stage, Status: string(app.Status), Channel: app.Channel,
			AppliedAt: app.AppliedAt(),
		},
		CandidateNote: extra,
	}
	if d.EventLog != nil {
		if events, err := d.EventLog.ListByApplication(ctx, app.ApplicationID, 80); err == nil {
			in.Events = events
		}
	}
	if d.RemindersStore != nil {
		if reminders, err := d.RemindersStore.ListActiveByApplication(ctx, app.ApplicationID); err == nil {
			in.Reminders = reminders
		}
	}
	if d.InterviewsStore != nil {
		if interviews, err := d.InterviewsStore.ListByApplication(ctx, app.ApplicationID); err == nil {
			in.Interviews = interviews
		}
	}
	if d.OffersStore != nil {
		if offer, err := d.OffersStore.GetByApplication(ctx, app.ApplicationID); err == nil {
			in.Offer = offer
		}
	}
	if d.Store != nil {
		if job, err := d.Store.JobContext(ctx, app.OpportunityID); err == nil && job != nil {
			in.Job = job
		} else if strings.HasPrefix(app.OpportunityID, "stawi_hire:") {
			if job, fErr := d.Store.JobContext(ctx, strings.TrimPrefix(app.OpportunityID, "stawi_hire:")); fErr == nil {
				in.Job = job
			}
		}
		if in.Job == nil {
			in.Job = &applications.JobContext{}
		}
		if in.Job.Title == "" {
			in.Job.Title = app.JobTitle
		}
		if in.Job.Employer == "" {
			in.Job.Employer = app.EmployerName
		}
		if in.Job.Source == "" {
			in.Job.Source = app.JobSource
		}
		if cand, err := d.Store.CandidateContext(ctx, app.CandidateID); err == nil {
			in.Candidate = cand
		}
		if signals, err := d.Store.FollowupEmailSignals(ctx, app.CandidateID, app.ApplicationID, 8); err == nil {
			in.EmailSignals = signals
		}
	}
	return in
}

type trackerApplicationDTO struct {
	ApplicationID       string     `json:"application_id"`
	OpportunityID       string     `json:"opportunity_id"`
	Source              string     `json:"source"`
	SourceLabel         string     `json:"source_label"`
	SourceRef           string     `json:"source_ref,omitempty"`
	JobTitle            string     `json:"job_title"`
	Employer            string     `json:"employer,omitempty"`
	JobURL              string     `json:"job_url,omitempty"`
	JobSource           string     `json:"job_source,omitempty"`
	Stage               string     `json:"stage"`
	SubmissionConfirmed bool       `json:"submission_confirmed"`
	SubmissionState     string     `json:"submission_state"`
	AppliedAt           *time.Time `json:"applied_at,omitempty"`
	OpenedAt            time.Time  `json:"opened_at"`
	LastUpdateAt        time.Time  `json:"last_update_at"`
	LastEmployerEventAt *time.Time `json:"last_employer_event_at,omitempty"`
	ConfirmedAt         *time.Time `json:"confirmed_at,omitempty"`
	Deadline            *time.Time `json:"deadline,omitempty"`
	Channel             string     `json:"channel,omitempty"`
	Provenance          string     `json:"provenance"`
	StageProvenance     string     `json:"stage_provenance,omitempty"`
	Outcome             string     `json:"outcome,omitempty"`
	OutcomeVerification string     `json:"outcome_verification,omitempty"`
	OutcomeSource       string     `json:"outcome_source,omitempty"`
	OutcomeDisputed     bool       `json:"outcome_disputed,omitempty"`
	OutcomeConflict     string     `json:"outcome_conflict,omitempty"`
	OutcomeProvisional  bool       `json:"outcome_provisional,omitempty"`
	JobClosed           bool       `json:"job_closed,omitempty"`
	JobClosedAt         string     `json:"job_closed_at,omitempty"`
	JobClosedReason     string     `json:"job_closed_reason,omitempty"`
	NextStep            string     `json:"next_step,omitempty"`
}

// trackerEvidenceDTO is one candidate-safe row from the outcome ledger. Only
// structured evidence is exposed: never a raw mailbox body, sender address,
// provider token or employer-private field.
type trackerEvidenceDTO struct {
	EvidenceID        string    `json:"evidence_id"`
	EventType         string    `json:"event_type"`
	Outcome           string    `json:"outcome,omitempty"`
	Verification      string    `json:"verification,omitempty"`
	FusedVerification string    `json:"fused_verification,omitempty"`
	Disputed          bool      `json:"disputed,omitempty"`
	Source            string    `json:"source,omitempty"`
	OccurredAt        time.Time `json:"occurred_at"`
	RecordedAt        time.Time `json:"recorded_at"`
	SignalID          string    `json:"signal_id,omitempty"`
	SignalKind        string    `json:"signal_kind,omitempty"`
	Confidence        *float64  `json:"confidence,omitempty"`
}

// trackerMilestoneDTO is one milestone's fused evidence level, candidate-safe
// state and conflict visibility.
type trackerMilestoneDTO struct {
	Outcome           string     `json:"outcome"`
	FusedVerification string     `json:"fused_verification"`
	Status            string     `json:"status,omitempty"`
	Counted           bool       `json:"counted"`
	Disputed          bool       `json:"disputed,omitempty"`
	DisputeReason     string     `json:"dispute_reason,omitempty"`
	CancelledAt       *time.Time `json:"cancelled_at,omitempty"`
	FirstOccurredAt   time.Time  `json:"first_occurred_at"`
	LatestOccurredAt  time.Time  `json:"latest_occurred_at"`
}

func toTrackerMilestoneDTO(m applications.OutcomeMilestoneRecord) trackerMilestoneDTO {
	return trackerMilestoneDTO{
		Outcome:           m.Outcome,
		FusedVerification: string(applications.NormalizeOutcomeVerification(applications.OutcomeVerification(m.FusedVerification))),
		Status:            m.Status,
		Counted:           m.Counted,
		Disputed:          m.Disputed,
		DisputeReason:     m.DisputeReason,
		CancelledAt:       m.CancelledAt,
		FirstOccurredAt:   m.FirstOccurredAt,
		LatestOccurredAt:  m.LatestOccurredAt,
	}
}

func toTrackerEvidenceDTO(r applications.OutcomeEventRecord, milestone *applications.OutcomeMilestoneRecord) trackerEvidenceDTO {
	verification := string(applications.NormalizeOutcomeVerification(applications.OutcomeVerification(r.Verification)))
	fused := verification
	dto := trackerEvidenceDTO{
		EvidenceID:        r.EventID,
		EventType:         r.EventType,
		Outcome:           r.Outcome,
		Verification:      verification,
		FusedVerification: fused,
		Source:            r.Source,
		OccurredAt:        r.OccurredAt,
		RecordedAt:        r.RecordedAt,
	}
	if milestone != nil {
		if milestone.FusedVerification != "" {
			dto.FusedVerification = string(applications.NormalizeOutcomeVerification(applications.OutcomeVerification(milestone.FusedVerification)))
		}
		dto.Disputed = milestone.Disputed
	}
	// Email evidence (including seeker corrections of email-detected
	// outcomes) carries only these derived metadata fields. Parse them
	// explicitly instead of passing through the ledger Data blob so future
	// additions cannot accidentally leak into the candidate tracker.
	if verification == string(applications.VerificationEmailDetected) ||
		verification == string(applications.VerificationEmailConfirmed) ||
		r.EventType == string(applications.OutcomeEventCorrection) {
		var data struct {
			Kind       string   `json:"kind"`
			SignalID   string   `json:"signal_id"`
			Confidence *float64 `json:"confidence"`
		}
		if len(r.Data) > 0 && json.Unmarshal(r.Data, &data) == nil {
			dto.SignalID = data.SignalID
			dto.SignalKind = data.Kind
			dto.Confidence = data.Confidence
		}
	}
	return dto
}

// inferredOutcomeVerification is the fallback when no ledger projection exists
// (for example an older row before the outcome pipeline was wired). It never
// guesses email evidence.
func inferredOutcomeVerification(a *applications.Application, source applications.Source, confirmed bool, stage string) string {
	if source == applications.SourceStawiHire && stage == string(applications.SeekerHired) &&
		a.Status == applications.StatusAccepted {
		return string(applications.VerificationATSReported)
	}
	if source == applications.SourceExternal && confirmed &&
		applications.IsTerminalSeekerStage(applications.SeekerStage(stage)) {
		return string(applications.VerificationCandidateReported)
	}
	return ""
}

func toTrackerApplicationDTO(a *applications.Application, outcome *applications.OutcomeState) trackerApplicationDTO {
	source := applications.Source(a.Source)
	if !source.Valid() {
		source = applications.SourceExternal
	}
	confirmed := source == applications.SourceStawiHire || a.SubmissionConfirmedAt != nil || a.SubmittedAt != nil
	state := "opened"
	if confirmed {
		state = "confirmed"
	}
	stage := ""
	if confirmed {
		stage = string(applications.CanonicalTrackerStage(a.SeekerStage, a.Status))
	}
	provenance := "opened"
	stageProvenance := ""
	if confirmed {
		if source == applications.SourceStawiHire {
			provenance = "stawi_hire_platform"
			stageProvenance = "stawi_hire_platform"
			if _, ok := applications.CanonicalSeekerStage(a.SeekerStage); ok {
				provenance = "candidate_update"
				stageProvenance = "candidate_update"
			}
		} else {
			provenance = "candidate"
			stageProvenance = "candidate"
		}
	}
	outcomeValue := ""
	outcomeVerified := ""
	outcomeSource := ""
	if outcome != nil && outcome.ApplicationID == a.ApplicationID {
		outcomeValue = string(outcome.CurrentOutcome)
		outcomeVerified = string(applications.NormalizeOutcomeVerification(outcome.Verification))
		outcomeSource = outcome.Source
	}
	if outcomeVerified == "" {
		outcomeVerified = inferredOutcomeVerification(a, source, confirmed, stage)
	}
	appliedAt := a.SubmittedAt
	if confirmed && appliedAt == nil {
		t := a.CreatedAt
		appliedAt = &t
	}
	dto := trackerApplicationDTO{
		ApplicationID:       a.ApplicationID,
		OpportunityID:       a.OpportunityID,
		Source:              string(source),
		SourceLabel:         source.Label(),
		SourceRef:           a.SourceRef,
		JobTitle:            a.JobTitle,
		Employer:            a.EmployerName,
		JobURL:              a.JobURL,
		JobSource:           a.JobSource,
		Stage:               stage,
		SubmissionConfirmed: confirmed,
		SubmissionState:     state,
		OpenedAt:            a.CreatedAt,
		LastUpdateAt:        a.UpdatedAt,
		LastEmployerEventAt: a.LastEmployerEventAt,
		ConfirmedAt:         a.SubmissionConfirmedAt,
		Channel:             a.Channel,
		Provenance:          provenance,
		StageProvenance:     stageProvenance,
		Outcome:             outcomeValue,
		OutcomeVerification: outcomeVerified,
		OutcomeSource:       outcomeSource,
	}
	if outcome != nil && outcome.ApplicationID == a.ApplicationID {
		dto.OutcomeDisputed = outcome.Disputed
		dto.OutcomeConflict = outcome.ConflictReason
		dto.OutcomeProvisional = outcome.Provisional
	}
	if confirmed {
		dto.AppliedAt = appliedAt
	}
	if a.SubmissionConfirmedAt != nil {
		dto.ConfirmedAt = a.SubmissionConfirmedAt
	}
	if dto.JobTitle == "" {
		dto.JobTitle = "(untitled job)"
	}
	if a.Metadata != nil {
		if v, ok := a.Metadata["deadline"].(string); ok {
			if parsed, pErr := time.Parse(time.RFC3339, strings.TrimSpace(v)); pErr == nil {
				t := parsed.UTC()
				dto.Deadline = &t
			}
		}
		if v, ok := a.Metadata["job_closed"].(bool); ok {
			dto.JobClosed = v
		}
		if v, ok := a.Metadata["job_closed_at"].(string); ok {
			dto.JobClosedAt = v
		}
		if v, ok := a.Metadata["job_closed_reason"].(string); ok {
			dto.JobClosedReason = v
		}
		if v, ok := a.Metadata["next_step"].(string); ok {
			dto.NextStep = v
		}
	}
	return dto
}

type trackerEventDTO struct {
	EventID    string         `json:"event_id"`
	OccurredAt time.Time      `json:"occurred_at"`
	Kind       string         `json:"kind"`
	Actor      string         `json:"actor"`
	Data       map[string]any `json:"data,omitempty"`
}

type trackerNoteDTO struct {
	NoteID    string    `json:"note_id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type trackerReminderDTO struct {
	ReminderID     string     `json:"reminder_id"`
	DueAt          time.Time  `json:"due_at"`
	Status         string     `json:"status"`
	Kind           string     `json:"kind"`
	InterviewID    string     `json:"interview_id,omitempty"`
	Note           string     `json:"note,omitempty"`
	SnoozedUntil   *time.Time `json:"snoozed_until,omitempty"`
	LastNotifiedAt *time.Time `json:"last_notified_at,omitempty"`
	StopReason     string     `json:"stop_reason,omitempty"`
	OptInSource    string     `json:"opt_in_source,omitempty"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

func toTrackerReminderDTO(rr *applications.Reminder) trackerReminderDTO {
	kind := string(rr.Kind)
	if kind == "" {
		kind = string(applications.ReminderKindFollowup)
	}
	return trackerReminderDTO{
		ReminderID: rr.ReminderID, DueAt: rr.DueAt, Status: string(rr.Status), Kind: kind,
		InterviewID: rr.InterviewID, Note: rr.Note, SnoozedUntil: rr.SnoozedUntil,
		LastNotifiedAt: rr.LastNotifiedAt, StopReason: rr.StopReason, OptInSource: rr.OptInSource,
		CompletedAt: rr.CompletedAt,
	}
}

func (d *TrackerDeps) syncHireApplications(ctx context.Context, candidateID string) {
	if d == nil || d.HireApplications == nil || d.Store == nil {
		return
	}
	rows, _, err := d.HireApplications.List(ctx, candidateID)
	if err != nil {
		// Stawi Hire being unreachable must not hide the candidate's local
		// tracker records (graceful degradation; last synced state remains).
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Warn("me/applications: Stawi Hire milestone sync unavailable")
		return
	}
	// One candidate-application record per candidate-job pair: if Stawi Hire
	// has more than one historical application for the same job, prefer the
	// active one, else the most recently updated.
	byJob := map[string]account.OnSiteApplication{}
	rank := func(a account.OnSiteApplication) (int, time.Time) {
		active := 0
		if strings.EqualFold(a.Status, "active") {
			active = 1
		}
		var latest time.Time
		if a.AppliedAt != nil {
			latest = *a.AppliedAt
		}
		if a.LastChangeAt != nil && a.LastChangeAt.After(latest) {
			latest = *a.LastChangeAt
		}
		return active, latest
	}
	for _, row := range rows {
		if strings.TrimSpace(row.JobID) == "" || strings.TrimSpace(row.ID) == "" {
			continue
		}
		cur, ok := byJob[row.JobID]
		if !ok {
			byJob[row.JobID] = row
			continue
		}
		ca, cl := rank(cur)
		ra, rl := rank(row)
		if ra > ca || (ra == ca && rl.After(cl)) {
			byJob[row.JobID] = row
		}
	}
	for _, row := range byJob {
		var created, updated time.Time
		if row.AppliedAt != nil {
			created = *row.AppliedAt
		}
		if row.LastChangeAt != nil {
			updated = *row.LastChangeAt
		}
		if updated.IsZero() {
			updated = created
		}
		synced, changed, err := d.Store.SyncHireApplication(ctx, candidateID, applications.HireApplicationSync{
			ApplicationID: row.ID,
			JobID:         row.JobID,
			JobTitle:      row.JobTitle,
			EmployerName:  row.Employer,
			Stage:         row.Stage,
			Status:        row.Status,
			CreatedAt:     created,
			UpdatedAt:     updated,
		})
		if err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).WithField("hire_application_id", row.ID).
				Warn("me/applications: sync Stawi Hire application failed")
			continue
		}
		if changed && synced != nil {
			d.writeEvent(ctx, applications.EventKindEmployerMilestone, synced, applications.ActorSystem, map[string]any{
				"source": "stawi_hire_platform", "stage": applications.CanonicalTrackerStage(synced.SeekerStage, synced.Status),
				"status": string(synced.Status), "employer_stage": row.Stage, "employer_status": row.Status,
			})
			// Record the employer-visible milestone as ATS-reported. The
			// mapping uses the employer stage/status, never employer notes.
			if stage, ok := applications.HireOutcome(row.Stage, row.Status); ok {
				at := updated
				if at.IsZero() {
					at = d.now()
				}
				dedupe := hireOutcomeDedupeKey(row, synced, string(stage), at)
				data := map[string]any{
					"source": "stawi_hire_platform", "employer_stage": row.Stage, "employer_status": row.Status,
				}
				if row.StageRevision > 0 {
					data["revision"] = row.StageRevision
				}
				d.recordOutcome(ctx, synced, applications.OutcomeEventEmployer, applications.Outcome(stage),
					applications.VerificationATSReported, applications.ActorSystem, at, dedupe, data)
			}
		}
		// A platform milestone beyond submitted (screening, interview, offer,
		// hired, rejected, withdrawn) is a response: stop pending follow-ups.
		if d.RemindersStore != nil && synced != nil &&
			synced.Status != applications.StatusNew && synced.Status != applications.StatusApplying && synced.Status != applications.StatusSubmitted {
			if n, cErr := d.RemindersStore.CancelPendingFollowups(ctx, synced.ApplicationID, "stage_changed:platform"); cErr == nil && n > 0 {
				d.writeEvent(ctx, applications.EventKindReminderCancelled, synced, applications.ActorSystem, map[string]any{"count": n, "reason": "stage_changed:platform"})
			}
		}
	}
}

// hireOutcomeDedupeKey returns the outcome-ledger key for a Stawi Hire
// milestone seen through the tracker pull fallback. When the ATS reports a
// stage revision, the key is identical to the stage stream's key (ATS
// application id + revision), so a later stream delivery or tracker read
// records nothing new. Older ATS responses without stage_revision keep the
// previous tracker key so repeated pulls still dedupe.
func hireOutcomeDedupeKey(row account.OnSiteApplication, synced *applications.Application, outcome string, at time.Time) string {
	if row.StageRevision > 0 {
		return eventsv1.ApplicationStageDedupeKey(row.ID, row.StageRevision)
	}
	appID := ""
	if synced != nil {
		appID = synced.ApplicationID
	}
	return "hire:" + appID + ":" + outcome + ":" + row.Stage + ":" + row.Status + ":" + at.UTC().Format(time.RFC3339Nano)
}

// TrackerListHandler serves GET /me/applications — the unified Stawi CV
// candidate application tracker (Stawi Hire + External in one list).
func TrackerListHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		if r.URL.Query().Get("refresh") == "" {
			deps.syncHireApplications(ctx, candidateID)
		}
		apps, err := deps.Store.ListTrackerByCandidate(ctx, candidateID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Error("me/applications: list failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "list_failed", "could not load your applications")
			return
		}
		states := map[string]applications.OutcomeState{}
		if deps.Outcomes != nil {
			if loaded, sErr := deps.Outcomes.ListStatesByCandidate(ctx, candidateID); sErr != nil {
				util.Log(ctx).WithError(sErr).WithField("candidate_id", candidateID).
					Warn("me/applications: list outcome states failed")
			} else {
				states = loaded
			}
		}
		sourceFilter := strings.TrimSpace(r.URL.Query().Get("source"))
		stageFilter := strings.TrimSpace(r.URL.Query().Get("stage"))
		items := make([]trackerApplicationDTO, 0, len(apps))
		for i := range apps {
			var state *applications.OutcomeState
			if st, ok := states[apps[i].ApplicationID]; ok && st.CandidateID == candidateID {
				state = &st
			}
			dto := toTrackerApplicationDTO(&apps[i], state)
			if sourceFilter != "" && dto.Source != sourceFilter {
				continue
			}
			if stageFilter != "" && dto.Stage != stageFilter {
				continue
			}
			items = append(items, dto)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Items []trackerApplicationDTO `json:"items"`
		}{Items: items})
	}
}

// TrackerDetailHandler serves GET /me/applications/{id} with timeline events
// and the candidate's own notes/reminders.
func TrackerDetailHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		id := strings.TrimSpace(r.PathValue("id"))
		app, err := deps.Store.GetByID(ctx, id)
		if errors.Is(err, applications.ErrNotFound) || (err == nil && app.CandidateID != candidateID) {
			httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "application not found")
			return
		}
		if err != nil {
			util.Log(ctx).WithError(err).Error("me/applications: detail failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "lookup_failed", "could not load the application")
			return
		}
		outcomeState := deps.outcomeStateFor(ctx, candidateID, app.ApplicationID)
		evidence := make([]trackerEvidenceDTO, 0)
		milestones := make([]trackerMilestoneDTO, 0)
		milestoneByOutcome := map[string]applications.OutcomeMilestoneRecord{}
		if deps.Outcomes != nil {
			if rows, mErr := deps.Outcomes.ListMilestonesByApplication(ctx, candidateID, app.ApplicationID); mErr != nil {
				util.Log(ctx).WithError(mErr).WithField("application_id", app.ApplicationID).
					Warn("me/applications: list outcome milestones failed")
			} else {
				for _, row := range rows {
					milestoneByOutcome[row.Outcome] = row
					milestones = append(milestones, toTrackerMilestoneDTO(row))
				}
			}
			if rows, oErr := deps.Outcomes.ListEventsByApplication(ctx, candidateID, app.ApplicationID, 100); oErr != nil {
				util.Log(ctx).WithError(oErr).WithField("application_id", app.ApplicationID).
					Warn("me/applications: list outcome evidence failed")
			} else {
				for _, row := range rows {
					var milestone *applications.OutcomeMilestoneRecord
					if m, ok := milestoneByOutcome[row.Outcome]; ok {
						copyM := m
						milestone = &copyM
					}
					evidence = append(evidence, toTrackerEvidenceDTO(row, milestone))
				}
			}
		}
		events := make([]trackerEventDTO, 0)
		if deps.EventLog != nil {
			if evts, evErr := deps.EventLog.ListByApplication(ctx, app.ApplicationID, 100); evErr == nil {
				for _, e := range evts {
					events = append(events, trackerEventDTO{EventID: e.EventID, OccurredAt: e.OccurredAt, Kind: string(e.Kind), Actor: string(e.Actor), Data: e.Data})
				}
			}
		}
		notes := make([]trackerNoteDTO, 0)
		if deps.NotesStore != nil {
			if rows, nErr := deps.NotesStore.ListByApplication(ctx, app.ApplicationID, 200); nErr == nil {
				for _, n := range rows {
					notes = append(notes, trackerNoteDTO{NoteID: n.NoteID, Body: n.Body, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
				}
			}
		}
		reminders := make([]trackerReminderDTO, 0)
		if deps.RemindersStore != nil {
			if rows, rErr := deps.RemindersStore.ListActiveByApplication(ctx, app.ApplicationID); rErr == nil {
				for i := range rows {
					reminders = append(reminders, toTrackerReminderDTO(&rows[i]))
				}
			}
		}
		interviews := make([]trackerInterviewDTO, 0)
		if deps.InterviewsStore != nil {
			if rows, iErr := deps.InterviewsStore.ListByApplication(ctx, app.ApplicationID); iErr == nil {
				for i := range rows {
					interviews = append(interviews, toTrackerInterviewDTO(&rows[i]))
				}
			}
		}
		drafts := make([]trackerDraftDTO, 0)
		if deps.DraftsStore != nil {
			if rows, dErr := deps.DraftsStore.ListByApplication(ctx, app.ApplicationID); dErr == nil {
				for i := range rows {
					drafts = append(drafts, toTrackerDraftDTO(&rows[i]))
				}
			}
		}
		var prep *trackerPrepDTO
		if deps.PrepsStore != nil {
			if p, pErr := deps.PrepsStore.LatestByApplication(ctx, app.ApplicationID); pErr == nil {
				conv := toTrackerPrepDTO(p)
				prep = &conv
			}
		}
		var offer *trackerOfferDTO
		if deps.OffersStore != nil {
			if o, oErr := deps.OffersStore.GetByApplication(ctx, app.ApplicationID); oErr == nil {
				conv := toTrackerOfferDTO(o)
				offer = &conv
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Application   trackerApplicationDTO `json:"application"`
			Events        []trackerEventDTO     `json:"events"`
			Evidence      []trackerEvidenceDTO  `json:"evidence"`
			Milestones    []trackerMilestoneDTO `json:"milestones"`
			Notes         []trackerNoteDTO      `json:"notes"`
			Reminders     []trackerReminderDTO  `json:"reminders"`
			Interviews    []trackerInterviewDTO `json:"interviews"`
			InterviewPrep *trackerPrepDTO       `json:"interview_prep,omitempty"`
			Offer         *trackerOfferDTO      `json:"offer,omitempty"`
			Drafts        []trackerDraftDTO     `json:"drafts"`
		}{Application: toTrackerApplicationDTO(app, outcomeState), Events: events, Evidence: evidence,
			Milestones: milestones, Notes: notes, Reminders: reminders, Interviews: interviews,
			InterviewPrep: prep, Offer: offer, Drafts: drafts})
	}
}

type createExternalReq struct {
	OpportunityID string `json:"opportunity_id"`
	JobTitle      string `json:"job_title"`
	Employer      string `json:"employer"`
	JobURL        string `json:"job_url"`
	JobSource     string `json:"job_source"`
	Channel       string `json:"channel"`
	Stage         string `json:"stage"`
	AppliedAt     string `json:"applied_at"`
	Deadline      string `json:"deadline"`
	Confirmed     *bool  `json:"confirmed"`
	Submitted     *bool  `json:"submitted"`
}

func parseOptionalDeadline(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, errors.New("deadline must be an RFC3339 time")
	}
	u := t.UTC()
	return &u, nil
}

func validateSnapshot(jobTitle, employer, jobURL, jobSource string) (string, string, string, string, error) {
	jobTitle = strings.TrimSpace(jobTitle)
	employer = strings.TrimSpace(employer)
	jobURL = strings.TrimSpace(jobURL)
	jobSource = strings.TrimSpace(jobSource)
	if jobTitle == "" {
		return "", "", "", "", errors.New("job_title is required")
	}
	if len([]rune(jobTitle)) > 200 {
		return "", "", "", "", errors.New("job_title is too long")
	}
	if len([]rune(employer)) > 200 {
		return "", "", "", "", errors.New("employer is too long")
	}
	if len([]rune(jobSource)) > 120 {
		return "", "", "", "", errors.New("job_source is too long")
	}
	if len(jobURL) > 2000 {
		return "", "", "", "", errors.New("job_url is too long")
	}
	if jobURL != "" {
		u, err := url.Parse(jobURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", "", "", errors.New("job_url must be an http(s) URL")
		}
	}
	return jobTitle, employer, jobURL, jobSource, nil
}

func parseAppliedAt(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, errors.New("applied_at must be an RFC3339 time")
	}
	return &t, nil
}

func trackerProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, applications.ErrInvalidStageUpdate):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", err.Error())
	case errors.Is(err, applications.ErrSubmissionNotConfirmed):
		httpmw.ProblemJSON(w, http.StatusConflict, "submission_not_confirmed", "Confirm you submitted this application before changing its stage.")
	case errors.Is(err, applications.ErrNotExternal):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "not_external", "This action is only for external applications.")
	case errors.Is(err, applications.ErrNotFound):
		httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "application not found")
	default:
		httpmw.ProblemJSON(w, http.StatusBadGateway, "application_failed", "could not save the application")
	}
}

// TrackerCreateExternalHandler serves POST /me/applications/external: a
// candidate manually adds an external job as opened or confirmed submitted.
func TrackerCreateExternalHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		var in createExternalReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		title, employer, jobURL, jobSource, err := validateSnapshot(in.JobTitle, in.Employer, in.JobURL, in.JobSource)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_application", err.Error())
			return
		}
		confirmed := false
		if in.Confirmed != nil {
			confirmed = *in.Confirmed
		} else if in.Submitted != nil {
			confirmed = *in.Submitted
		}
		stage := applications.SeekerStage("")
		if rawStage := strings.TrimSpace(in.Stage); rawStage != "" {
			if !confirmed {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "submission_not_confirmed", "Confirm you submitted this application before setting its stage.")
				return
			}
			canonical, ok := applications.CanonicalSeekerStage(rawStage)
			if !ok {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", "unknown application stage")
				return
			}
			stage = canonical
		}
		channel := applications.Channel(strings.TrimSpace(in.Channel))
		if channel != "" && !channel.Valid() {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_channel", "unknown application channel")
			return
		}
		appliedAt, err := parseAppliedAt(in.AppliedAt)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_applied_at", err.Error())
			return
		}
		deadline, err := parseOptionalDeadline(in.Deadline)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_deadline", err.Error())
			return
		}
		oppID := strings.TrimSpace(in.OpportunityID)
		if deadline == nil && oppID != "" {
			if job, jobErr := deps.Store.JobContext(ctx, oppID); jobErr == nil && job != nil && job.Deadline != nil {
				t := job.Deadline.UTC()
				deadline = &t
			}
		}
		if oppID != "" {
			if existing, getErr := deps.Store.GetByPair(ctx, candidateID, oppID); getErr == nil {
				// One candidate-application record per candidate-job pair.
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(deps.trackerAppDTO(ctx, candidateID, existing))
				return
			} else if !errors.Is(getErr, applications.ErrNotFound) {
				trackerProblem(w, getErr)
				return
			}
		}
		app, err := deps.Store.CreateExternal(ctx, applications.ExternalApplicationInput{
			ApplicationID: deps.newID(),
			CandidateID:   candidateID,
			OpportunityID: oppID,
			JobTitle:      title,
			EmployerName:  employer,
			JobURL:        jobURL,
			JobSource:     jobSource,
			Channel:       channel,
			Confirmed:     confirmed,
			Stage:         stage,
			AppliedAt:     appliedAt,
			Deadline:      deadline,
		})
		if err != nil {
			trackerProblem(w, err)
			return
		}
		deps.scheduleDeadlineReminder(ctx, app, deadline)
		deps.writeEvent(ctx, applications.EventKindCreated, app, applications.ActorUser, map[string]any{
			"source": "external", "submission_state": map[bool]string{true: "confirmed", false: "opened"}[confirmed],
		})
		if confirmed {
			deps.writeEvent(ctx, applications.EventKindSubmissionSucceeded, app, applications.ActorUser, map[string]any{"confirmed_by": "candidate"})
			occurred := deps.now()
			if appliedAt != nil {
				occurred = *appliedAt
			}
			deps.recordOutcome(ctx, app, applications.OutcomeEventApplied, applications.OutcomeApplied,
				applications.VerificationCandidateReported, applications.ActorUser, occurred,
				"applied:"+app.ApplicationID, map[string]any{"source": "external"})
		} else {
			deps.writeEvent(ctx, applications.EventKindSubmissionAttempted, app, applications.ActorUser, map[string]any{"opened_only": true})
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(deps.trackerAppDTO(ctx, candidateID, app))
	}
}

func loadOwnTrackerApp(w http.ResponseWriter, deps *TrackerDeps, ctx context.Context, candidateID, id string) (*applications.Application, bool) {
	app, err := deps.Store.GetByID(ctx, id)
	if errors.Is(err, applications.ErrNotFound) || (err == nil && app.CandidateID != candidateID) {
		httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "application not found")
		return nil, false
	}
	if err != nil {
		trackerProblem(w, err)
		return nil, false
	}
	return app, true
}

// TrackerConfirmHandler serves POST /me/applications/{id}/confirm. It is the
// explicit candidate confirmation that an external application was submitted;
// until then it stays labelled opened and cannot claim applied.
func TrackerConfirmHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		id := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, id)
		if !ok {
			return
		}
		if app.Source != string(applications.SourceExternal) {
			trackerProblem(w, applications.ErrNotExternal)
			return
		}
		var in struct {
			Stage     string `json:"stage"`
			AppliedAt string `json:"applied_at"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
		}
		var stage *applications.SeekerStage
		if raw := strings.TrimSpace(in.Stage); raw != "" {
			canonical, valid := applications.CanonicalSeekerStage(raw)
			if !valid {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", "unknown application stage")
				return
			}
			stage = &canonical
		}
		at, err := parseAppliedAt(in.AppliedAt)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_applied_at", err.Error())
			return
		}
		when := deps.now()
		if at != nil {
			when = *at
		}
		wasConfirmed := app.SubmissionConfirmedAt != nil || app.SubmittedAt != nil
		updated, err := deps.Store.ConfirmSubmission(ctx, candidateID, id, when, stage)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		if !wasConfirmed {
			deps.writeEvent(ctx, applications.EventKindSubmissionSucceeded, updated, applications.ActorUser, map[string]any{"confirmed_by": "candidate"})
			deps.recordOutcome(ctx, updated, applications.OutcomeEventApplied, applications.OutcomeApplied,
				applications.VerificationCandidateReported, applications.ActorUser, when,
				"applied:"+updated.ApplicationID, map[string]any{"confirmed_by": "candidate"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(deps.trackerAppDTO(ctx, candidateID, updated))
	}
}

type trackerPatchReq struct {
	Stage            *string `json:"stage"`
	Channel          *string `json:"channel"`
	ConfirmSubmitted bool    `json:"confirm_submitted"`
	AppliedAt        *string `json:"applied_at"`
	Deadline         *string `json:"deadline"`
	JobTitle         *string `json:"job_title"`
	Employer         *string `json:"employer"`
	JobURL           *string `json:"job_url"`
	JobSource        *string `json:"job_source"`
}

// TrackerPatchHandler serves PATCH /me/applications/{id}: correct stage or
// channel, confirm an external submission, or fix an external job snapshot.
func TrackerPatchHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			w.Header().Set("Allow", "PATCH")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PATCH")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		id := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, id)
		if !ok {
			return
		}
		var in trackerPatchReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		if app.Source != string(applications.SourceExternal) &&
			(in.JobTitle != nil || in.Employer != nil || in.JobURL != nil || in.JobSource != nil || in.Deadline != nil) {
			trackerProblem(w, applications.ErrNotExternal)
			return
		}
		if in.ConfirmSubmitted && app.Source != string(applications.SourceExternal) {
			trackerProblem(w, applications.ErrNotExternal)
			return
		}
		if in.JobTitle != nil || in.Employer != nil || in.JobURL != nil || in.JobSource != nil {
			title, employer, jobURL, jobSource := app.JobTitle, app.EmployerName, app.JobURL, app.JobSource
			if in.JobTitle != nil {
				title = *in.JobTitle
			}
			if in.Employer != nil {
				employer = *in.Employer
			}
			if in.JobURL != nil {
				jobURL = *in.JobURL
			}
			if in.JobSource != nil {
				jobSource = *in.JobSource
			}
			t, emp, u, src, err := validateSnapshot(title, employer, jobURL, jobSource)
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_application", err.Error())
				return
			}
			updated, err := deps.Store.UpdateExternalDetails(ctx, candidateID, id, applications.ExternalDetailsPatch{
				JobTitle: &t, EmployerName: &emp, JobURL: &u, JobSource: &src,
			})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			app = updated
		}
		if in.Deadline != nil {
			deadline, dErr := parseOptionalDeadline(*in.Deadline)
			if dErr != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_deadline", dErr.Error())
				return
			}
			updated, uErr := deps.Store.UpdateExternalDeadline(ctx, candidateID, id, deadline)
			if uErr != nil {
				trackerProblem(w, uErr)
				return
			}
			app = updated
			deps.scheduleDeadlineReminder(ctx, app, deadline)
		}
		wasConfirmed := app.SubmissionConfirmedAt != nil || app.SubmittedAt != nil
		if in.ConfirmSubmitted && !wasConfirmed {
			at, err := parseAppliedAt(derefString(in.AppliedAt))
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_applied_at", err.Error())
				return
			}
			when := deps.now()
			if at != nil {
				when = *at
			}
			updated, err := deps.Store.ConfirmSubmission(ctx, candidateID, id, when, nil)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			app = updated
			deps.writeEvent(ctx, applications.EventKindSubmissionSucceeded, app, applications.ActorUser, map[string]any{"confirmed_by": "candidate"})
			deps.recordOutcome(ctx, app, applications.OutcomeEventApplied, applications.OutcomeApplied,
				applications.VerificationCandidateReported, applications.ActorUser, when,
				"applied:"+app.ApplicationID, map[string]any{"confirmed_by": "candidate"})
		}
		var stage *applications.SeekerStage
		if in.Stage != nil {
			canonical, valid := applications.CanonicalSeekerStage(*in.Stage)
			if !valid {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", "unknown application stage")
				return
			}
			stage = &canonical
		}
		var channel *applications.Channel
		if in.Channel != nil {
			ch := applications.Channel(strings.TrimSpace(*in.Channel))
			if !ch.Valid() {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_channel", "unknown application channel")
				return
			}
			channel = &ch
		}
		if stage != nil || channel != nil {
			beforeStage := applications.CanonicalTrackerStage(app.SeekerStage, app.Status)
			update := applications.StageUpdate{Stage: stage, Channel: channel}
			res, err := deps.Store.SetStageByID(ctx, candidateID, id, update)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			if res.Updated {
				data := map[string]any{"stage": string(res.Stage)}
				if channel != nil {
					data["channel"] = string(res.Channel)
				}
				deps.writeEvent(ctx, applications.EventKindStateChanged, app, applications.ActorUser, data)
				if stage != nil && res.Stage != beforeStage {
					deps.recordStageOutcome(ctx, app, res.Stage, applications.ActorUser, deps.now())
				}
				if stage != nil && res.Stage != beforeStage && deps.RemindersStore != nil {
					if n, cErr := deps.RemindersStore.CancelPendingFollowups(ctx, app.ApplicationID, "stage_changed:"+string(res.Stage)); cErr == nil && n > 0 {
						deps.writeEvent(ctx, applications.EventKindReminderCancelled, app, applications.ActorUser, map[string]any{"count": n, "reason": "stage_changed:" + string(res.Stage)})
					}
				}
			}
		}
		fresh, err := deps.Store.GetByID(ctx, id)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(deps.trackerAppDTO(ctx, candidateID, fresh))
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func newTrackerID() string {
	// xid is already used for other candidate-side row ids.
	return applications.NewID()
}

func trackerAppConfirmed(a *applications.Application) bool {
	if a.Source == string(applications.SourceStawiHire) {
		return true
	}
	return a.SubmissionConfirmedAt != nil || a.SubmittedAt != nil
}

// TrackerNoteHandler serves POST /me/applications/{id}/notes,
// PATCH /me/applications/{id}/notes/{note_id} and DELETE .../{note_id}.
func TrackerNoteHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.NotesStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application notes unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		noteID := strings.TrimSpace(r.PathValue("note_id"))
		switch r.Method {
		case http.MethodPost:
			if noteID != "" {
				httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PATCH or DELETE")
				return
			}
			var in struct {
				Body string `json:"body"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			body := strings.TrimSpace(in.Body)
			if body == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note body is required")
				return
			}
			if len([]rune(body)) > 4000 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note is too long")
				return
			}
			n, err := deps.NotesStore.Create(ctx, applications.Note{NoteID: deps.newID(), ApplicationID: app.ApplicationID, Body: body})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindNoteAdded, app, applications.ActorUser, map[string]any{"note_id": n.NoteID})
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(trackerNoteDTO{NoteID: n.NoteID, Body: n.Body, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
		case http.MethodPatch:
			if noteID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "note_id_required", "note_id is required")
				return
			}
			cur, err := deps.NotesStore.Get(ctx, noteID)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "note_not_found", "note not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			var in struct {
				Body string `json:"body"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			body := strings.TrimSpace(in.Body)
			if body == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note body is required")
				return
			}
			if len([]rune(body)) > 4000 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note is too long")
				return
			}
			n, err := deps.NotesStore.Update(ctx, noteID, body)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindNoteEdited, app, applications.ActorUser, map[string]any{"note_id": noteID})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(trackerNoteDTO{NoteID: n.NoteID, Body: n.Body, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
		case http.MethodDelete:
			if noteID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "note_id_required", "note_id is required")
				return
			}
			cur, err := deps.NotesStore.Get(ctx, noteID)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "note_not_found", "note not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			if err := deps.NotesStore.SoftDelete(ctx, noteID); err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindNoteDeleted, app, applications.ActorUser, map[string]any{"note_id": noteID})
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "POST, PATCH, DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST, PATCH or DELETE")
		}
	}
}
