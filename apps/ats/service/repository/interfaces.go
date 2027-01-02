package repository

import (
	"context"
	"time"

	"github.com/pitabwire/frame/v3/datastore"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// Page is one keyset page request: rows with id < AfterID (all when
// empty), newest first, at most Limit.
type Page struct {
	AfterID string
	Limit   int
}

// JobRepository manages employer jobs.
type JobRepository interface {
	datastore.BaseRepository[*models.Job]
	ListByPartition(ctx context.Context, tenantID, partitionID, status string, page Page) ([]*models.Job, error)
	GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Job, error)
	CountByStatus(ctx context.Context, tenantID, partitionID, status string) (int64, error)
	// GetListed returns a job that is open and published to the public
	// board, in whichever employer partition owns it, or nil. It reads
	// across tenants: candidates apply from the public board (Hire jobs and
	// free posts alike).
	GetListed(ctx context.Context, id string) (*models.Job, error)
	// GetAnyPartition returns the job by id in whichever partition owns it
	// (job titles for a candidate's own applications), or nil.
	GetAnyPartition(ctx context.Context, ids []string) (map[string]*models.Job, error)
	// SaveListing updates fields of job (optimistically, on its version)
	// and records msg, the job's new public-listing state, in the same
	// transaction. ErrConflict when the job changed since it was read.
	SaveListing(ctx context.Context, job *models.Job, fields []string, msg *models.OutboxMessage) error
	// ListListed returns every open, published job in the partition: the
	// listings a company profile change refreshes.
	ListListed(ctx context.Context, tenantID, partitionID string) ([]*models.Job, error)
	// UpdateEmployerName updates the display employer of every job in the
	// partition after a company rename.
	UpdateEmployerName(ctx context.Context, tenantID, partitionID, name string) error
}

// ApplicationRepository manages pipeline applications.
type ApplicationRepository interface {
	datastore.BaseRepository[*models.Application]
	GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Application, error)
	GetActive(ctx context.Context, tenantID, partitionID, jobID, profileID string) (*models.Application, error)
	ListByJob(ctx context.Context, tenantID, partitionID, jobID, stage string, page Page) ([]*models.Application, error)
	CountByStatus(ctx context.Context, tenantID, partitionID, status string) (int64, error)
	// CreateWithEvent inserts the application and its first stage event in
	// one transaction. ErrConflict when the profile already has an active
	// application for the job.
	CreateWithEvent(ctx context.Context, a *models.Application, ev *models.StageEvent) error
	// CreateForCandidate is CreateWithEvent for a candidate applying to
	// another tenant's job: the rows are written in the job's partition
	// (a.TenantID / a.PartitionID), not the caller's.
	CreateForCandidate(ctx context.Context, a *models.Application, ev *models.StageEvent) error
	// GetActiveForCandidate is GetActive in the job's partition, for the
	// candidate apply path (a replay returns the existing application).
	GetActiveForCandidate(ctx context.Context, tenantID, partitionID, jobID, profileID string) (*models.Application, error)
	// Transition applies a stage change atomically: it updates fields of a
	// (optimistically, on the version a was read at), appends ev, when hire
	// is set records the hire outcome, and advances a.StageRevision. For an
	// application whose candidate applied or consented to discovery it also
	// writes the seeker-visible stage outbox row in the same transaction.
	// ErrConflict when a changed since it was read (a concurrent advance), so
	// no update is lost.
	Transition(ctx context.Context, a *models.Application, fields []string, ev *models.StageEvent, hire *models.HireOutcome) error
	// EraseCandidate withdraws and anonymises every application of
	// profileID in every partition, in one transaction: see
	// business.Service.DeleteMyApplications.
	EraseCandidate(ctx context.Context, profileID string, now time.Time) (CandidateErasure, error)
	// RecordCandidateApply stores the candidate's consent, note and source
	// on an application already in the pipeline (in the job's partition).
	RecordCandidateApply(ctx context.Context, a *models.Application) error
	// ListByProfileAllTenants lists a candidate's applications across every
	// employer they applied or consented to, newest first.
	ListByProfileAllTenants(ctx context.Context, profileID string, page Page) ([]*models.Application, error)
	// GetForCandidate is application id if it is profileID's own (one they
	// made or consented to), in any employer partition; nil otherwise.
	GetForCandidate(ctx context.Context, id, profileID string) (*models.Application, error)
	// CountByProfileSince counts applications a candidate created since t
	// across every employer (apply rate limit).
	CountByProfileSince(ctx context.Context, profileID string, since time.Time) (int64, error)
}

// StageEventRepository appends stage history.
type StageEventRepository interface {
	datastore.BaseRepository[*models.StageEvent]
}

// AvailabilityRepository manages interviewer windows.
type AvailabilityRepository interface {
	datastore.BaseRepository[*models.Availability]
	GetByProfile(ctx context.Context, tenantID, partitionID, profileID string) (*models.Availability, error)
	UpsertForProfile(ctx context.Context, a *models.Availability) error
	// ProfilesWithAvailability returns which of profileIDs have set
	// availability in the partition (interview panel members).
	ProfilesWithAvailability(ctx context.Context, tenantID, partitionID string, profileIDs []string) (map[string]bool, error)
}

// InterviewRepository manages interviews.
type InterviewRepository interface {
	datastore.BaseRepository[*models.Interview]
	GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Interview, error)
	ListByApplication(ctx context.Context, tenantID, partitionID, applicationID string, limit int) ([]*models.Interview, error)
	ListUpcoming(ctx context.Context, tenantID, partitionID string, from, to time.Time, limit int) ([]*models.Interview, error)
	ListScheduledBusy(ctx context.Context, tenantID, partitionID string, from, to time.Time) ([]*models.Interview, error)
	CountInRange(ctx context.Context, tenantID, partitionID string, from, to time.Time) (int64, error)
	// CancelProposed cancels the still-proposed interviews of the
	// application (applicationID) or of every application of the job
	// (jobID): their candidates can no longer book them.
	CancelProposed(ctx context.Context, tenantID, partitionID, applicationID, jobID string) (int64, error)
}

// HiredCandidateRow is one hire joined with its application and job, for
// the internal hire import endpoint.
type HiredCandidateRow struct {
	HireID        string
	PartitionID   string
	ApplicationID string
	JobID         string
	ProfileID     string
	JobTitle      string
	EmployerName  string
	BillingRef    string
	HiredAt       time.Time
}

// HireOutcomeRepository stores results-billing rows.
type HireOutcomeRepository interface {
	datastore.BaseRepository[*models.HireOutcome]
	GetByApplication(ctx context.Context, applicationID string) (*models.HireOutcome, error)
	ListHiresForPartitions(ctx context.Context, partitions []string) ([]HiredCandidateRow, error)
}

// OutboxRepository stores notification intents and supports drain.
type OutboxRepository interface {
	datastore.BaseRepository[*models.OutboxMessage]
	ListPending(ctx context.Context, limit int) ([]*models.OutboxMessage, error)
	// Claim leases up to limit deliverable rows (pending, or sending with an
	// expired lease) to one caller and counts the attempt. Concurrent
	// claimers never get the same row.
	Claim(ctx context.Context, limit int, lease time.Duration) ([]*models.OutboxMessage, error)
	// CreateClaimed inserts msg already leased to the caller (status
	// sending, one attempt), so a concurrent drain skips it.
	CreateClaimed(ctx context.Context, msg *models.OutboxMessage, lease time.Duration) error
	// CreateFor inserts msg in the partition msg names (TenantID and
	// PartitionID set), whoever the caller is: a candidate's apply writes
	// the email intent into the employer's partition.
	CreateFor(ctx context.Context, msg *models.OutboxMessage) error
	// Renew extends the caller's lease on one row; call it right before
	// delivering the row and skip the row on error (another sender
	// reclaimed it).
	Renew(ctx context.Context, id, claimToken string, lease time.Duration) error
	// MarkSent and MarkFailed release a row the caller holds (status
	// sending and its claim token); anything else is an error. A failed
	// row is retried after retryAfter.
	MarkSent(ctx context.Context, id, claimToken string) error
	MarkFailed(ctx context.Context, id, claimToken string, retryAfter time.Duration) error
}

// ApplicationStageOutboxRepository drains seeker-visible application stage
// changes from the transactional outbox with lease-based claims. Claims use
// conditional updates only (no row/advisory locks).
type ApplicationStageOutboxRepository interface {
	// Claim leases up to limit deliverable rows (pending due, or sending with
	// an expired lease) to one caller and counts the attempt.
	Claim(ctx context.Context, limit int, lease time.Duration) ([]*models.ApplicationStageOutbox, error)
	// Renew extends the caller's lease on one row; call it right before
	// publishing and skip the row on error (another sender reclaimed it).
	Renew(ctx context.Context, id, claimToken string, lease time.Duration) error
	// MarkSent and MarkFailed release a row the caller holds (status sending
	// and its claim token). A failed row retries after retryAfter and fails
	// once the attempt ceiling is reached.
	MarkSent(ctx context.Context, id, claimToken string) error
	MarkFailed(ctx context.Context, id, claimToken string, retryAfter time.Duration) error
}

// AiRunRepository stores AI audit rows.
type AiRunRepository interface {
	datastore.BaseRepository[*models.AiRun]
}

// IdempotencyRepository stores API idempotency keys for side-effecting RPCs.
type IdempotencyRepository interface {
	Get(ctx context.Context, scope, key, route string) (*models.IdempotencyRecord, error)
	// Claim records rec as in progress. It returns nil when this caller
	// claimed the key, or the existing record (in progress or completed)
	// when the key was already used. With takeOver, an unfinished claim of
	// the same request older than claimLease passes to this caller: only
	// for requests that settle their claim with their effect (KeyClaim).
	Claim(ctx context.Context, rec *models.IdempotencyRecord, takeOver bool) (*models.IdempotencyRecord, error)
	// Complete stores the response of a key rec still claims.
	Complete(ctx context.Context, rec *models.IdempotencyRecord) error
	// Release forgets a key rec still claims and that has no response.
	Release(ctx context.Context, rec *models.IdempotencyRecord) error
}
