package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	calendarv1 "github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1"
	"github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1/calendarv1connect"
)

// InterviewCalendar is the required reservation plane (service_calendar).
// ATS does not compute slots or free/busy locally.
type InterviewCalendar interface {
	EnsurePanelResources(ctx context.Context, profileIDs []string) (resourceIDs []string, err error)
	SyncProfileAvailability(ctx context.Context, profileID, timezone string, rules []models.WeekRule, exceptions []models.ExceptionDay) error
	GetProfileAvailability(ctx context.Context, profileID string) (timezone string, rules []models.WeekRule, exceptions []models.ExceptionDay, err error)
	ListPanelSlots(ctx context.Context, resourceIDs []string, durationMin int, windowStart, windowEnd time.Time) ([]models.Slot, error)
	BookPanel(ctx context.Context, resourceIDs []string, start, end time.Time, interviewID, title string) (bookingID string, err error)
	CancelInterviewBooking(ctx context.Context, bookingID string) error
}

// RemoteInterviewCalendar talks to calendar.v1.CalendarService.
type RemoteInterviewCalendar struct {
	Client calendarv1connect.CalendarServiceClient
}

func (r *RemoteInterviewCalendar) client() (calendarv1connect.CalendarServiceClient, error) {
	if r == nil || r.Client == nil {
		return nil, fmt.Errorf("%w: calendar client required", models.ErrUnavailable)
	}
	return r.Client, nil
}

// employerTenancy makes a calendar call act in the employer's workspace.
// ATS calls calendar as its service account; the client's partition
// interceptor sends the context tenancy as X-Tenant-Id / X-Partition-Id,
// which calendar adopts for an internal service account. Without it every
// employer's resources and bookings would land in the service account's
// own partition, shared by all employers.
func employerTenancy(ctx context.Context) (context.Context, error) {
	c := security.ClaimsFromContext(ctx)
	if c == nil || c.GetTenantID() == "" || c.GetPartitionID() == "" {
		return ctx, fmt.Errorf("%w: calendar calls need the employer's tenancy", models.ErrForbidden)
	}
	return util.SetTenancy(ctx, employerScope{tenant: c.GetTenantID(), partition: c.GetPartitionID(), access: c.GetAccessID()}), nil
}

type employerScope struct{ tenant, partition, access string }

func (e employerScope) GetTenantID() string    { return e.tenant }
func (e employerScope) GetPartitionID() string { return e.partition }
func (e employerScope) GetAccessID() string    { return e.access }

// calendarErr turns a calendar failure into an ATS domain error: a taken
// slot is a conflict, a refused input is invalid, an outage is unavailable;
// anything else stays an internal error (logged, never shown).
func calendarErr(op string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeAlreadyExists, connect.CodeAborted, connect.CodeFailedPrecondition:
			return fmt.Errorf("%w: %s", models.ErrConflict, ce.Message())
		case connect.CodeInvalidArgument:
			return fmt.Errorf("%w: %s", models.ErrInvalid, ce.Message())
		case connect.CodeNotFound:
			return fmt.Errorf("%w: %s", models.ErrNotFound, ce.Message())
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			return fmt.Errorf("%w: calendar: %s", models.ErrUnavailable, op)
		}
	}
	return fmt.Errorf("ats: calendar %s: %w", op, err)
}

func (r *RemoteInterviewCalendar) EnsurePanelResources(ctx context.Context, profileIDs []string) ([]string, error) {
	cli, err := r.client()
	if err != nil {
		return nil, err
	}
	ctx, err = employerTenancy(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(profileIDs))
	for _, pid := range profileIDs {
		if pid == "" {
			continue
		}
		resp, err := freshRetry(ctx, func() (*calendarv1.EnsureResourceResponse, error) {
			return cli.EnsureResource(ctx, &calendarv1.EnsureResourceRequest{
				Type: "person", SubjectKind: "profile", SubjectId: pid,
				DisplayName: pid, Timezone: "UTC", Capacity: 1,
			})
		})
		if err != nil {
			return nil, calendarErr("ensure resource "+pid, err)
		}
		out = append(out, resp.GetResource().GetId())
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no panel resources", models.ErrInvalid)
	}
	return out, nil
}

func (r *RemoteInterviewCalendar) SyncProfileAvailability(
	ctx context.Context,
	profileID, timezone string,
	rules []models.WeekRule,
	exceptions []models.ExceptionDay,
) error {
	cli, err := r.client()
	if err != nil {
		return err
	}
	ctx, err = employerTenancy(ctx)
	if err != nil {
		return err
	}
	ids, err := r.EnsurePanelResources(ctx, []string{profileID})
	if err != nil {
		return err
	}
	prules := make([]*calendarv1.WeekRule, 0, len(rules))
	for _, rule := range rules {
		prules = append(prules, &calendarv1.WeekRule{
			Weekday: int32(rule.Weekday), Start: rule.Start, End: rule.End,
		})
	}
	pex := make([]*calendarv1.ExceptionDay, 0, len(exceptions))
	for _, e := range exceptions {
		pex = append(pex, &calendarv1.ExceptionDay{Date: e.Date, Blocked: e.Blocked})
	}
	if timezone == "" {
		timezone = "UTC"
	}
	_, err = freshRetry(ctx, func() (*calendarv1.SetAvailabilityResponse, error) {
		return cli.SetAvailability(ctx, &calendarv1.SetAvailabilityRequest{
			ResourceId: ids[0], Timezone: timezone, Rules: prules, Exceptions: pex,
		})
	})
	if err != nil {
		return calendarErr("set availability", err)
	}
	return nil
}

func (r *RemoteInterviewCalendar) GetProfileAvailability(ctx context.Context, profileID string) (string, []models.WeekRule, []models.ExceptionDay, error) {
	cli, err := r.client()
	if err != nil {
		return "", nil, nil, err
	}
	ctx, err = employerTenancy(ctx)
	if err != nil {
		return "", nil, nil, err
	}
	ids, err := r.EnsurePanelResources(ctx, []string{profileID})
	if err != nil {
		return "", nil, nil, err
	}
	resp, err := freshRetry(ctx, func() (*calendarv1.GetAvailabilityResponse, error) {
		return cli.GetAvailability(ctx, &calendarv1.GetAvailabilityRequest{
			ResourceId: ids[0],
		})
	})
	if err != nil {
		return "", nil, nil, calendarErr("get availability", err)
	}
	av := resp.GetAvailability()
	if av == nil {
		return "UTC", nil, nil, nil
	}
	rules := make([]models.WeekRule, 0, len(av.GetRules()))
	for _, rule := range av.GetRules() {
		rules = append(rules, models.WeekRule{
			Weekday: int(rule.GetWeekday()), Start: rule.GetStart(), End: rule.GetEnd(),
		})
	}
	ex := make([]models.ExceptionDay, 0, len(av.GetExceptions()))
	for _, e := range av.GetExceptions() {
		ex = append(ex, models.ExceptionDay{Date: e.GetDate(), Blocked: e.GetBlocked()})
	}
	tz := av.GetTimezone()
	if tz == "" {
		tz = "UTC"
	}
	return tz, rules, ex, nil
}

func (r *RemoteInterviewCalendar) ListPanelSlots(
	ctx context.Context,
	resourceIDs []string,
	durationMin int,
	windowStart, windowEnd time.Time,
) ([]models.Slot, error) {
	cli, err := r.client()
	if err != nil {
		return nil, err
	}
	ctx, err = employerTenancy(ctx)
	if err != nil {
		return nil, err
	}
	req := &calendarv1.ListSlotsRequest{
		ResourceIds: resourceIDs,
		DurationMin: int32(durationMin),
	}
	if !windowStart.IsZero() {
		req.WindowStart = windowStart.UTC().Format(time.RFC3339)
	}
	if !windowEnd.IsZero() {
		req.WindowEnd = windowEnd.UTC().Format(time.RFC3339)
	}
	resp, err := freshRetry(ctx, func() (*calendarv1.ListSlotsResponse, error) {
		return cli.ListSlots(ctx, req)
	})
	if err != nil {
		return nil, calendarErr("list slots", err)
	}
	out := make([]models.Slot, 0, len(resp.GetSlots()))
	for _, sl := range resp.GetSlots() {
		st, e1 := time.Parse(time.RFC3339, sl.GetStart())
		en, e2 := time.Parse(time.RFC3339, sl.GetEnd())
		if e1 != nil || e2 != nil {
			continue
		}
		out = append(out, models.Slot{Start: st, End: en})
	}
	return out, nil
}

func (r *RemoteInterviewCalendar) BookPanel(
	ctx context.Context,
	resourceIDs []string,
	start, end time.Time,
	interviewID, title string,
) (string, error) {
	cli, err := r.client()
	if err != nil {
		return "", err
	}
	ctx, err = employerTenancy(ctx)
	if err != nil {
		return "", err
	}
	lines := make([]*calendarv1.BookingLine, 0, len(resourceIDs))
	for _, id := range resourceIDs {
		lines = append(lines, &calendarv1.BookingLine{ResourceId: id, Quantity: 1})
	}
	if title == "" {
		title = "Interview"
	}
	resp, err := freshRetry(ctx, func() (*calendarv1.CreateBookingResponse, error) {
		return cli.CreateBooking(ctx, &calendarv1.CreateBookingRequest{
			Lines:  lines,
			Start:  start.UTC().Format(time.RFC3339),
			End:    end.UTC().Format(time.RFC3339),
			Status: "confirmed",
			Source: "ats", SourceRef: "interview:" + interviewID,
			Title:          title,
			IdempotencyKey: "ats_interview_" + interviewID,
		})
	})
	if err != nil {
		return "", calendarErr("create booking", err)
	}
	return resp.GetBooking().GetId(), nil
}

func (r *RemoteInterviewCalendar) CancelInterviewBooking(ctx context.Context, bookingID string) error {
	if bookingID == "" {
		return nil
	}
	cli, err := r.client()
	if err != nil {
		return err
	}
	ctx, err = employerTenancy(ctx)
	if err != nil {
		return err
	}
	_, err = freshRetry(ctx, func() (*calendarv1.CancelBookingResponse, error) {
		return cli.CancelBooking(ctx, &calendarv1.CancelBookingRequest{
			Id: bookingID, Reason: "ats cancel/reschedule",
		})
	})
	if err != nil {
		return calendarErr("cancel booking", err)
	}
	return nil
}

// availabilityJSON helpers for local cache mirror (optional).
func marshalRules(rules []models.WeekRule, ex []models.ExceptionDay) (string, string) {
	// []WeekRule and []ExceptionDay are plain structs: Marshal cannot fail.
	rj, _ := json.Marshal(rules)
	ej, _ := json.Marshal(ex)
	return string(rj), string(ej)
}

// A workspace's calendar grant reaches its new partition asynchronously
// (seconds after it is created). In that window a refused calendar call is
// retried a few times; for an older workspace a refusal is final.
var (
	freshWorkspaceWindow = 60 * time.Second
	freshRetryDelays     = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second}
)

func freshRetry[T any](ctx context.Context, call func() (T, error)) (T, error) {
	v, err := call()
	created := WorkspaceCreatedAtFromContext(ctx)
	for _, d := range freshRetryDelays {
		if err == nil || connect.CodeOf(err) != connect.CodePermissionDenied ||
			created.IsZero() || time.Since(created) > freshWorkspaceWindow {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, err
		case <-time.After(d):
		}
		v, err = call()
	}
	return v, err
}
