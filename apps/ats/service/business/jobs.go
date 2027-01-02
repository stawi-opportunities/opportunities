package business

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/pagetoken"
)

// Field limits for employer-authored job content.
const (
	maxTitleLen       = 200
	maxDescriptionLen = 20000
	maxLocationLen    = 200
	maxEmployerLen    = 200
)

// CreateJobInput is validated job create.
type CreateJobInput struct {
	Title, Description, Location, EmployerName, Status string
}

func validateJobText(title, description, location, employer string) error {
	switch {
	case strings.TrimSpace(title) == "":
		return fmt.Errorf("%w: title required", models.ErrInvalid)
	case len([]rune(title)) > maxTitleLen:
		return fmt.Errorf("%w: title over %d characters", models.ErrInvalid, maxTitleLen)
	case len([]rune(description)) > maxDescriptionLen:
		return fmt.Errorf("%w: description over %d characters", models.ErrInvalid, maxDescriptionLen)
	case len([]rune(location)) > maxLocationLen:
		return fmt.Errorf("%w: location over %d characters", models.ErrInvalid, maxLocationLen)
	case len([]rune(employer)) > maxEmployerLen:
		return fmt.Errorf("%w: employer name over %d characters", models.ErrInvalid, maxEmployerLen)
	}
	return nil
}

func (s *Service) CreateJob(ctx context.Context, in CreateJobInput) (*models.Job, error) {
	if _, err := ScopeFromContext(ctx); err != nil {
		return nil, err
	}
	if WorkspaceKindFromContext(ctx) == models.WorkspaceKindPersonal {
		return nil, fmt.Errorf("%w: post a job from the Post a job page; create a company workspace to hire as a business", models.ErrPrecondition)
	}
	in.Title = strings.TrimSpace(in.Title)
	if name, ok := boundCompanyName(ctx); ok {
		in.EmployerName = name
	}
	if err := validateJobText(in.Title, in.Description, in.Location, in.EmployerName); err != nil {
		return nil, err
	}
	st := in.Status
	if st == "" {
		st = models.JobStatusDraft
	}
	if st != models.JobStatusDraft && st != models.JobStatusOpen {
		return nil, fmt.Errorf("%w: invalid status", models.ErrInvalid)
	}
	j := &models.Job{
		Title: in.Title, Description: in.Description, Location: in.Location,
		EmployerName: strings.TrimSpace(in.EmployerName),
		Status:       st, Visibility: models.VisibilityPrivate,
	}
	if err := s.Jobs.Create(ctx, j); err != nil {
		return nil, fmt.Errorf("ats: create job: %w", err)
	}
	return j, nil
}

// ListJobs returns one page of the partition's jobs, newest first, and the
// next page token ("" on the last page).
func (s *Service) ListJobs(ctx context.Context, status string, pageSize int32, pageToken string) ([]*models.Job, string, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, "", err
	}
	page, size, err := pageOf(pageSize, pageToken)
	if err != nil {
		return nil, "", err
	}
	rows, err := s.Jobs.ListByPartition(ctx, sc.TenantID, sc.PartitionID, status, page)
	if err != nil {
		return nil, "", err
	}
	keep, next := pagetoken.Next(ids(rows), size)
	return rows[:keep], next, nil
}

func (s *Service) GetJob(ctx context.Context, id string) (*models.Job, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.Jobs.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
	if err != nil {
		return nil, err
	}
	if j == nil {
		return nil, models.ErrNotFound
	}
	return j, nil
}

// UpdateJobInput patches mutable job fields.
type UpdateJobInput struct {
	Title, Description, Location, EmployerName, Status *string
}

// UpdateJob patches the job. When the job is on the public board, an edit
// is carried to the listing, and closing it (or moving it back to draft)
// takes it off the board.
func (s *Service) UpdateJob(ctx context.Context, id string, in UpdateJobInput) (*models.Job, error) {
	j, err := s.editableJob(ctx, id)
	if err != nil {
		return nil, err
	}
	fields := make([]string, 0, 5)
	if in.Title != nil {
		j.Title = strings.TrimSpace(*in.Title)
		fields = append(fields, "title")
	}
	if in.Description != nil {
		j.Description = *in.Description
		fields = append(fields, "description")
	}
	if in.Location != nil {
		j.Location = *in.Location
		fields = append(fields, "location")
	}
	if name, company := boundCompanyName(ctx); company {
		if name != "" && j.EmployerName != name {
			j.EmployerName = name
			fields = append(fields, "employer_name")
		}
	} else if in.EmployerName != nil {
		j.EmployerName = strings.TrimSpace(*in.EmployerName)
		fields = append(fields, "employer_name")
	}
	if err := validateJobText(j.Title, j.Description, j.Location, j.EmployerName); err != nil {
		return nil, err
	}
	if in.Status != nil {
		switch *in.Status {
		case models.JobStatusDraft, models.JobStatusOpen, models.JobStatusClosed:
			j.Status = *in.Status
			fields = append(fields, "status")
		default:
			return nil, fmt.Errorf("%w: invalid status", models.ErrInvalid)
		}
	}
	if len(fields) == 0 {
		return j, nil
	}
	reason := ""
	if j.Visibility == models.VisibilityPublished && j.Status != models.JobStatusOpen {
		// A published job that is no longer open leaves the board.
		j.Visibility = models.VisibilityPrivate
		fields = append(fields, "visibility")
		reason = models.ListingReasonClosed
		if j.Status == models.JobStatusDraft {
			reason = models.ListingReasonUnpublished
		}
	}
	if err := s.saveJob(ctx, j, fields, reason); err != nil {
		return nil, err
	}
	if j.Status == models.JobStatusClosed {
		s.cancelProposedInterviews(ctx, Scope{TenantID: j.TenantID, PartitionID: j.PartitionID}, "", j.ID)
	}
	return j, nil
}

// editableJob is job id when its content and listing are managed here: a
// free post (origin post) is edited, closed and renewed only through the
// post RPCs, which keep its review hold, expiry and public fields right.
// Its applicants are managed here like any job's.
func (s *Service) editableJob(ctx context.Context, id string) (*models.Job, error) {
	j, err := s.GetJob(ctx, id)
	if err != nil {
		return nil, err
	}
	if j.Origin == models.OriginPost {
		return nil, fmt.Errorf("%w: this is a free job post; edit, close or renew it on the Post a job page", models.ErrPrecondition)
	}
	return j, nil
}

// CloseJob closes the job to new applicants and takes it off the public
// board.
func (s *Service) CloseJob(ctx context.Context, id string) (*models.Job, error) {
	st := models.JobStatusClosed
	return s.UpdateJob(ctx, id, UpdateJobInput{Status: &st})
}

// PublishJob lists the job on the public Stawi CV board (an open job;
// publishing a draft opens it). Republishing refreshes the listing.
func (s *Service) PublishJob(ctx context.Context, id string) (*models.Job, error) {
	j, err := s.editableJob(ctx, id)
	if err != nil {
		return nil, err
	}
	if j.Status == models.JobStatusClosed {
		return nil, fmt.Errorf("%w: closed job", models.ErrInvalid)
	}
	now := time.Now().UTC()
	j.Visibility = models.VisibilityPublished
	// The listing's public id is the job id (see eventsv1.EmployerListingV1).
	j.OpportunityID = j.ID
	if j.PublishedAt == nil {
		j.PublishedAt = &now
	}
	fields := []string{"visibility", "opportunity_id", "published_at"}
	if j.Status == models.JobStatusDraft {
		j.Status = models.JobStatusOpen
		fields = append(fields, "status")
	}
	// Evaluate the company workspace's verification before the listing event
	// is built, so a qualifying employer's first listing carries the badge
	// (and a non-qualifying one never does). A failure leaves the listing
	// unverified rather than blocking publishing.
	var ws *models.Workspace
	verificationChanged := false
	if s.Workspaces != nil && s.Verifications != nil {
		if found, werr := s.Workspaces.GetByPartition(ctx, j.TenantID, j.PartitionID); werr != nil {
			util.Log(ctx).WithError(werr).WithField("job_id", j.ID).Warn("ats: workspace lookup for verification failed")
		} else if found != nil && !isPersonalWorkspace(found) {
			ws = found
			if _, changed, evalErr := s.evaluateWorkspaceVerification(ctx, found); evalErr != nil {
				util.Log(ctx).WithError(evalErr).WithField("workspace_id", found.ID).
					Warn("ats: employer verification evaluation failed on publish")
			} else {
				verificationChanged = changed
			}
		}
	}
	if err := s.saveJob(ctx, j, fields, ""); err != nil {
		return nil, err
	}
	if verificationChanged && ws != nil {
		if err := s.refreshListedJobsExcept(ctx, ws, j.ID); err != nil {
			util.Log(ctx).WithError(err).WithField("workspace_id", ws.ID).
				Warn("ats: other listed jobs not refreshed after verification change")
		}
	}
	return j, nil
}

// UnpublishJob takes the job off the public board; it stays open in the
// ATS. Unpublishing a job that is not listed changes nothing.
func (s *Service) UnpublishJob(ctx context.Context, id string) (*models.Job, error) {
	j, err := s.editableJob(ctx, id)
	if err != nil {
		return nil, err
	}
	if j.Visibility != models.VisibilityPublished {
		return j, nil
	}
	j.Visibility = models.VisibilityPrivate
	if err := s.saveJob(ctx, j, []string{"visibility"}, models.ListingReasonUnpublished); err != nil {
		return nil, err
	}
	return j, nil
}

// saveJob writes fields and, when the job is or was on the public board,
// the listing's new state in the same transaction (the outbox carries it
// to the catalog). unlistReason is set when this change takes the job off
// the board.
func (s *Service) saveJob(ctx context.Context, j *models.Job, fields []string, unlistReason string) error {
	listed := j.Visibility == models.VisibilityPublished && j.Status == models.JobStatusOpen
	var msg *models.OutboxMessage
	if listed || unlistReason != "" {
		j.ListingRevision++
		fields = append(fields, "listing_revision")
		var err error
		if msg, err = s.listingMessage(ctx, j, listed, unlistReason); err != nil {
			return err
		}
	}
	if err := s.Jobs.SaveListing(ctx, j, fields, msg); err != nil {
		if msg != nil {
			j.ListingRevision--
		}
		return fmt.Errorf("ats: save job: %w", err)
	}
	return nil
}

func (s *Service) listingMessage(ctx context.Context, j *models.Job, listed bool, reason string) (*models.OutboxMessage, error) {
	ev := eventsv1.EmployerListingV1{
		JobID: j.ID, TenantID: j.TenantID, PartitionID: j.PartitionID,
		Revision: j.ListingRevision, Listed: listed, Reason: reason,
		Title: j.Title, Description: j.Description, Location: j.Location,
		EmployerName:     j.EmployerName,
		ApplyURLTemplate: s.applyURLTemplate(),
	}
	if company := s.listingCompany(ctx, j); company != nil {
		if company.Name != "" {
			ev.EmployerName = company.Name
		}
		ev.Company = &eventsv1.CompanyListingV1{
			ProfileID: company.ProfileID, LogoURL: company.LogoURL,
			Description: company.Description, Website: company.Website,
			Industry: company.Industry, Country: company.Country, City: company.City,
			Verified: company.Verified,
		}
	}
	if j.PublishedAt != nil {
		ev.PublishedAt = j.PublishedAt.UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("ats: encode listing: %w", err)
	}
	return &models.OutboxMessage{
		Kind:           models.OutboxKindListing,
		PayloadJSON:    string(raw),
		Status:         models.OutboxPending,
		IdempotencyKey: "listing:" + j.ID + ":" + strconv.FormatInt(j.ListingRevision, 10),
	}, nil
}

// applyURLTemplate is the public listing's apply link: the job's page on
// the site, at its apply section ("{slug}" is filled in by the catalog).
func (s *Service) applyURLTemplate() string {
	return strings.TrimRight(s.SiteBaseURL, "/") + "/jobs/{slug}/#apply"
}

func pageOf(pageSize int32, token string) (repository.Page, int, error) {
	after, err := pagetoken.Decode(token)
	if err != nil {
		return repository.Page{}, 0, fmt.Errorf("%w: %w", models.ErrInvalid, err)
	}
	size := pagetoken.Size(pageSize)
	return repository.Page{AfterID: after, Limit: size + 1}, size, nil
}

func ids[T interface{ GetID() string }](rows []T) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.GetID()
	}
	return out
}

// boundCompanyName returns the bound workspace's display name when the call
// runs in a company workspace. A company job's employer is always its
// workspace/company profile name, never free text supplied on the job;
// direct service calls with no bound workspace (tests, internal) keep the
// supplied employer name.
func boundCompanyName(ctx context.Context) (name string, company bool) {
	if WorkspaceIDFromContext(ctx) == "" || WorkspaceKindFromContext(ctx) == models.WorkspaceKindPersonal {
		return "", false
	}
	return WorkspaceNameFromContext(ctx), true
}
