package handlers

import (
	"context"
	"time"

	"connectrpc.com/connect/v2"

	calendarv1 "github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1"
	"github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1/calendarv1connect"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
)

type ConnectServer struct {
	calendarv1connect.UnimplementedCalendarServiceHandler
	svc *business.Service
}

func NewConnectServer(svc *business.Service) *ConnectServer {
	return &ConnectServer{svc: svc}
}

func (s *ConnectServer) EnsureResource(ctx context.Context, req *calendarv1.EnsureResourceRequest) (*calendarv1.EnsureResourceResponse, error) {
	r, err := s.svc.EnsureResource(ctx, business.EnsureResourceInput{
		Type: req.GetType(), SubjectKind: req.GetSubjectKind(), SubjectID: req.GetSubjectId(),
		DisplayName: req.GetDisplayName(), Timezone: req.GetTimezone(),
		Capacity: int(req.GetCapacity()), MetadataJSON: req.GetMetadataJson(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.EnsureResourceResponse{Resource: resourceProto(r)}, nil
}

func (s *ConnectServer) GetResource(ctx context.Context, req *calendarv1.GetResourceRequest) (*calendarv1.GetResourceResponse, error) {
	r, err := s.svc.GetResource(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.GetResourceResponse{Resource: resourceProto(r)}, nil
}

func (s *ConnectServer) ListResources(ctx context.Context, req *calendarv1.ListResourcesRequest) (*calendarv1.ListResourcesResponse, error) {
	rows, next, err := s.svc.ListResources(ctx, business.ListResourcesInput{
		Type: req.GetType(), SubjectKind: req.GetSubjectKind(), SubjectID: req.GetSubjectId(),
		PageSize: req.GetLimit(), PageToken: req.GetPageToken(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*calendarv1.Resource, 0, len(rows))
	for _, r := range rows {
		out = append(out, resourceProto(r))
	}
	return &calendarv1.ListResourcesResponse{Resources: out, NextPageToken: next}, nil
}

func (s *ConnectServer) SetAvailability(ctx context.Context, req *calendarv1.SetAvailabilityRequest) (*calendarv1.SetAvailabilityResponse, error) {
	rules := make([]models.WeekRule, 0, len(req.GetRules()))
	for _, r := range req.GetRules() {
		rules = append(rules, models.WeekRule{Weekday: int(r.GetWeekday()), Start: r.GetStart(), End: r.GetEnd()})
	}
	ex := make([]models.ExceptionDay, 0, len(req.GetExceptions()))
	for _, e := range req.GetExceptions() {
		ex = append(ex, models.ExceptionDay{Date: e.GetDate(), Blocked: e.GetBlocked()})
	}
	a, err := s.svc.SetAvailability(ctx, business.SetAvailabilityInput{
		ResourceID: req.GetResourceId(), Timezone: req.GetTimezone(), Rules: rules, Exceptions: ex,
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.SetAvailabilityResponse{Availability: availabilityProto(a)}, nil
}

func (s *ConnectServer) GetAvailability(ctx context.Context, req *calendarv1.GetAvailabilityRequest) (*calendarv1.GetAvailabilityResponse, error) {
	a, err := s.svc.GetAvailability(ctx, req.GetResourceId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.GetAvailabilityResponse{Availability: availabilityProto(a)}, nil
}

func (s *ConnectServer) ListSlots(ctx context.Context, req *calendarv1.ListSlotsRequest) (*calendarv1.ListSlotsResponse, error) {
	ws, err := parseTime(req.GetWindowStart())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	we, err := parseTime(req.GetWindowEnd())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	slots, err := s.svc.ListSlots(ctx, req.GetResourceIds(), int(req.GetDurationMin()), ws, we)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*calendarv1.Slot, 0, len(slots))
	for _, sl := range slots {
		out = append(out, &calendarv1.Slot{
			Start: sl.Start.UTC().Format(time.RFC3339), End: sl.End.UTC().Format(time.RFC3339),
		})
	}
	return &calendarv1.ListSlotsResponse{Slots: out}, nil
}

func (s *ConnectServer) ListBusy(ctx context.Context, req *calendarv1.ListBusyRequest) (*calendarv1.ListBusyResponse, error) {
	ws, err := parseTime(req.GetWindowStart())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	we, err := parseTime(req.GetWindowEnd())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	rows, err := s.svc.ListBusy(ctx, req.GetResourceIds(), ws, we)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*calendarv1.BusyInterval, 0, len(rows))
	for _, b := range rows {
		out = append(out, &calendarv1.BusyInterval{
			ResourceId: b.ResourceID, Start: b.Start.UTC().Format(time.RFC3339),
			End: b.End.UTC().Format(time.RFC3339), Source: b.Source, Note: b.Note,
		})
	}
	return &calendarv1.ListBusyResponse{Intervals: out}, nil
}

func (s *ConnectServer) CreateBooking(ctx context.Context, req *calendarv1.CreateBookingRequest) (*calendarv1.CreateBookingResponse, error) {
	start, err := parseTime(req.GetStart())
	if err != nil || start.IsZero() {
		return nil, connect.NewError(connect.CodeInvalidArgument, models.ErrInvalid.Error()).WithCause(models.ErrInvalid)
	}
	end, err := parseTime(req.GetEnd())
	if err != nil || end.IsZero() {
		return nil, connect.NewError(connect.CodeInvalidArgument, models.ErrInvalid.Error()).WithCause(models.ErrInvalid)
	}
	lines := make([]models.BookingLine, 0, len(req.GetLines()))
	for _, ln := range req.GetLines() {
		lines = append(lines, models.BookingLine{
			ResourceID: ln.GetResourceId(), Quantity: int(ln.GetQuantity()),
		})
	}
	b, created, err := s.svc.CreateBooking(ctx, business.CreateBookingInput{
		Lines: lines, Start: start, End: end, Status: req.GetStatus(),
		HoldTTLSeconds: int(req.GetHoldTtlSeconds()),
		Source:         req.GetSource(), SourceRef: req.GetSourceRef(),
		OrganizerProfileID: req.GetOrganizerProfileId(),
		Title:              req.GetTitle(), Description: req.GetDescription(), Location: req.GetLocation(),
		IdempotencyKey: req.GetIdempotencyKey(), MetadataJSON: req.GetMetadataJson(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.CreateBookingResponse{Booking: bookingProto(b, created)}, nil
}

func (s *ConnectServer) ConfirmBooking(ctx context.Context, req *calendarv1.ConfirmBookingRequest) (*calendarv1.ConfirmBookingResponse, error) {
	b, lines, err := s.svc.ConfirmBooking(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.ConfirmBookingResponse{Booking: bookingProto(b, lines)}, nil
}

func (s *ConnectServer) CancelBooking(ctx context.Context, req *calendarv1.CancelBookingRequest) (*calendarv1.CancelBookingResponse, error) {
	b, lines, err := s.svc.CancelBooking(ctx, req.GetId(), req.GetReason())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.CancelBookingResponse{Booking: bookingProto(b, lines)}, nil
}

func (s *ConnectServer) GetBooking(ctx context.Context, req *calendarv1.GetBookingRequest) (*calendarv1.GetBookingResponse, error) {
	b, lines, err := s.svc.GetBooking(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.GetBookingResponse{Booking: bookingProto(b, lines)}, nil
}

func (s *ConnectServer) GetBookingICS(ctx context.Context, req *calendarv1.GetBookingICSRequest) (*calendarv1.GetBookingICSResponse, error) {
	ics, err := s.svc.GetBookingICS(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.GetBookingICSResponse{Ics: ics}, nil
}

func (s *ConnectServer) UpsertExternalConnection(ctx context.Context, req *calendarv1.UpsertExternalConnectionRequest) (*calendarv1.UpsertExternalConnectionResponse, error) {
	c, err := s.svc.UpsertExternalConnection(ctx, business.UpsertConnectionInput{
		ResourceID: req.GetResourceId(), Provider: req.GetProvider(),
		ExternalCalendarID: req.GetExternalCalendarId(), CredentialsJSON: req.GetCredentialsJson(),
		ImportBusy: req.GetImportBusy(), ExportBookings: req.GetExportBookings(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.UpsertExternalConnectionResponse{Connection: connectionProto(c)}, nil
}

func (s *ConnectServer) TriggerSync(ctx context.Context, req *calendarv1.TriggerSyncRequest) (*calendarv1.TriggerSyncResponse, error) {
	res, err := s.svc.TriggerSync(ctx, req.GetConnectionId(), req.GetImportBusy(), req.GetExportPending())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &calendarv1.TriggerSyncResponse{
		ImportedBlocks: int32(res.Imported), ExportedBookings: int32(res.Exported), Errors: int32(res.Errors),
	}, nil
}
