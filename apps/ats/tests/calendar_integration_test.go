package tests

import (
	"context"
	"sync"
	"testing"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	calmodels "github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
	calrepo "github.com/stawi-opportunities/opportunities/apps/calendar/service/repository"
)

// CalendarIntegrationSuite runs the ATS against a real service_calendar
// over Connect, authenticated as the ATS service account: the path the
// in-process fake calendar hid (H10).
type CalendarIntegrationSuite struct {
	ATSBaseTestSuite
}

func TestCalendarIntegrationSuite(t *testing.T) {
	suite.Run(t, new(CalendarIntegrationSuite))
}

func everyDay() []models.WeekRule {
	rules := make([]models.WeekRule, 0, 7)
	for d := range 7 {
		rules = append(rules, models.WeekRule{Weekday: d, Start: "00:00", End: "23:59"})
	}
	return rules
}

// interviewFor creates a job, an application and a proposed interview with
// the caller on the panel.
func (s *CalendarIntegrationSuite) interviewFor(rec context.Context, deps *Deps, candidate string) *models.Interview {
	t := s.T()
	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: "Calendar " + candidate, Status: models.JobStatusOpen})
	require.NoError(t, err)
	a, err := deps.Svc.CreateApplication(rec, business.CreateApplicationInput{JobID: j.ID, ProfileID: candidate})
	require.NoError(t, err)
	iv, err := deps.Svc.ProposeInterview(rec, business.ProposeInterviewInput{ApplicationID: a.ID, DurationMin: 30})
	require.NoError(t, err)
	return iv
}

func (s *CalendarIntegrationSuite) calendarRows(ctx context.Context, peer *CalendarPeer, model any, tenantID string) int64 {
	var n int64
	pool := peer.DB.GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(s.T(), pool.DB(calrepo.SystemScope(ctx, "test"), true).Model(model).
		Where("tenant_id = ?", tenantID).Count(&n).Error)
	return n
}

// Each employer's calendar data lives in that employer's workspace, never
// in the ATS service account's root partition; the same interviewer can
// be on two employers' panels (resource subjects are unique per tenant).
func (s *CalendarIntegrationSuite) TestEmployerTenancyReachesCalendar() {
	t := s.T()
	peer := s.StartCalendarPeer(t)
	ctx, deps := s.CreateServiceWith(t, ServiceOptions{Mode: tenancy.ModeHybrid, Calendar: peer.Calendar})

	shared := "interviewer-" + util.IDString()
	empA := ClaimsContext(ctx, "emp-a-"+util.IDString(), "ws", shared)
	empB := ClaimsContext(ctx, "emp-b-"+util.IDString(), "ws", shared)
	for _, emp := range []context.Context{empA, empB} {
		_, err := deps.Svc.SetAvailability(emp, business.SetAvailabilityInput{Timezone: "UTC", Rules: everyDay()})
		require.NoError(t, err)
	}

	ivA := s.interviewFor(empA, deps, "cand-a")
	slots, err := deps.Svc.ListSlots(empA, ivA.ID)
	require.NoError(t, err)
	require.NotEmpty(t, slots)
	booked, err := deps.Svc.BookInterview(empA, business.BookInterviewInput{InterviewID: ivA.ID, Start: slots[0].Start})
	require.NoError(t, err)
	require.Equal(t, models.InterviewScheduled, booked.Status)
	require.NotEmpty(t, booked.CalendarBookingID)

	scA, err := business.ScopeFromContext(empA)
	require.NoError(t, err)
	scB, err := business.ScopeFromContext(empB)
	require.NoError(t, err)
	require.EqualValues(t, 1, s.calendarRows(ctx, peer, &calmodels.Booking{}, scA.TenantID), "the booking is in employer A's workspace")
	require.EqualValues(t, 1, s.calendarRows(ctx, peer, &calmodels.Resource{}, scA.TenantID))
	require.EqualValues(t, 1, s.calendarRows(ctx, peer, &calmodels.Resource{}, scB.TenantID), "employer B has its own resource for the shared interviewer")
	require.EqualValues(t, 0, s.calendarRows(ctx, peer, &calmodels.Resource{}, rootTenantID), "nothing lands in the service account's partition")
	require.EqualValues(t, 0, s.calendarRows(ctx, peer, &calmodels.Booking{}, rootTenantID))

	// Employer B's calendar is untouched by A's booking: the same slot is free.
	ivB := s.interviewFor(empB, deps, "cand-b")
	slotsB, err := deps.Svc.ListSlots(empB, ivB.ID)
	require.NoError(t, err)
	require.Equal(t, slots[0].Start, slotsB[0].Start)
}

// Two interviews of one panel booked into the same slot at the same time:
// service_calendar serialises the reservation, one wins, the other is a
// conflict (never two bookings of one interviewer).
func (s *CalendarIntegrationSuite) TestConcurrentBookingsOfOnePanelSlot() {
	t := s.T()
	peer := s.StartCalendarPeer(t)
	ctx, deps := s.CreateServiceWith(t, ServiceOptions{Mode: tenancy.ModeHybrid, Calendar: peer.Calendar})
	rec := ClaimsContext(ctx, "emp-"+util.IDString(), "ws", "interviewer-"+util.IDString())
	_, err := deps.Svc.SetAvailability(rec, business.SetAvailabilityInput{Timezone: "UTC", Rules: everyDay()})
	require.NoError(t, err)

	ivs := []*models.Interview{s.interviewFor(rec, deps, "cand-1"), s.interviewFor(rec, deps, "cand-2")}
	slots, err := deps.Svc.ListSlots(rec, ivs[0].ID)
	require.NoError(t, err)
	require.NotEmpty(t, slots)

	errs := make([]error, len(ivs))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, iv := range ivs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = deps.Svc.BookInterview(rec, business.BookInterviewInput{InterviewID: iv.ID, Start: slots[0].Start})
		}()
	}
	close(start)
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else {
			require.ErrorIs(t, err, models.ErrConflict)
		}
	}
	require.Equal(t, 1, ok, "one interview gets the slot")
}
