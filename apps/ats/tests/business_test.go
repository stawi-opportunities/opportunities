package tests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

type BusinessSuite struct {
	ATSBaseTestSuite
}

func TestBusinessSuite(t *testing.T) {
	suite.Run(t, new(BusinessSuite))
}

func (s *BusinessSuite) TestCreateJobApplicationAdvanceHire_PartitionIsolation() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec := ClaimsContext(ctx, "tenant-a", "part-a", "recruiter-1")

	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{
		Title: "Backend", Description: "Go Postgres", Status: models.JobStatusOpen,
	})
	require.NoError(t, err)
	require.Equal(t, "tenant-a", j.TenantID)
	require.Equal(t, "part-a", j.PartitionID)

	a, err := deps.Svc.CreateApplication(rec, business.CreateApplicationInput{
		JobID: j.ID, ProfileID: "cand-1", Summary: "Go engineer",
	})
	require.NoError(t, err)
	require.Equal(t, models.StageApplied, a.Stage)

	_, err = deps.Svc.CreateApplication(rec, business.CreateApplicationInput{
		JobID: j.ID, ProfileID: "cand-1",
	})
	require.ErrorIs(t, err, models.ErrConflict)

	other := ClaimsContext(ctx, "tenant-a", "part-b", "recruiter-2")
	_, err = deps.Svc.GetJob(other, j.ID)
	require.ErrorIs(t, err, models.ErrNotFound)

	for _, st := range []string{models.StageScreen, models.StageInterview, models.StageOffer} {
		a, err = deps.Svc.Advance(rec, a.ID, st, "")
		require.NoError(t, err)
	}
	a, h, err := deps.Svc.Hire(rec, a.ID)
	require.NoError(t, err)
	require.Equal(t, models.AppStatusHired, a.Status)
	require.NotNil(t, h)
	require.Contains(t, h.BillingRef, "result_hire_")
	require.Contains(t, h.BillingRef, a.ID)

	// Idempotent hire
	_, h2, err := deps.Svc.Hire(rec, a.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, h2.ID)
}

func (s *BusinessSuite) TestInterviewSlotsBookAndOutbox() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec := ClaimsContext(ctx, "t1", "p1", "rec-1")

	_, err := deps.Svc.SetAvailability(rec, business.SetAvailabilityInput{
		Timezone: "UTC",
		Rules: []models.WeekRule{
			{Weekday: int(time.Monday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Tuesday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Wednesday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Thursday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Friday), Start: "09:00", End: "17:00"},
		},
	})
	require.NoError(t, err)

	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: "X", Status: models.JobStatusOpen})
	require.NoError(t, err)
	a, err := deps.Svc.CreateApplication(rec, business.CreateApplicationInput{JobID: j.ID, ProfileID: "c1"})
	require.NoError(t, err)

	iv, err := deps.Svc.ProposeInterview(rec, business.ProposeInterviewInput{
		ApplicationID: a.ID, DurationMin: 30, Panel: []string{"rec-1"},
	})
	require.NoError(t, err)

	slots, err := deps.Svc.ListSlots(rec, iv.ID)
	require.NoError(t, err)
	require.NotEmpty(t, slots)

	booked, err := deps.Svc.BookInterview(rec, business.BookInterviewInput{
		InterviewID: iv.ID, Start: slots[0].Start, End: slots[0].End,
	})
	require.NoError(t, err)
	require.Equal(t, models.InterviewScheduled, booked.Status)

	ics, err := deps.Svc.GetInterviewICS(rec, booked.ID)
	require.NoError(t, err)
	require.Contains(t, ics, "BEGIN:VCALENDAR")

	// Notification intent must land in outbox (no notification client in tests).
	pending, err := deps.Outbox.ListPending(t.Context(), 10)
	require.NoError(t, err)
	kinds := map[string]int{}
	for _, row := range pending {
		kinds[row.Kind]++
	}
	// The candidate is asked to pick a time, then told it is booked.
	require.Positive(t, kinds[models.OutboxKindInterviewProposed])
	require.Positive(t, kinds[models.OutboxKindInterviewScheduled])
}

// listingRows returns the job's listing outbox rows, oldest first.
func (s *BusinessSuite) listingRows(ctx context.Context, deps *Deps, jobID string) []eventsv1.EmployerListingV1 {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND idempotency_key LIKE ?", models.OutboxKindListing, "listing:"+jobID+":%").
		Order("created_at, id").Find(&rows).Error)
	out := make([]eventsv1.EmployerListingV1, 0, len(rows))
	for _, r := range rows {
		var l eventsv1.EmployerListingV1
		require.NoError(t, json.Unmarshal([]byte(r.PayloadJSON), &l))
		out = append(out, l)
	}
	return out
}

// H12/CloseJob: publishing, editing while listed, unpublishing and closing
// each record the listing's new state (with a rising revision) in the same
// transaction as the job, for the catalog to apply.
func (s *BusinessSuite) TestPublishJob_RecordsEveryListingChange() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec := ClaimsContext(ctx, "t1", "p1", "rec-1")
	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: "Pub", Description: "Role", EmployerName: "Acme"})
	require.NoError(t, err)
	require.Empty(t, s.listingRows(ctx, deps, j.ID), "a private draft is not on the board")

	j, err = deps.Svc.PublishJob(rec, j.ID)
	require.NoError(t, err)
	require.Equal(t, models.VisibilityPublished, j.Visibility)
	require.Equal(t, j.ID, j.OpportunityID, "the listing id is the job id")
	require.Equal(t, models.JobStatusOpen, j.Status)

	title := "Pub (remote)"
	_, err = deps.Svc.UpdateJob(rec, j.ID, business.UpdateJobInput{Title: &title})
	require.NoError(t, err)
	_, err = deps.Svc.UnpublishJob(rec, j.ID)
	require.NoError(t, err)
	_, err = deps.Svc.UnpublishJob(rec, j.ID)
	require.NoError(t, err, "unpublishing an unlisted job is a no-op")
	_, err = deps.Svc.PublishJob(rec, j.ID)
	require.NoError(t, err)
	closed, err := deps.Svc.CloseJob(rec, j.ID)
	require.NoError(t, err)
	require.Equal(t, models.VisibilityPrivate, closed.Visibility, "a closed job leaves the board")

	rows := s.listingRows(ctx, deps, j.ID)
	require.Len(t, rows, 5)
	want := []struct {
		listed bool
		reason string
		title  string
	}{
		{true, "", "Pub"}, {true, "", "Pub (remote)"}, {false, models.ListingReasonUnpublished, "Pub (remote)"},
		{true, "", "Pub (remote)"}, {false, models.ListingReasonClosed, "Pub (remote)"},
	}
	for i, w := range want {
		require.EqualValues(t, i+1, rows[i].Revision, "revisions rise by one per change")
		require.Equal(t, w.listed, rows[i].Listed, "row %d", i)
		require.Equal(t, w.reason, rows[i].Reason, "row %d", i)
		require.Equal(t, w.title, rows[i].Title, "row %d", i)
		require.Equal(t, "Acme", rows[i].EmployerName)
		require.Equal(t, "https://stawicv.test/jobs/{slug}/#apply", rows[i].ApplyURLTemplate)
		require.Equal(t, "t1", rows[i].TenantID)
	}
	_, err = deps.Svc.PublishJob(rec, j.ID)
	require.ErrorIs(t, err, models.ErrInvalid, "a closed job cannot be published")
}

func (s *BusinessSuite) TestTalent_OnlyConsentedCandidates() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec := ClaimsContext(ctx, "t1", "p1", "rec-1")
	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: "Eng", Status: models.JobStatusOpen})
	require.NoError(t, err)
	hits, err := deps.Svc.ListTalent(rec, j.ID, 5)
	require.NoError(t, err)
	require.Empty(t, hits)

	// A profile that never opted in cannot be added as Stawi talent.
	_, err = deps.Svc.AddTalent(rec, j.ID, models.TalentHit{ProfileID: "not-consented"})
	require.ErrorIs(t, err, models.ErrForbidden)

	deps.Talent.Consent("talent-1")
	hits, err = deps.Svc.ListTalent(rec, j.ID, 5)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	a, err := deps.Svc.AddTalent(rec, j.ID, hits[0])
	require.NoError(t, err)
	require.Equal(t, models.SourceStawiMatch, a.Source)
	require.NotNil(t, a.ConsentAt, "the consent is recorded on the application")
	require.Equal(t, business.TalentConsentStatement, a.ConsentText)
}

func (s *BusinessSuite) TestCandidateMyApplicationsAndBook() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec := ClaimsContext(ctx, "t1", "p1", "rec-1")
	cand := CandidateContext(ctx, "cand-profile")

	_, err := deps.Svc.SetAvailability(rec, business.SetAvailabilityInput{
		Timezone: "UTC",
		Rules: []models.WeekRule{
			{Weekday: int(time.Monday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Tuesday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Wednesday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Thursday), Start: "09:00", End: "17:00"},
			{Weekday: int(time.Friday), Start: "09:00", End: "17:00"},
		},
	})
	require.NoError(t, err)

	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: "CandRole", Status: models.JobStatusOpen})
	require.NoError(t, err)
	a, err := deps.Svc.CreateApplication(rec, business.CreateApplicationInput{
		JobID: j.ID, ProfileID: "cand-profile",
	})
	require.NoError(t, err)
	iv, err := deps.Svc.ProposeInterview(rec, business.ProposeInterviewInput{
		ApplicationID: a.ID, DurationMin: 30, Panel: []string{"rec-1"},
	})
	require.NoError(t, err)

	// H12: the candidate's own tenancy is not the employer's, yet they see
	// their application (ListMyApplications was tenant-filtered).
	// A profile a recruiter typed in (no consent) is not shown to its owner;
	// the consented apply path is covered in PipelineSuite.
	mine, _, err := deps.Svc.MyApplications(cand, 0, "")
	require.NoError(t, err)
	require.Empty(t, mine, "an application the candidate never made is not theirs to see")

	// The candidate cannot read the employer's interviews.
	_, err = deps.Svc.ListSlots(cand, iv.ID)
	require.ErrorIs(t, err, models.ErrNotFound)

	slots, err := deps.Svc.ListSlots(rec, iv.ID)
	require.NoError(t, err)
	require.NotEmpty(t, slots)
	booked, err := deps.Svc.BookInterview(rec, business.BookInterviewInput{
		InterviewID: iv.ID, Start: slots[0].Start, End: slots[0].End,
	})
	require.NoError(t, err)
	require.Equal(t, models.InterviewScheduled, booked.Status)
}
