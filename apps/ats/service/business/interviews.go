package business

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// Interview field limits.
const (
	MaxPanelSize      = 10
	MaxInterviewMin   = 8 * 60
	maxInterviewType  = 40
	maxLocationLength = 500
	maxVideoURLLength = 2048
)

// ProposeInterviewInput creates a proposed interview.
type ProposeInterviewInput struct {
	ApplicationID, Type, Location, VideoURL string
	DurationMin                             int
	Panel                                   []string
}

// ProposeInterview proposes an interview for an application. Every panel
// member must be the caller or a member of the partition who has set
// interview availability here; the video link must be an https URL and
// the location plain text.
func (s *Service) ProposeInterview(ctx context.Context, in ProposeInterviewInput) (*models.Interview, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	app, err := s.GetApplication(ctx, in.ApplicationID)
	if err != nil {
		return nil, err
	}
	if err := validateInterviewText(in); err != nil {
		return nil, err
	}
	panel, err := s.validatePanel(ctx, sc, in.Panel)
	if err != nil {
		return nil, err
	}
	dur := in.DurationMin
	if dur <= 0 {
		if d, err := s.AI.SuggestDurationMin(ctx, nil); err == nil && d > 0 {
			dur = d
		} else {
			dur = 30
		}
	}
	if dur > MaxInterviewMin {
		return nil, fmt.Errorf("%w: duration over %d minutes", models.ErrInvalid, MaxInterviewMin)
	}
	pj, err := json.Marshal(panel)
	if err != nil {
		return nil, fmt.Errorf("ats: encode panel: %w", err)
	}
	typ := strings.TrimSpace(in.Type)
	if typ == "" {
		typ = "general"
	}
	iv := &models.Interview{
		ApplicationID: in.ApplicationID, Type: typ, DurationMin: dur,
		PanelJSON: string(pj), Status: models.InterviewProposed,
		Location: strings.TrimSpace(in.Location), VideoURL: strings.TrimSpace(in.VideoURL),
	}
	if err := s.Interviews.Create(ctx, iv); err != nil {
		return nil, fmt.Errorf("ats: create interview: %w", err)
	}
	// The candidate is asked to pick a time (the interview is proposed
	// either way; a failed enqueue is logged, as for the booked email).
	if err := s.Notify.EnqueueInterviewProposed(ctx, iv, app, s.jobOf(ctx, sc, app.JobID)); err != nil {
		util.Log(ctx).WithError(err).WithField("interview_id", iv.ID).Error("ats: interview proposal email not recorded")
	}
	return iv, nil
}

func validateInterviewText(in ProposeInterviewInput) error {
	if len([]rune(in.Type)) > maxInterviewType {
		return fmt.Errorf("%w: type over %d characters", models.ErrInvalid, maxInterviewType)
	}
	if loc := strings.TrimSpace(in.Location); loc != "" {
		if len([]rune(loc)) > maxLocationLength {
			return fmt.Errorf("%w: location over %d characters", models.ErrInvalid, maxLocationLength)
		}
		if strings.IndexFunc(loc, unicode.IsControl) >= 0 {
			return fmt.Errorf("%w: location must be plain text on one line", models.ErrInvalid)
		}
	}
	if v := strings.TrimSpace(in.VideoURL); v != "" {
		if err := ValidateVideoURL(v); err != nil {
			return err
		}
	}
	return nil
}

// ValidateVideoURL accepts an absolute https URL with a host and no
// credentials, at most maxVideoURLLength long.
func ValidateVideoURL(raw string) error {
	if len(raw) > maxVideoURLLength || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.ContainsAny(raw, " \t") {
		return fmt.Errorf("%w: video_url is not a valid link", models.ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: video_url must be an https link", models.ErrInvalid)
	}
	return nil
}

// validatePanel returns the de-duplicated panel (the caller when empty).
// A member other than the caller must have set availability in this
// partition, which only a partition member with the availability
// permission can do: a recruiter cannot put an arbitrary profile, or
// another employer's interviewer, on a panel.
func (s *Service) validatePanel(ctx context.Context, sc Scope, requested []string) ([]string, error) {
	panel := make([]string, 0, len(requested))
	for _, p := range requested {
		p = strings.TrimSpace(p)
		if p != "" && !slices.Contains(panel, p) {
			panel = append(panel, p)
		}
	}
	if len(panel) == 0 {
		return []string{sc.ProfileID}, nil
	}
	if len(panel) > MaxPanelSize {
		return nil, fmt.Errorf("%w: at most %d panel members", models.ErrInvalid, MaxPanelSize)
	}
	others := make([]string, 0, len(panel))
	for _, p := range panel {
		if p != sc.ProfileID {
			others = append(others, p)
		}
	}
	if len(others) == 0 {
		return panel, nil
	}
	known, err := s.Availability.ProfilesWithAvailability(ctx, sc.TenantID, sc.PartitionID, others)
	if err != nil {
		return nil, err
	}
	for _, p := range others {
		if !known[p] {
			return nil, fmt.Errorf("%w: panel member %s is not an interviewer in this workspace (they must set their availability first)", models.ErrInvalid, p)
		}
	}
	return panel, nil
}

func (s *Service) interviewInPartition(ctx context.Context, sc Scope, id string) (*models.Interview, error) {
	iv, err := s.Interviews.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
	if err != nil {
		return nil, err
	}
	if iv == nil {
		return nil, models.ErrNotFound
	}
	return iv, nil
}

func panelOf(iv *models.Interview, fallback string) ([]string, error) {
	var panel []string
	if iv.PanelJSON != "" {
		if err := json.Unmarshal([]byte(iv.PanelJSON), &panel); err != nil {
			return nil, fmt.Errorf("ats: interview %s panel: %w", iv.ID, err)
		}
	}
	if len(panel) == 0 {
		if fallback == "" {
			return nil, fmt.Errorf("%w: interview %s has no panel", models.ErrInvalid, iv.ID)
		}
		panel = []string{fallback}
	}
	return panel, nil
}

func (s *Service) ListSlots(ctx context.Context, interviewID string) ([]models.Slot, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireCalendar(); err != nil {
		return nil, err
	}
	iv, err := s.interviewInPartition(ctx, sc, interviewID)
	if err != nil {
		return nil, err
	}
	return s.slotsFor(ctx, sc, iv, sc.ProfileID)
}

// slotsFor is the interview's open times; panelFallback stands in for an
// empty panel ("" when the caller is the candidate: then a panel is needed).
func (s *Service) slotsFor(ctx context.Context, sc Scope, iv *models.Interview, panelFallback string) ([]models.Slot, error) {
	panel, err := panelOf(iv, panelFallback)
	if err != nil {
		return nil, err
	}
	resIDs, err := s.Calendar.EnsurePanelResources(ctx, panel)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return s.Calendar.ListPanelSlots(ctx, resIDs, iv.DurationMin, now, now.AddDate(0, 0, s.SlotWindowDays))
}

// BookInterviewInput selects a slot.
type BookInterviewInput struct {
	InterviewID string
	Start, End  time.Time
}

// BookInterview reserves the slot for the whole panel in service_calendar
// (which serialises concurrent bookings of a resource) and emails the
// candidate the invite.
func (s *Service) BookInterview(ctx context.Context, in BookInterviewInput) (*models.Interview, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireCalendar(); err != nil {
		return nil, err
	}
	iv, err := s.interviewInPartition(ctx, sc, in.InterviewID)
	if err != nil {
		return nil, err
	}
	return s.book(ctx, sc, iv, in.Start, sc.ProfileID)
}

// book reserves the slot starting at start for iv's panel, in the
// partition ctx is bound to (sc), and emails the candidate.
func (s *Service) book(ctx context.Context, sc Scope, iv *models.Interview, start time.Time, panelFallback string) (*models.Interview, error) {
	in := BookInterviewInput{InterviewID: iv.ID, Start: start}
	if iv.Status == models.InterviewScheduled {
		if iv.SlotStart != nil && iv.SlotStart.Equal(in.Start) {
			return iv, nil
		}
		return nil, fmt.Errorf("%w: already scheduled", models.ErrConflict)
	}
	if iv.Status != models.InterviewProposed {
		return nil, fmt.Errorf("%w: interview not bookable", models.ErrInvalid)
	}
	slots, err := s.slotsFor(ctx, sc, iv, panelFallback)
	if err != nil {
		return nil, err
	}
	var slot *models.Slot
	for i := range slots {
		if slots[i].Start.Equal(in.Start) {
			slot = &slots[i]
			break
		}
	}
	if slot == nil {
		return nil, fmt.Errorf("%w: slot not available", models.ErrConflict)
	}
	panel, err := panelOf(iv, panelFallback)
	if err != nil {
		return nil, err
	}
	resIDs, err := s.Calendar.EnsurePanelResources(ctx, panel)
	if err != nil {
		return nil, err
	}
	a, err := s.Applications.GetInPartition(ctx, sc.TenantID, sc.PartitionID, iv.ApplicationID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, fmt.Errorf("%w: application", models.ErrNotFound)
	}
	job := s.jobOf(ctx, sc, a.JobID)
	title := "Interview"
	if job != nil {
		title = "Interview: " + job.Title
	}
	start, end := slot.Start, slot.End
	bookingID, err := s.Calendar.BookPanel(ctx, resIDs, start, end, iv.ID, title)
	if err != nil {
		return nil, err
	}
	iv.SlotStart, iv.SlotEnd = &start, &end
	iv.Status = models.InterviewScheduled
	iv.CalendarBookingID = bookingID
	if iv.ICSUID == "" {
		iv.ICSUID = util.IDString()
	}
	if _, err := s.Interviews.Update(ctx, iv, "slot_start", "slot_end", "status", "ics_uid", "calendar_booking_id"); err != nil {
		if cerr := s.Calendar.CancelInterviewBooking(ctx, bookingID); cerr != nil {
			util.Log(ctx).WithError(cerr).WithField("booking_id", bookingID).
				Error("ats: interview not saved and its calendar booking not released")
		}
		return nil, fmt.Errorf("ats: save interview: %w", err)
	}
	if err := s.Notify.EnqueueInterviewScheduled(ctx, iv, a, job); err != nil {
		util.Log(ctx).WithError(err).WithField("interview_id", iv.ID).Error("ats: interview email not recorded")
	}
	return iv, nil
}

// ListTalent is the consented Stawi CV talent for a job (candidates who
// opted in to being discovered by employers), best match first.
func (s *Service) ListTalent(ctx context.Context, jobID string, limit int) ([]models.TalentHit, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.GetJob(ctx, jobID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	return s.Matching.ListForJob(ctx, sc.TenantID, sc.PartitionID, j.ID, j.Title, j.Description, limit)
}

// AddTalent adds a consented candidate to the job's pipeline. The consent
// is re-checked with matching: a profile that has not opted in (or has
// withdrawn) cannot be added as Stawi talent.
func (s *Service) AddTalent(ctx context.Context, jobID string, hit models.TalentHit) (*models.Application, error) {
	if hit.ProfileID == "" {
		return nil, fmt.Errorf("%w: profile_id required", models.ErrInvalid)
	}
	consentAt, err := s.Matching.ConsentedAt(ctx, hit.ProfileID)
	if err != nil {
		return nil, err
	}
	if consentAt == nil {
		return nil, fmt.Errorf("%w: this candidate has not opted in to employer discovery", models.ErrForbidden)
	}
	return s.CreateApplication(ctx, CreateApplicationInput{
		JobID: jobID, ProfileID: hit.ProfileID, CandidateID: hit.CandidateID,
		Source: models.SourceStawiMatch, Summary: hit.Summary, Score: hit.Score,
		ConsentAt: consentAt, ConsentText: TalentConsentStatement,
	})
}

// TalentConsentStatement is what a discoverable candidate agreed to.
const TalentConsentStatement = "Opted in to being discovered by employers on Stawi CV."

func (s *Service) ScreenSummary(ctx context.Context, applicationID string) (string, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return "", err
	}
	a, err := s.GetApplication(ctx, applicationID)
	if err != nil {
		return "", err
	}
	text, err := s.AI.ScreenSummary(ctx, s.jobOf(ctx, sc, a.JobID), a)
	if err != nil {
		return "", err
	}
	if err := s.AiRuns.Create(ctx, &models.AiRun{
		Purpose: "screen_summary", ActorProfileID: sc.ProfileID, OutputJSON: text,
	}); err != nil {
		// The audit row is best effort: the summary is still useful.
		util.Log(ctx).WithError(err).WithField("application_id", a.ID).Warn("ats: AI run audit not recorded")
	}
	return text, nil
}

func (s *Service) Dashboard(ctx context.Context) (*models.DashboardDTO, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	open, err := s.Jobs.CountByStatus(ctx, sc.TenantID, sc.PartitionID, models.JobStatusOpen)
	if err != nil {
		return nil, err
	}
	active, err := s.Applications.CountByStatus(ctx, sc.TenantID, sc.PartitionID, models.AppStatusActive)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	weekEnd := now.AddDate(0, 0, 7)
	nWeek, err := s.Interviews.CountInRange(ctx, sc.TenantID, sc.PartitionID, now, weekEnd)
	if err != nil {
		return nil, err
	}
	upcoming, err := s.Interviews.ListUpcoming(ctx, sc.TenantID, sc.PartitionID, now, weekEnd, 20)
	if err != nil {
		return nil, err
	}
	dtos := make([]models.InterviewDTO, 0, len(upcoming))
	for _, iv := range upcoming {
		d := models.InterviewToDTO(iv)
		a, err := s.Applications.GetInPartition(ctx, sc.TenantID, sc.PartitionID, iv.ApplicationID)
		if err != nil {
			return nil, err
		}
		if a != nil {
			d.CandidateID = a.ProfileID
			d.JobID = a.JobID
			if j := s.jobOf(ctx, sc, a.JobID); j != nil {
				d.JobTitle = j.Title
			}
		}
		dtos = append(dtos, d)
	}
	var attention []string
	if open == 0 {
		attention = append(attention, "Create an open job to start hiring")
	}
	if active == 0 && open > 0 {
		attention = append(attention, "Add candidates from Stawi talent or by profile_id")
	}
	if s.Calendar != nil {
		_, rules, _, err := s.Calendar.GetProfileAvailability(ctx, sc.ProfileID)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("ats: dashboard availability check")
		}
		if err != nil || len(rules) == 0 {
			attention = append(attention, "Set your interview availability so candidates can book")
		}
	} else {
		attention = append(attention, "Calendar service is not configured")
	}
	return &models.DashboardDTO{
		OpenJobs: int(open), ActiveApplications: int(active),
		InterviewsThisWeek: int(nWeek), UpcomingInterviews: dtos, NeedsAttention: attention,
	}, nil
}

// ListInterviews is an application's interviews, newest first (at most 100).
func (s *Service) ListInterviews(ctx context.Context, applicationID string) ([]*models.Interview, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.Interviews.ListByApplication(ctx, sc.TenantID, sc.PartitionID, applicationID, 100)
}

func (s *Service) GetInterviewICS(ctx context.Context, interviewID string) (string, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return "", err
	}
	iv, err := s.interviewInPartition(ctx, sc, interviewID)
	if err != nil {
		return "", err
	}
	jobTitle, cand := "", ""
	a, err := s.Applications.GetInPartition(ctx, sc.TenantID, sc.PartitionID, iv.ApplicationID)
	if err != nil {
		return "", err
	}
	if a != nil {
		cand = a.ProfileID
		if j := s.jobOf(ctx, sc, a.JobID); j != nil {
			jobTitle = j.Title
		}
	}
	return models.BuildICS(iv, jobTitle, cand, ""), nil
}
