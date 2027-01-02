package applications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// Managed-plan workbench: the queue of active Managed subscribers and the
// staff-recorded applications/outcomes that fulfil the plan. Managed claims
// are read from the real subscription state on candidate_profiles
// (plan_id managed/pro + an entitled subscription tier); nothing here changes
// billing, renews a plan or prices anything.
//
// Staff-recorded applications are ordinary rows in the applications table so
// the seeker's tracker and the outcome ledger treat them like any other
// application. Actor attribution uses the existing Actor enum ("staff"), the
// append-only application_events timeline and outcome ledger, plus an
// explicit admin-only record (managed_app_records) holding the staff actor
// type/id and idempotency key so the internal staff profile id is not exposed
// in candidate-facing payloads or exports.

const (
	// ManagedQueueNeedsFulfilment lists active Managed subscribers with no
	// staff-recorded application yet.
	ManagedQueueNeedsFulfilment = "needs_fulfilment"
	// ManagedQueueFulfilled lists active Managed subscribers with at least
	// one staff-recorded application.
	ManagedQueueFulfilled = "fulfilled"
	// ManagedQueueAll lists every active Managed subscriber.
	ManagedQueueAll = "all"

	// ManagedSLATarget is the proposed automation exit: staff record an
	// application within 1 business day of the Managed subscription starting.
	// It is a measurement target for launch (not a hard gate) and is proposed
	// for review after launch. Age is measured from the current Managed
	// subscription start and shown in the queue.
	ManagedSLATarget = 24 * time.Hour

	defaultManagedQueueLimit = 100
	maxManagedQueueLimit     = 200
)

func managedCandidateKey(legacyID, profileID string) string {
	if p := strings.TrimSpace(profileID); p != "" {
		return p
	}
	return strings.TrimSpace(legacyID)
}

var (
	// ErrNotManaged means the candidate exists but is not an active Managed
	// subscriber under the real subscription/plan state.
	ErrNotManaged = errors.New("applications: candidate is not an active Managed subscriber")
	// ErrInvalidManagedQueue means the queue filter or paging is invalid.
	ErrInvalidManagedQueue = errors.New("applications: invalid managed queue request")
	// ErrInvalidManagedInput means a staff workbench request is invalid.
	ErrInvalidManagedInput = errors.New("applications: invalid managed workbench input")
)

// ManagedEligible reports whether a candidate profile is an active Managed
// subscriber. Legacy plan id "pro" maps to Managed, mirroring billing.
func ManagedEligible(planID, subscription string, periodEnd *time.Time, now time.Time) bool {
	plan, ok := billing.NormalizePlan(planID)
	if !ok || plan != billing.PlanManaged {
		return false
	}
	if !billing.Entitled(subscription) {
		return false
	}
	if periodEnd != nil && !periodEnd.After(now) {
		return false
	}
	return true
}

// ManagedSLAAge returns the elapsed time since managedSince (never negative)
// and whether it exceeds the proposed one-business-day target.
func ManagedSLAAge(now, managedSince time.Time) (time.Duration, bool) {
	if managedSince.IsZero() || !now.After(managedSince) {
		return 0, false
	}
	age := now.Sub(managedSince)
	return age, age > ManagedSLATarget
}

// ManagedActor is the explicit staff actor recorded for a workbench action.
type ManagedActor struct {
	Type       string    `json:"type"`
	ID         string    `json:"id"`
	RecordedAt time.Time `json:"recorded_at"`
}

// ManagedPlanState is the plan status/period the queue exposes.
type ManagedPlanState struct {
	ID                string     `json:"id"`
	Status            string     `json:"status"`
	PeriodEnd         *time.Time `json:"period_end,omitempty"`
	CancelAtPeriodEnd bool       `json:"cancel_at_period_end"`
}

// ManagedApplicationSummary is one tracked application linked to a Managed
// subscriber, with its current outcome from the outcome ledger.
type ManagedApplicationSummary struct {
	ApplicationID       string        `json:"application_id"`
	OpportunityID       string        `json:"opportunity_id"`
	JobTitle            string        `json:"job_title,omitempty"`
	EmployerName        string        `json:"employer_name,omitempty"`
	JobURL              string        `json:"job_url,omitempty"`
	JobSource           string        `json:"job_source,omitempty"`
	Channel             string        `json:"channel,omitempty"`
	Status              string        `json:"status"`
	Stage               string        `json:"stage"`
	Outcome             string        `json:"outcome,omitempty"`
	OutcomeVerification string        `json:"outcome_verification,omitempty"`
	SubmittedAt         *time.Time    `json:"submitted_at,omitempty"`
	CreatedAt           time.Time     `json:"created_at"`
	UpdatedAt           time.Time     `json:"updated_at"`
	RecordedBy          *ManagedActor `json:"recorded_by,omitempty"`
}

// ManagedApplicationProgress summarises a subscriber's application progress.
type ManagedApplicationProgress struct {
	Total         int                         `json:"total"`
	Active        int                         `json:"active"`
	Terminal      int                         `json:"terminal"`
	StaffRecorded int                         `json:"staff_recorded"`
	Applications  []ManagedApplicationSummary `json:"applications"`
}

// ManagedSubscriber is one active Managed subscriber in the workbench queue.
type ManagedSubscriber struct {
	CandidateID         string                     `json:"candidate_id"`
	ProfileID           string                     `json:"profile_id,omitempty"`
	DisplayName         string                     `json:"display_name,omitempty"`
	Plan                ManagedPlanState           `json:"plan"`
	ManagedSince        time.Time                  `json:"managed_since"`
	SLAAgeSeconds       int64                      `json:"sla_age_seconds"`
	SLATargetSeconds    int64                      `json:"sla_target_seconds"`
	SLAOverdue          bool                       `json:"sla_overdue"`
	Status              string                     `json:"status"`
	ApplicationProgress ManagedApplicationProgress `json:"application_progress"`
}

// ManagedQueueParams filters and pages the workbench queue.
type ManagedQueueParams struct {
	Status string
	Limit  int
	Offset int
}

// ManagedQueueResult is the queue page returned to the admin surface.
type ManagedQueueResult struct {
	Items       []ManagedSubscriber `json:"items"`
	Filter      string              `json:"filter"`
	Count       int                 `json:"count"`
	HasMore     bool                `json:"has_more"`
	GeneratedAt time.Time           `json:"generated_at"`
}

// StaffApplicationInput records a staff-made application for a Managed
// subscriber. CandidateKey is the candidate's tracker key (profile_id, or
// the legacy candidate id).
type StaffApplicationInput struct {
	CandidateKey   string
	ActorID        string
	IdempotencyKey string
	OpportunityID  string
	JobTitle       string
	EmployerName   string
	JobURL         string
	JobSource      string
	Channel        Channel
	AppliedAt      *time.Time
}

// StaffApplicationResult reports the application and actor recorded.
type StaffApplicationResult struct {
	ApplicationID string       `json:"application_id"`
	OpportunityID string       `json:"opportunity_id"`
	CandidateID   string       `json:"candidate_id"`
	Created       bool         `json:"created"`
	RecordedBy    ManagedActor `json:"recorded_by"`
}

// StaffOutcomeInput records a stage/outcome for one of a Managed subscriber's
// tracked applications.
type StaffOutcomeInput struct {
	CandidateKey   string
	ApplicationID  string
	ActorID        string
	Stage          SeekerStage
	OccurredAt     *time.Time
	IdempotencyKey string
}

// StaffOutcomeResult reports the stage/outcome and staff actor recorded.
type StaffOutcomeResult struct {
	ApplicationID string       `json:"application_id"`
	CandidateID   string       `json:"candidate_id"`
	Stage         string       `json:"stage"`
	Outcome       string       `json:"outcome"`
	Verification  string       `json:"verification"`
	Updated       bool         `json:"updated"`
	Recorded      bool         `json:"recorded"`
	RecordedBy    ManagedActor `json:"recorded_by"`
}

// ManagedStore owns Managed-plan queue reads and staff fulfilment writes.
type ManagedStore struct {
	db       *sql.DB
	outcomes *OutcomeStore
	now      func() time.Time
	newID    func() string
}

// NewManagedStore builds the workbench store. outcomes records staff work in
// the ordinary outcome ledger; nil skips ledger writes (tests only).
func NewManagedStore(db *sql.DB, outcomes *OutcomeStore) *ManagedStore {
	return &ManagedStore{db: db, outcomes: outcomes, now: time.Now, newID: NewID}
}

func (s *ManagedStore) clock() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *ManagedStore) id() string {
	if s != nil && s.newID != nil {
		return s.newID()
	}
	return NewID()
}

type managedSubscriberRow struct {
	legacyID     string
	profileID    string
	candidateKey string
	displayName  string
	planID       string
	subscription string
	periodEnd    *time.Time
	cancelAtEnd  bool
	managedSince time.Time
}

const managedCandidateKeyExpr = `COALESCE(NULLIF(cp.profile_id, ''), cp.id)`

const managedSinceExpr = `COALESCE(
  (SELECT COALESCE(c.activated_at, c.paid_at, c.created_at)
     FROM candidate_checkouts c
    WHERE c.status = 'paid'
      AND c.plan_id IN ('managed', 'pro')
      AND c.candidate_id IN (cp.id, COALESCE(cp.profile_id, ''))
      AND (
        (cp.subscription_id <> '' AND c.prompt_id = cp.subscription_id)
        OR (cp.billing_subscription_id <> '' AND c.billing_subscription_id = cp.billing_subscription_id)
      )
    ORDER BY COALESCE(c.activated_at, c.paid_at, c.created_at) ASC
    LIMIT 1),
  cp.created_at
)`

// ListQueue returns active Managed subscribers with their plan state,
// application progress and SLA age.
func (s *ManagedStore) ListQueue(ctx context.Context, p ManagedQueueParams) (ManagedQueueResult, error) {
	filter := strings.TrimSpace(strings.ToLower(p.Status))
	if filter == "" {
		filter = ManagedQueueNeedsFulfilment
	}
	if filter != ManagedQueueNeedsFulfilment && filter != ManagedQueueFulfilled && filter != ManagedQueueAll {
		return ManagedQueueResult{}, fmt.Errorf("%w: status must be needs_fulfilment, fulfilled or all", ErrInvalidManagedQueue)
	}
	limit := p.Limit
	if limit <= 0 {
		limit = defaultManagedQueueLimit
	}
	if limit > maxManagedQueueLimit {
		limit = maxManagedQueueLimit
	}
	if p.Offset < 0 {
		return ManagedQueueResult{}, fmt.Errorf("%w: offset must not be negative", ErrInvalidManagedQueue)
	}
	now := s.clock()
	args := []any{now}
	statusWhere := ""
	switch filter {
	case ManagedQueueNeedsFulfilment:
		statusWhere = ` AND NOT EXISTS (
  SELECT 1 FROM managed_app_records m
   WHERE m.candidate_id IN (cp.id, COALESCE(cp.profile_id, '')))`
	case ManagedQueueFulfilled:
		statusWhere = ` AND EXISTS (
  SELECT 1 FROM managed_app_records m
   WHERE m.candidate_id IN (cp.id, COALESCE(cp.profile_id, '')))`
	}
	args = append(args, limit+1, p.Offset)
	q := `
SELECT cp.id, COALESCE(cp.profile_id, ''), COALESCE(cp.name, ''),
       COALESCE(cp.plan_id, ''), COALESCE(cp.subscription, ''),
       cp.current_period_end, cp.cancel_at_period_end,
       ` + managedCandidateKeyExpr + ` AS candidate_id,
       ` + managedSinceExpr + ` AS managed_since
FROM candidate_profiles cp
WHERE cp.deleted_at IS NULL
  AND cp.plan_id IN ('managed', 'pro')
  AND cp.subscription IN ('paid', 'trial', 'active')
  AND (cp.current_period_end IS NULL OR cp.current_period_end > $1)` + statusWhere + `
ORDER BY managed_since ASC, candidate_id ASC
LIMIT $2 OFFSET $3`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return ManagedQueueResult{}, fmt.Errorf("applications: managed queue: %w", err)
	}
	defer func() { _ = rows.Close() }()

	subs := make([]ManagedSubscriber, 0, limit)
	rowKeys := make([][]string, 0, limit)
	for rows.Next() {
		var (
			legacyID, profileID, displayName, planID, subscription, candidateID string
			periodEnd                                                           sql.NullTime
			cancelAtEnd                                                         bool
			managedSince                                                        time.Time
		)
		if err := rows.Scan(&legacyID, &profileID, &displayName, &planID, &subscription,
			&periodEnd, &cancelAtEnd, &candidateID, &managedSince); err != nil {
			return ManagedQueueResult{}, fmt.Errorf("applications: managed queue scan: %w", err)
		}
		age, overdue := ManagedSLAAge(now, managedSince)
		item := ManagedSubscriber{
			CandidateID: candidateID,
			ProfileID:   profileID,
			DisplayName: displayName,
			Plan: ManagedPlanState{
				ID:                planID,
				Status:            subscription,
				PeriodEnd:         nullTimePtr(periodEnd),
				CancelAtPeriodEnd: cancelAtEnd,
			},
			ManagedSince:     managedSince.UTC(),
			SLAAgeSeconds:    int64(age / time.Second),
			SLATargetSeconds: int64(ManagedSLATarget / time.Second),
			SLAOverdue:       overdue,
			Status:           ManagedQueueNeedsFulfilment,
		}
		subs = append(subs, item)
		rowKeys = append(rowKeys, uniqueNonEmpty(candidateID, legacyID, profileID))
	}
	if err := rows.Err(); err != nil {
		return ManagedQueueResult{}, err
	}
	hasMore := len(subs) > limit
	if hasMore {
		subs = subs[:limit]
		rowKeys = rowKeys[:limit]
	}

	appsByKey, err := s.loadApplications(ctx, rowKeys)
	if err != nil {
		return ManagedQueueResult{}, err
	}
	for i := range subs {
		apps := appsByKey[subs[i].CandidateID]
		if apps == nil {
			// Legacy rows may key applications by the product candidate id.
			for _, k := range rowKeys[i] {
				if list := appsByKey[k]; len(list) > 0 {
					apps = list
					break
				}
			}
		}
		if apps == nil {
			apps = []ManagedApplicationSummary{}
		}
		progress := ManagedApplicationProgress{Applications: apps, Total: len(apps)}
		for _, a := range apps {
			if Status(a.Status).IsTerminal() {
				progress.Terminal++
			} else {
				progress.Active++
			}
			if a.RecordedBy != nil {
				progress.StaffRecorded++
			}
		}
		subs[i].ApplicationProgress = progress
		if progress.StaffRecorded > 0 {
			subs[i].Status = ManagedQueueFulfilled
		}
	}
	return ManagedQueueResult{
		Items: subs, Filter: filter, Count: len(subs), HasMore: hasMore, GeneratedAt: now,
	}, nil
}

func uniqueNonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func (s *ManagedStore) loadApplications(ctx context.Context, keysByRow [][]string) (map[string][]ManagedApplicationSummary, error) {
	out := map[string][]ManagedApplicationSummary{}
	all := make([]string, 0)
	seen := map[string]struct{}{}
	for _, keys := range keysByRow {
		for _, k := range keys {
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			all = append(all, k)
		}
	}
	if len(all) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(all))
	args := make([]any, len(all))
	for i, k := range all {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = k
	}
	q := `
SELECT a.candidate_id, a.application_id, a.opportunity_id,
       COALESCE(a.job_title, ''), COALESCE(a.employer_name, ''),
       COALESCE(a.job_url, ''), COALESCE(a.job_source, ''), COALESCE(a.channel, ''),
       a.status, COALESCE(a.seeker_stage, ''),
       a.submitted_at, a.created_at, a.updated_at,
       COALESCE(s.current_outcome, ''), COALESCE(s.verification, ''),
       COALESCE(m.actor_type, ''), COALESCE(m.actor_id, ''), m.recorded_at
FROM applications a
LEFT JOIN application_outcome_states s ON s.application_id = a.application_id
LEFT JOIN managed_app_records m ON m.application_id = a.application_id
WHERE a.candidate_id IN (` + strings.Join(placeholders, ",") + `)
ORDER BY COALESCE(a.submitted_at, a.created_at) DESC, a.application_id ASC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("applications: managed applications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			candidateID, applicationID, opportunityID          string
			jobTitle, employerName, jobURL, jobSource, channel string
			status, seekerStage, outcome, verification         string
			actorType, actorID                                 string
			submittedAt, recordedAt                            sql.NullTime
			createdAt, updatedAt                               time.Time
		)
		if err := rows.Scan(&candidateID, &applicationID, &opportunityID,
			&jobTitle, &employerName, &jobURL, &jobSource, &channel,
			&status, &seekerStage, &submittedAt, &createdAt, &updatedAt,
			&outcome, &verification, &actorType, &actorID, &recordedAt); err != nil {
			return nil, fmt.Errorf("applications: managed applications scan: %w", err)
		}
		st := Status(status)
		summary := ManagedApplicationSummary{
			ApplicationID:       applicationID,
			OpportunityID:       opportunityID,
			JobTitle:            jobTitle,
			EmployerName:        employerName,
			JobURL:              jobURL,
			JobSource:           jobSource,
			Channel:             channel,
			Status:              status,
			Stage:               string(CanonicalTrackerStage(seekerStage, st)),
			Outcome:             outcome,
			OutcomeVerification: verification,
			SubmittedAt:         nullTimePtr(submittedAt),
			CreatedAt:           createdAt,
			UpdatedAt:           updatedAt,
		}
		if actorType != "" || actorID != "" {
			actor := ManagedActor{Type: actorType, ID: actorID}
			if recordedAt.Valid {
				actor.RecordedAt = recordedAt.Time
			}
			summary.RecordedBy = &actor
		}
		out[candidateID] = append(out[candidateID], summary)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// resolveManagedSubscriber resolves a candidate key and verifies the real
// Managed subscription state.
func (s *ManagedStore) resolveManagedSubscriber(ctx context.Context, key string) (*managedSubscriberRow, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, ErrNotFound
	}
	now := s.clock()
	q := `
SELECT cp.id, COALESCE(cp.profile_id, ''), COALESCE(cp.name, ''),
       COALESCE(cp.plan_id, ''), COALESCE(cp.subscription, ''),
       cp.current_period_end, cp.cancel_at_period_end,
       ` + managedSinceExpr + ` AS managed_since
FROM candidate_profiles cp
WHERE cp.deleted_at IS NULL
  AND (cp.profile_id = $1 OR cp.id = $1)
ORDER BY CASE WHEN cp.profile_id = $1 THEN 0 ELSE 1 END
LIMIT 1`
	var (
		row          managedSubscriberRow
		periodEnd    sql.NullTime
		managedSince time.Time
	)
	err := s.db.QueryRowContext(ctx, q, key).Scan(
		&row.legacyID, &row.profileID, &row.displayName, &row.planID, &row.subscription,
		&periodEnd, &row.cancelAtEnd, &managedSince)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: resolve managed subscriber: %w", err)
	}
	row.periodEnd = nullTimePtr(periodEnd)
	row.candidateKey = managedCandidateKey(row.legacyID, row.profileID)
	row.managedSince = managedSince.UTC()
	if !ManagedEligible(row.planID, row.subscription, row.periodEnd, now) {
		return nil, ErrNotManaged
	}
	return &row, nil
}

// ValidateStaffApplicationInput checks a staff-recorded application request.
func ValidateStaffApplicationInput(in StaffApplicationInput) error {
	if strings.TrimSpace(in.ActorID) == "" {
		return fmt.Errorf("%w: staff actor id is required", ErrInvalidManagedInput)
	}
	if strings.TrimSpace(in.CandidateKey) == "" {
		return fmt.Errorf("%w: candidate_id is required", ErrInvalidManagedInput)
	}
	title := strings.TrimSpace(in.JobTitle)
	if title == "" {
		return fmt.Errorf("%w: job_title is required", ErrInvalidManagedInput)
	}
	if len([]rune(title)) > 200 {
		return fmt.Errorf("%w: job_title is too long", ErrInvalidManagedInput)
	}
	if len([]rune(strings.TrimSpace(in.EmployerName))) > 200 {
		return fmt.Errorf("%w: employer_name is too long", ErrInvalidManagedInput)
	}
	if len([]rune(strings.TrimSpace(in.JobSource))) > 120 {
		return fmt.Errorf("%w: job_source is too long", ErrInvalidManagedInput)
	}
	if len(in.JobURL) > 2000 {
		return fmt.Errorf("%w: job_url is too long", ErrInvalidManagedInput)
	}
	if raw := strings.TrimSpace(in.JobURL); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%w: job_url must be an http(s) URL", ErrInvalidManagedInput)
		}
	}
	if len(in.OpportunityID) > 255 {
		return fmt.Errorf("%w: opportunity_id is too long", ErrInvalidManagedInput)
	}
	if len(in.IdempotencyKey) > 200 {
		return fmt.Errorf("%w: idempotency key is too long", ErrInvalidManagedInput)
	}
	if in.Channel != "" && !in.Channel.Valid() {
		return fmt.Errorf("%w: unknown channel %q", ErrInvalidManagedInput, in.Channel)
	}
	return nil
}

// RecordStaffApplication records one staff-made application for an active
// Managed subscriber. It is idempotent on (candidate, opportunity) and on a
// supplied idempotency key; both return the already recorded application.
func (s *ManagedStore) RecordStaffApplication(ctx context.Context, in StaffApplicationInput) (StaffApplicationResult, error) {
	if err := ValidateStaffApplicationInput(in); err != nil {
		return StaffApplicationResult{}, err
	}
	sub, err := s.resolveManagedSubscriber(ctx, in.CandidateKey)
	if err != nil {
		return StaffApplicationResult{}, err
	}
	key := strings.TrimSpace(in.IdempotencyKey)
	if key != "" {
		rec, found, err := s.findRecordByIdempotencyKey(ctx, sub.candidateKey, key)
		if err != nil {
			return StaffApplicationResult{}, err
		}
		if found {
			return resultFromManagedRecord(rec, false), nil
		}
	}

	now := s.clock()
	appliedAt := now
	if in.AppliedAt != nil && !in.AppliedAt.IsZero() {
		appliedAt = in.AppliedAt.UTC()
	}
	appID := s.id()
	oppID := strings.TrimSpace(in.OpportunityID)
	if oppID == "" {
		oppID = "external:" + appID
	}
	channel := string(in.Channel)
	metadata := map[string]any{"method": "managed_staff", "managed": true, "external": true}
	if strings.TrimSpace(in.JobSource) != "" {
		metadata["job_source"] = strings.TrimSpace(in.JobSource)
	}
	matchID := "manual_" + appID
	created := false
	var storedAppID string
	fulfilmentID := s.id()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return StaffApplicationResult{}, fmt.Errorf("applications: managed application begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var returnedID string
	err = tx.QueryRowContext(ctx, `
INSERT INTO applications (
    application_id, candidate_id, opportunity_id, match_id,
    status, current_stage, seeker_stage, channel, source, source_ref,
    job_title, employer_name, job_url, job_source, metadata,
    submission_confirmed_at, submitted_at, last_employer_event_at, last_event_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb, $16, $17, $18, $19)
ON CONFLICT (candidate_id, opportunity_id) DO NOTHING
RETURNING application_id`,
		appID, sub.candidateKey, oppID, matchID,
		string(StatusSubmitted), "applied", string(SeekerApplied), channel,
		string(SourceExternal), "",
		strings.TrimSpace(in.JobTitle), strings.TrimSpace(in.EmployerName),
		strings.TrimSpace(in.JobURL), strings.TrimSpace(in.JobSource), mustEncodeJSON(metadata),
		appliedAt, appliedAt, nil, "",
	).Scan(&returnedID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// The candidate (or an earlier staff call) already tracks this
		// application: link the workbench record to the existing row, never
		// create a duplicate.
		existing, getErr := scanApplication(tx.QueryRowContext(ctx, `
SELECT `+applicationColumns+`
FROM applications a
WHERE a.candidate_id = $1 AND a.opportunity_id = $2`, sub.candidateKey, oppID))
		if getErr != nil {
			return StaffApplicationResult{}, fmt.Errorf("applications: fetch existing pair after conflict: %w", getErr)
		}
		storedAppID = existing.ApplicationID
	case err != nil:
		return StaffApplicationResult{}, fmt.Errorf("applications: create managed application: %w", err)
	default:
		created = true
		storedAppID = returnedID
	}

	res, err := tx.ExecContext(ctx, `
INSERT INTO managed_app_records
    (fulfilment_id, application_id, candidate_id, opportunity_id,
     idempotency_key, actor_type, actor_id, recorded_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT DO NOTHING`,
		fulfilmentID, storedAppID, sub.candidateKey, oppID,
		key, string(ActorStaff), strings.TrimSpace(in.ActorID), now)
	if err != nil {
		return StaffApplicationResult{}, fmt.Errorf("applications: record staff actor: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return StaffApplicationResult{}, fmt.Errorf("applications: record staff actor rows: %w", err)
	}
	if affected == 0 {
		_ = tx.Rollback()
		if key != "" {
			rec, found, findErr := s.findRecordByIdempotencyKey(ctx, sub.candidateKey, key)
			if findErr != nil {
				return StaffApplicationResult{}, findErr
			}
			if found {
				return resultFromManagedRecord(rec, false), nil
			}
		}
		rec, found, findErr := s.findRecordByApplicationID(ctx, storedAppID)
		if findErr != nil {
			return StaffApplicationResult{}, findErr
		}
		if found {
			return resultFromManagedRecord(rec, false), nil
		}
		return StaffApplicationResult{}, fmt.Errorf("applications: managed application record conflict")
	}

	if created {
		if err := writeEvent(ctx, tx, Event{
			EventID: s.id(), OccurredAt: now, ApplicationID: storedAppID,
			CandidateID: sub.candidateKey, Kind: EventKindCreated,
			FromStatus: "", ToStatus: StatusSubmitted, Actor: ActorStaff,
			Data: map[string]any{
				"method": "managed_staff", "managed": true, "stage": "applied",
				"actor_type": string(ActorStaff), "channel": channel,
			},
		}); err != nil {
			return StaffApplicationResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return StaffApplicationResult{}, fmt.Errorf("applications: commit managed application: %w", err)
	}

	if created && s.outcomes != nil {
		if _, err := s.outcomes.Record(ctx, OutcomeEventInput{
			CandidateID: sub.candidateKey, ApplicationID: storedAppID,
			EventType: OutcomeEventApplied, Outcome: OutcomeApplied,
			Verification: VerificationCandidateReported,
			Source:       SourceExternal, Channel: channel, JobSource: strings.TrimSpace(in.JobSource),
			Actor: ActorStaff, OccurredAt: appliedAt, AppliedAt: &appliedAt,
			DedupeKey: "applied:" + storedAppID,
			Data: map[string]any{
				"stage": "applied", "managed": true, "actor_type": string(ActorStaff),
			},
		}); err != nil {
			util.Log(ctx).WithError(err).WithField("application_id", storedAppID).
				Warn("applications: managed outcome record failed")
		}
	}
	return StaffApplicationResult{
		ApplicationID: storedAppID,
		OpportunityID: oppID,
		CandidateID:   sub.candidateKey,
		Created:       created,
		RecordedBy: ManagedActor{
			Type: string(ActorStaff), ID: strings.TrimSpace(in.ActorID), RecordedAt: now,
		},
	}, nil
}

// ValidateStaffOutcomeInput checks a staff-recorded outcome request.
func ValidateStaffOutcomeInput(in StaffOutcomeInput) (SeekerStage, error) {
	if strings.TrimSpace(in.ActorID) == "" {
		return "", fmt.Errorf("%w: staff actor id is required", ErrInvalidManagedInput)
	}
	if strings.TrimSpace(in.CandidateKey) == "" {
		return "", fmt.Errorf("%w: candidate_id is required", ErrInvalidManagedInput)
	}
	if strings.TrimSpace(in.ApplicationID) == "" {
		return "", fmt.Errorf("%w: application_id is required", ErrInvalidManagedInput)
	}
	if strings.TrimSpace(string(in.Stage)) == "" {
		return "", fmt.Errorf("%w: stage is required", ErrInvalidManagedInput)
	}
	canonical, ok := CanonicalSeekerStage(string(in.Stage))
	if !ok {
		return "", fmt.Errorf("%w: unknown stage %q", ErrInvalidManagedInput, in.Stage)
	}
	if len(in.IdempotencyKey) > 200 {
		return "", fmt.Errorf("%w: idempotency key is too long", ErrInvalidManagedInput)
	}
	return canonical, nil
}

// RecordStaffOutcome records a stage/outcome update for a Managed subscriber's
// tracked application through the existing application and outcome ledger
// paths, attributing it to staff.
func (s *ManagedStore) RecordStaffOutcome(ctx context.Context, in StaffOutcomeInput) (StaffOutcomeResult, error) {
	stage, err := ValidateStaffOutcomeInput(in)
	if err != nil {
		return StaffOutcomeResult{}, err
	}
	sub, err := s.resolveManagedSubscriber(ctx, in.CandidateKey)
	if err != nil {
		return StaffOutcomeResult{}, err
	}
	app, err := s.appForSubscriber(ctx, sub, strings.TrimSpace(in.ApplicationID))
	if err != nil {
		return StaffOutcomeResult{}, err
	}
	now := s.clock()
	at := now
	if in.OccurredAt != nil && !in.OccurredAt.IsZero() {
		at = in.OccurredAt.UTC()
	}
	stageRes, err := NewStore(s.db).SetStageByID(ctx, app.CandidateID, app.ApplicationID, StageUpdate{Stage: &stage})
	if err != nil {
		return StaffOutcomeResult{}, err
	}
	if stageRes.Updated {
		if err := writeEvent(ctx, s.db, Event{
			EventID: s.id(), OccurredAt: at, ApplicationID: app.ApplicationID,
			CandidateID: sub.candidateKey, Kind: EventKindStateChanged,
			FromStatus: app.Status, ToStatus: app.Status, Actor: ActorStaff,
			Data: map[string]any{
				"stage": string(stage), "managed": true, "actor_type": string(ActorStaff),
			},
		}); err != nil {
			util.Log(ctx).WithError(err).WithField("application_id", app.ApplicationID).
				Warn("applications: managed outcome event failed")
		}
	}
	outcome := Outcome(stage)
	verification := VerificationCandidateReported
	recorded := false
	if s.outcomes != nil {
		eventType := OutcomeEventStageChanged
		if outcome.Terminal() {
			eventType = OutcomeEventOutcome
		}
		dedupe := ""
		if key := strings.TrimSpace(in.IdempotencyKey); key != "" {
			dedupe = "managed_outcome:" + app.ApplicationID + ":" + key
		}
		// Staff-recorded outcomes use the existing candidate_reported level:
		// no employer/ATS confirmation is implied, and P0-05 owns any new
		// evidence levels. The actor and data mark the staff provenance.
		res, recErr := s.outcomes.Record(ctx, OutcomeEventInput{
			CandidateID: app.CandidateID, ApplicationID: app.ApplicationID,
			EventType: eventType, Outcome: outcome, Verification: verification,
			Source: Source(app.Source), Channel: app.Channel, JobSource: app.JobSource,
			Actor: ActorStaff, OccurredAt: at, AppliedAt: app.SubmittedAt,
			DedupeKey: dedupe,
			Data: map[string]any{
				"stage": string(stage), "managed": true, "actor_type": string(ActorStaff),
			},
		})
		if recErr != nil {
			util.Log(ctx).WithError(recErr).WithField("application_id", app.ApplicationID).
				Warn("applications: managed outcome record failed")
		} else {
			recorded = res.Recorded
		}
	}
	return StaffOutcomeResult{
		ApplicationID: app.ApplicationID,
		CandidateID:   sub.candidateKey,
		Stage:         string(stage),
		Outcome:       string(outcome),
		Verification:  string(verification),
		Updated:       stageRes.Updated || recorded,
		Recorded:      recorded,
		RecordedBy: ManagedActor{
			Type: string(ActorStaff), ID: strings.TrimSpace(in.ActorID), RecordedAt: now,
		},
	}, nil
}

func (s *ManagedStore) appForSubscriber(ctx context.Context, sub *managedSubscriberRow, applicationID string) (*Application, error) {
	app, err := NewStore(s.db).GetByID(ctx, applicationID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	for _, key := range []string{sub.candidateKey, sub.legacyID, sub.profileID} {
		if key != "" && app.CandidateID == key {
			return app, nil
		}
	}
	return nil, ErrNotFound
}

type managedRecordRow struct {
	fulfilmentID   string
	applicationID  string
	candidateID    string
	opportunityID  string
	idempotencyKey string
	actorType      string
	actorID        string
	recordedAt     time.Time
	createdAt      time.Time
}

func scanManagedRecord(row rowScanner) (*managedRecordRow, error) {
	var rec managedRecordRow
	if err := row.Scan(&rec.fulfilmentID, &rec.applicationID, &rec.candidateID,
		&rec.opportunityID, &rec.idempotencyKey, &rec.actorType, &rec.actorID,
		&rec.recordedAt, &rec.createdAt); err != nil {
		return nil, err
	}
	return &rec, nil
}

const managedRecordCols = `fulfilment_id, application_id, candidate_id, opportunity_id,
 idempotency_key, actor_type, actor_id, recorded_at, created_at`

func (s *ManagedStore) findRecordByIdempotencyKey(ctx context.Context, candidateKey, key string) (*managedRecordRow, bool, error) {
	if key == "" {
		return nil, false, nil
	}
	rec, err := scanManagedRecord(s.db.QueryRowContext(ctx, `
SELECT `+managedRecordCols+`
FROM managed_app_records
WHERE candidate_id = $1 AND idempotency_key = $2
LIMIT 1`, candidateKey, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("applications: find managed record by key: %w", err)
	}
	return rec, true, nil
}

func (s *ManagedStore) findRecordByApplicationID(ctx context.Context, applicationID string) (*managedRecordRow, bool, error) {
	rec, err := scanManagedRecord(s.db.QueryRowContext(ctx, `
SELECT `+managedRecordCols+`
FROM managed_app_records
WHERE application_id = $1
LIMIT 1`, applicationID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("applications: find managed record by application: %w", err)
	}
	return rec, true, nil
}

func resultFromManagedRecord(rec *managedRecordRow, created bool) StaffApplicationResult {
	return StaffApplicationResult{
		ApplicationID: rec.applicationID,
		OpportunityID: rec.opportunityID,
		CandidateID:   rec.candidateID,
		Created:       created,
		RecordedBy: ManagedActor{
			Type: rec.actorType, ID: rec.actorID, RecordedAt: rec.recordedAt,
		},
	}
}
