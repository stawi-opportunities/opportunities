package business

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/pagetoken"
)

// Scope is tenant+partition+actor from JWT claims.
type Scope struct {
	TenantID    string
	PartitionID string
	ProfileID   string
}

func ScopeFromContext(ctx context.Context) (Scope, error) {
	c := security.ClaimsFromContext(ctx)
	if c == nil {
		return Scope{}, fmt.Errorf("%w: missing claims", models.ErrForbidden)
	}
	s := Scope{
		TenantID:    c.GetTenantID(),
		PartitionID: c.GetPartitionID(),
		ProfileID:   c.GetProfileID(),
	}
	if s.ProfileID == "" {
		s.ProfileID = c.Subject
	}
	if s.TenantID == "" || s.PartitionID == "" {
		return Scope{}, fmt.Errorf("%w: tenant_id and partition_id required", models.ErrForbidden)
	}
	return s, nil
}

// Deps are repository + provider ports.
type Deps struct {
	Resources    repository.ResourceRepository
	Availability repository.AvailabilityRepository
	Busy         repository.BusyRepository
	Bookings     repository.BookingRepository
	Lines        repository.BookingLineRepository
	Connections  repository.ExternalConnectionRepository
	SyncOutbox   repository.SyncOutboxRepository
	// ExportLease is how long one drain holds an export row (default 5 m);
	// ExportRetryBase the first retry delay after a failed export (default
	// 30 s, doubling per attempt up to an hour).
	ExportLease     time.Duration
	ExportRetryBase time.Duration
	Providers       ProviderRegistry
	SlotWindowDays  int
}

// MaxResourcesPerQuery bounds the resources of one slot or busy query.
const MaxResourcesPerQuery = 20

// Service is the calendar business layer.
type Service struct {
	Deps
}

func NewService(d Deps) *Service {
	if d.Providers == nil {
		d.Providers = ProviderRegistry{}
	}
	// Always register integration-ready stubs so UpsertExternalConnection
	// accepts known provider names; Ready() gates live sync.
	if d.Providers.Get(models.ProviderGoogle) == nil {
		d.Providers[models.ProviderGoogle] = NoopProvider{ProviderName: models.ProviderGoogle}
	}
	if d.Providers.Get(models.ProviderMicrosoft) == nil {
		d.Providers[models.ProviderMicrosoft] = NoopProvider{ProviderName: models.ProviderMicrosoft}
	}
	if d.Providers.Get(models.ProviderCalDAV) == nil {
		d.Providers[models.ProviderCalDAV] = NoopProvider{ProviderName: models.ProviderCalDAV}
	}
	if d.SlotWindowDays <= 0 {
		d.SlotWindowDays = 14
	}
	return &Service{Deps: d}
}

// EnsureResourceInput creates or returns a resource by subject.
type EnsureResourceInput struct {
	Type, SubjectKind, SubjectID, DisplayName, Timezone, MetadataJSON string
	Capacity                                                          int
}

func (s *Service) EnsureResource(ctx context.Context, in EnsureResourceInput) (*models.Resource, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if in.Type == "" || in.SubjectKind == "" || in.SubjectID == "" {
		return nil, fmt.Errorf("%w: type, subject_kind, subject_id required", models.ErrInvalid)
	}
	existing, err := s.Resources.GetBySubject(ctx, sc.TenantID, sc.PartitionID, in.SubjectKind, in.SubjectID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		fields := make([]string, 0, 4)
		if in.DisplayName != "" && in.DisplayName != existing.DisplayName {
			existing.DisplayName = in.DisplayName
			fields = append(fields, "display_name")
		}
		if in.Timezone != "" && in.Timezone != existing.Timezone {
			existing.Timezone = in.Timezone
			fields = append(fields, "timezone")
		}
		if in.Capacity > 0 && in.Capacity != existing.Capacity {
			existing.Capacity = in.Capacity
			fields = append(fields, "capacity")
		}
		if in.MetadataJSON != "" && in.MetadataJSON != existing.MetadataJSON {
			existing.MetadataJSON = in.MetadataJSON
			fields = append(fields, "metadata_json")
		}
		if len(fields) > 0 {
			if _, err := s.Resources.Update(ctx, existing, fields...); err != nil {
				return nil, err
			}
		}
		return existing, nil
	}
	cap := in.Capacity
	if cap <= 0 {
		cap = 1
	}
	tz := in.Timezone
	if tz == "" {
		tz = "UTC"
	}
	meta := in.MetadataJSON
	if meta == "" {
		meta = "{}"
	}
	res := &models.Resource{
		Type: in.Type, SubjectKind: in.SubjectKind, SubjectID: in.SubjectID,
		DisplayName: in.DisplayName, Timezone: tz, Capacity: cap,
		Status: models.ResourceActive, MetadataJSON: meta,
	}
	if err := s.Resources.Create(ctx, res); err != nil {
		return nil, fmt.Errorf("calendar: create resource: %w", err)
	}
	return res, nil
}

func (s *Service) GetResource(ctx context.Context, id string) (*models.Resource, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.Resources.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, models.ErrNotFound
	}
	return res, nil
}

// ListResourcesInput filters and pages ListResources.
type ListResourcesInput struct {
	Type, SubjectKind, SubjectID string
	PageSize                     int32
	PageToken                    string
}

// ListResources returns one page of the caller's resources, newest first,
// and the token of the next page ("" on the last page).
func (s *Service) ListResources(ctx context.Context, in ListResourcesInput) ([]*models.Resource, string, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, "", err
	}
	after, err := pagetoken.Decode(in.PageToken)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", models.ErrInvalid, err)
	}
	size := pagetoken.Size(in.PageSize)
	rows, err := s.Resources.List(ctx, repository.ResourceFilter{
		TenantID: sc.TenantID, PartitionID: sc.PartitionID,
		Type: in.Type, SubjectKind: in.SubjectKind, SubjectID: in.SubjectID,
		AfterID: after, Limit: size + 1,
	})
	if err != nil {
		return nil, "", err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	keep, next := pagetoken.Next(ids, size)
	return rows[:keep], next, nil
}

type SetAvailabilityInput struct {
	ResourceID string
	Timezone   string
	Rules      []models.WeekRule
	Exceptions []models.ExceptionDay
}

func (s *Service) SetAvailability(ctx context.Context, in SetAvailabilityInput) (*models.Availability, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.GetResource(ctx, in.ResourceID); err != nil {
		return nil, err
	}
	tz := in.Timezone
	if tz == "" {
		tz = "UTC"
	}
	rj, _ := json.Marshal(in.Rules)
	ej, _ := json.Marshal(in.Exceptions)
	a := &models.Availability{
		ResourceID: in.ResourceID, Timezone: tz,
		RulesJSON: string(rj), ExceptionsJSON: string(ej),
	}
	a.TenantID = sc.TenantID
	a.PartitionID = sc.PartitionID
	if err := s.Availability.UpsertForResource(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Service) GetAvailability(ctx context.Context, resourceID string) (*models.Availability, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.GetResource(ctx, resourceID); err != nil {
		return nil, err
	}
	return s.Availability.GetByResource(ctx, sc.TenantID, sc.PartitionID, resourceID)
}

func (s *Service) ListSlots(ctx context.Context, resourceIDs []string, durationMin int, windowStart, windowEnd time.Time) ([]models.Slot, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if len(resourceIDs) == 0 {
		return nil, fmt.Errorf("%w: resource_ids required", models.ErrInvalid)
	}
	if durationMin <= 0 {
		durationMin = 30
	}
	now := time.Now().UTC()
	if windowStart.IsZero() {
		windowStart = now
	}
	if windowEnd.IsZero() {
		windowEnd = now.AddDate(0, 0, s.SlotWindowDays)
	}
	windowStart, windowEnd, err = models.ClampWindow(windowStart, windowEnd)
	if err != nil {
		return nil, err
	}
	if durationMin > models.MaxSlotDurationMin {
		return nil, fmt.Errorf("%w: duration over %d minutes", models.ErrInvalid, models.MaxSlotDurationMin)
	}
	if len(resourceIDs) > MaxResourcesPerQuery {
		return nil, fmt.Errorf("%w: at most %d resources", models.ErrInvalid, MaxResourcesPerQuery)
	}
	demands, err := s.buildDemands(ctx, sc, resourceIDs, nil)
	if err != nil {
		return nil, err
	}
	busyMap, err := s.busyMap(ctx, sc, resourceIDs, windowStart, windowEnd)
	if err != nil {
		return nil, err
	}
	return models.ComputeSlots(demands, busyMap, windowStart, windowEnd, durationMin)
}

func (s *Service) ListBusy(ctx context.Context, resourceIDs []string, from, to time.Time) ([]models.BusyInterval, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if from.IsZero() || to.IsZero() || !to.After(from) {
		return nil, fmt.Errorf("%w: invalid window", models.ErrInvalid)
	}
	if to.Sub(from) > models.MaxSlotWindow {
		return nil, fmt.Errorf("%w: window longer than %d days", models.ErrInvalid, models.MaxSlotWindowDays)
	}
	if len(resourceIDs) > MaxResourcesPerQuery {
		return nil, fmt.Errorf("%w: at most %d resources", models.ErrInvalid, MaxResourcesPerQuery)
	}
	m, err := s.busyMap(ctx, sc, resourceIDs, from, to)
	if err != nil {
		return nil, err
	}
	var out []models.BusyInterval
	for _, list := range m {
		out = append(out, list...)
	}
	return out, nil
}

type CreateBookingInput struct {
	Lines                        []models.BookingLine
	Start, End                   time.Time
	Status                       string
	HoldTTLSeconds               int
	Source, SourceRef            string
	OrganizerProfileID           string
	Title, Description, Location string
	IdempotencyKey               string
	MetadataJSON                 string
}

func (s *Service) CreateBooking(ctx context.Context, in CreateBookingInput) (*models.Booking, []*models.BookingLine, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(in.Lines) == 0 {
		return nil, nil, fmt.Errorf("%w: lines required", models.ErrInvalid)
	}
	if !in.End.After(in.Start) {
		return nil, nil, fmt.Errorf("%w: end must be after start", models.ErrInvalid)
	}
	status := in.Status
	if status == "" {
		status = models.BookingConfirmed
	}
	if status != models.BookingHold && status != models.BookingConfirmed {
		return nil, nil, fmt.Errorf("%w: status must be hold or confirmed", models.ErrInvalid)
	}

	resourceIDs := make([]string, 0, len(in.Lines))
	qty := map[string]int{}
	lines := make([]*models.BookingLine, 0, len(in.Lines))
	for i := range in.Lines {
		if in.Lines[i].ResourceID == "" {
			return nil, nil, fmt.Errorf("%w: resource_id required on line", models.ErrInvalid)
		}
		if in.Lines[i].Quantity <= 0 {
			in.Lines[i].Quantity = 1
		}
		resourceIDs = append(resourceIDs, in.Lines[i].ResourceID)
		qty[in.Lines[i].ResourceID] += in.Lines[i].Quantity
		lines = append(lines, &models.BookingLine{ResourceID: in.Lines[i].ResourceID, Quantity: in.Lines[i].Quantity})
	}
	demands, err := s.buildDemands(ctx, sc, resourceIDs, qty)
	if err != nil {
		return nil, nil, err
	}

	b := &models.Booking{
		Status: status, StartAt: in.Start.UTC(), EndAt: in.End.UTC(),
		Source: in.Source, SourceRef: in.SourceRef,
		OrganizerProfileID: in.OrganizerProfileID,
		Title:              in.Title, Description: in.Description, Location: in.Location,
		IdempotencyKey: in.IdempotencyKey, ICSUID: util.IDString(),
		MetadataJSON: in.MetadataJSON,
	}
	b.TenantID, b.PartitionID = sc.TenantID, sc.PartitionID
	if b.MetadataJSON == "" {
		b.MetadataJSON = "{}"
	}
	if b.OrganizerProfileID == "" {
		b.OrganizerProfileID = sc.ProfileID
	}
	if status == models.BookingHold {
		ttl := in.HoldTTLSeconds
		if ttl <= 0 {
			ttl = 300
		}
		exp := time.Now().UTC().Add(time.Duration(ttl) * time.Second)
		b.HoldExpiresAt = &exp
	}
	b, created, replayed, err := s.Bookings.Reserve(ctx, repository.ReserveRequest{
		TenantID: sc.TenantID, PartitionID: sc.PartitionID,
		Booking: b, Lines: lines,
		Fits: func(busy map[string][]models.BusyInterval) bool {
			return models.HasCapacity(demands, busy, in.Start, in.End)
		},
	})
	if err != nil {
		return nil, nil, err
	}
	if replayed {
		return b, created, nil
	}
	if status == models.BookingConfirmed {
		s.enqueueExports(ctx, sc, b, created)
	}
	return b, created, nil
}

func (s *Service) ConfirmBooking(ctx context.Context, id string) (*models.Booking, []*models.BookingLine, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	b, err := s.Bookings.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
	if err != nil {
		return nil, nil, err
	}
	if b == nil {
		return nil, nil, models.ErrNotFound
	}
	if b.Status == models.BookingConfirmed {
		lines, err := s.Lines.ListByBooking(ctx, b.ID)
		return b, lines, err
	}
	if b.Status != models.BookingHold {
		return nil, nil, fmt.Errorf("%w: booking not holdable", models.ErrInvalid)
	}
	if b.HoldExpiresAt != nil && b.HoldExpiresAt.Before(time.Now().UTC()) {
		return nil, nil, fmt.Errorf("%w: hold expired", models.ErrConflict)
	}
	// Re-check capacity excluding this hold.
	lines, err := s.Lines.ListByBooking(ctx, b.ID)
	if err != nil {
		return nil, nil, err
	}
	resourceIDs := make([]string, 0, len(lines))
	qty := map[string]int{}
	for _, ln := range lines {
		resourceIDs = append(resourceIDs, ln.ResourceID)
		qty[ln.ResourceID] += ln.Quantity
	}
	demands, err := s.buildDemands(ctx, sc, resourceIDs, qty)
	if err != nil {
		return nil, nil, err
	}
	if err := s.Bookings.ConfirmHold(ctx, sc.TenantID, sc.PartitionID, b, resourceIDs,
		func(busy map[string][]models.BusyInterval) bool {
			return models.HasCapacity(demands, busy, b.StartAt, b.EndAt)
		}); err != nil {
		return nil, nil, err
	}
	s.enqueueExports(ctx, sc, b, lines)
	return b, lines, nil
}

func (s *Service) CancelBooking(ctx context.Context, id, reason string) (*models.Booking, []*models.BookingLine, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	b, err := s.Bookings.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
	if err != nil {
		return nil, nil, err
	}
	if b == nil {
		return nil, nil, models.ErrNotFound
	}
	if b.Status == models.BookingCanceled {
		lines, err := s.Lines.ListByBooking(ctx, b.ID)
		return b, lines, err
	}
	b.Status = models.BookingCanceled
	b.CancelReason = reason
	// A canceled booking frees its idempotency key: the same request may
	// book again (for example an ATS interview retried after a rollback).
	b.IdempotencyKey = ""
	if _, err := s.Bookings.Update(ctx, b, "status", "cancel_reason", "idempotency_key", "modified_at", "modified_by"); err != nil {
		return nil, nil, err
	}
	lines, err := s.Lines.ListByBooking(ctx, b.ID)
	if err != nil {
		return nil, nil, err
	}
	s.enqueueDeletes(ctx, sc, b, lines)
	return b, lines, nil
}

func (s *Service) GetBooking(ctx context.Context, id string) (*models.Booking, []*models.BookingLine, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	b, err := s.Bookings.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
	if err != nil {
		return nil, nil, err
	}
	if b == nil {
		return nil, nil, models.ErrNotFound
	}
	lines, err := s.Lines.ListByBooking(ctx, b.ID)
	return b, lines, err
}

func (s *Service) GetBookingICS(ctx context.Context, id string) (string, error) {
	b, lines, err := s.GetBooking(ctx, id)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(lines))
	for _, ln := range lines {
		if res, _ := s.GetResource(ctx, ln.ResourceID); res != nil {
			n := res.DisplayName
			if n == "" {
				n = res.SubjectID
			}
			names = append(names, n)
		}
	}
	return models.BuildBookingICS(b, names), nil
}

type UpsertConnectionInput struct {
	ResourceID, Provider, ExternalCalendarID, CredentialsJSON string
	ImportBusy, ExportBookings                                bool
}

func (s *Service) UpsertExternalConnection(ctx context.Context, in UpsertConnectionInput) (*models.ExternalConnection, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.GetResource(ctx, in.ResourceID); err != nil {
		return nil, err
	}
	if in.Provider == "" {
		return nil, fmt.Errorf("%w: provider required", models.ErrInvalid)
	}
	// Accept known providers even if not Ready (integration-ready registration).
	existing, err := s.Connections.ListByResource(ctx, sc.TenantID, sc.PartitionID, in.ResourceID)
	if err != nil {
		return nil, err
	}
	for _, c := range existing {
		if c.Provider == in.Provider {
			c.ExternalCalendarID = in.ExternalCalendarID
			if in.CredentialsJSON != "" {
				c.CredentialsJSON = in.CredentialsJSON
			}
			c.ImportBusy = in.ImportBusy
			c.ExportBookings = in.ExportBookings
			c.Status = models.ConnActive
			c.LastError = ""
			if _, err := s.Connections.Update(ctx, c,
				"external_calendar_id", "credentials_json", "import_busy", "export_bookings",
				"status", "last_error", "modified_at", "modified_by"); err != nil {
				return nil, err
			}
			return c, nil
		}
	}
	c := &models.ExternalConnection{
		ResourceID: in.ResourceID, Provider: in.Provider,
		ExternalCalendarID: in.ExternalCalendarID, CredentialsJSON: in.CredentialsJSON,
		ImportBusy: in.ImportBusy, ExportBookings: in.ExportBookings,
		Status: models.ConnActive,
	}
	if err := s.Connections.Create(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

// TriggerSync runs import/export for connections in the caller's partition.
type TriggerSyncResult struct {
	Imported, Exported, Errors int
}

func (s *Service) TriggerSync(ctx context.Context, connectionID string, doImport, doExport bool) (TriggerSyncResult, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return TriggerSyncResult{}, err
	}
	var conns []*models.ExternalConnection
	if connectionID != "" {
		c, err := s.Connections.GetInPartition(ctx, sc.TenantID, sc.PartitionID, connectionID)
		if err != nil {
			return TriggerSyncResult{}, err
		}
		if c == nil {
			return TriggerSyncResult{}, models.ErrNotFound
		}
		conns = []*models.ExternalConnection{c}
	} else {
		conns, err = s.Connections.ListActive(ctx, sc.TenantID, sc.PartitionID)
		if err != nil {
			return TriggerSyncResult{}, err
		}
	}
	var res TriggerSyncResult
	now := time.Now().UTC()
	from, to := now.AddDate(0, 0, -1), now.AddDate(0, 0, s.SlotWindowDays)
	for _, c := range conns {
		if doImport && c.ImportBusy {
			n, err := s.importBusy(ctx, sc, c, from, to)
			if err != nil {
				res.Errors++
				c.LastError = err.Error()
				c.Status = models.ConnError
				if _, uerr := s.Connections.Update(ctx, c, "last_error", "status", "modified_at"); uerr != nil {
					util.Log(ctx).WithError(uerr).WithField("connection_id", c.ID).Warn("calendar: record import failure")
				}
				util.Log(ctx).WithError(err).WithField("connection_id", c.ID).Warn("calendar: import busy failed")
			} else {
				res.Imported += n
				c.LastError = ""
				c.Status = models.ConnActive
				ts := now
				c.LastSyncAt = &ts
				if _, uerr := s.Connections.Update(ctx, c, "last_error", "status", "last_sync_at", "sync_token", "modified_at"); uerr != nil {
					util.Log(ctx).WithError(uerr).WithField("connection_id", c.ID).Warn("calendar: record import success")
				}
			}
		}
	}
	if doExport {
		n, errN := s.DrainExportOutbox(ctx, 100)
		res.Exported += n
		res.Errors += errN
	}
	return res, nil
}

func (s *Service) importBusy(ctx context.Context, sc Scope, c *models.ExternalConnection, from, to time.Time) (int, error) {
	p := s.Providers.Get(c.Provider)
	if p == nil {
		return 0, fmt.Errorf("calendar: unknown provider %s", c.Provider)
	}
	if !p.Ready() {
		return 0, fmt.Errorf("calendar: provider %s not ready", c.Provider)
	}
	blocks, token, err := p.ImportBusy(ctx, c, from, to)
	if err != nil {
		return 0, err
	}
	if token != "" {
		c.SyncToken = token
	}
	// Replace prior import blocks for this provider on this resource.
	src := "external:" + c.Provider
	if err := s.Busy.DeleteBySourcePrefix(ctx, sc.TenantID, sc.PartitionID, c.ResourceID, src); err != nil {
		return 0, fmt.Errorf("calendar: clear imported busy: %w", err)
	}
	n := 0
	for _, b := range blocks {
		row := &models.BusyBlock{
			ResourceID: c.ResourceID, StartAt: b.Start.UTC(), EndAt: b.End.UTC(),
			Source: src, Note: b.Note, ExternalKey: b.ExternalKey,
		}
		row.TenantID = sc.TenantID
		row.PartitionID = sc.PartitionID
		if err := s.Busy.UpsertExternal(ctx, row); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

const (
	// defaultExportLease is how long one drain holds an export row; each row
	// renews it right before its export (a provider call has a 30 s timeout).
	defaultExportLease = 5 * time.Minute
	// exportBatch rows are claimed at a time, so few rows wait on one lease.
	exportBatch        = 10
	defaultExportRetry = 30 * time.Second
	exportRetryCap     = time.Hour
)

// DrainExportOutbox pushes pending export actions. Returns (sent, errors).
// Both entry points (the sync worker and TriggerSync) and every pod go
// through the same claim, so a row is exported by one drain.
func (s *Service) DrainExportOutbox(ctx context.Context, limit int) (int, int) {
	if s.SyncOutbox == nil {
		return 0, 0
	}
	lease := s.ExportLease
	if lease <= 0 {
		lease = defaultExportLease
	}
	sent, errs := 0, 0
	for done := 0; done < limit; {
		rows, err := s.SyncOutbox.Claim(ctx, min(exportBatch, limit-done), lease)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("calendar: claim sync outbox")
			return sent, errs + 1
		}
		if len(rows) == 0 {
			break
		}
		done += len(rows)
		for _, row := range rows {
			n, e := s.exportRow(ctx, row, lease)
			sent += n
			errs += e
		}
	}
	return sent, errs
}

// exportRow delivers one claimed row. It renews the row's lease first: if
// the lease lapsed and another drain reclaimed the row, that drain exports
// it, not this one.
func (s *Service) exportRow(ctx context.Context, row *models.SyncOutbox, lease time.Duration) (sent, errs int) {
	log := util.Log(ctx).WithField("outbox_id", row.ID)
	if err := s.SyncOutbox.Renew(ctx, row.ID, row.ClaimToken, lease); err != nil {
		log.WithError(err).Debug("calendar: export row reclaimed by another drain; skipped")
		return 0, 0
	}
	if err := s.deliverExport(ctx, row); err != nil {
		base := s.ExportRetryBase
		if base <= 0 {
			base = defaultExportRetry
		}
		retry := leasedoutbox.Backoff(base, exportRetryCap, row.Attempts)
		if markErr := s.SyncOutbox.MarkFailed(ctx, row.ID, row.ClaimToken, err.Error(), retry); markErr != nil {
			log.WithError(markErr).Warn("calendar: sync outbox mark failed")
		}
		return 0, 1
	}
	if err := s.SyncOutbox.MarkSent(ctx, row.ID, row.ClaimToken); err != nil {
		log.WithError(err).Warn("calendar: sync outbox mark sent")
	}
	return 1, 0
}

func (s *Service) deliverExport(ctx context.Context, row *models.SyncOutbox) error {
	conn, err := s.Connections.GetInPartition(ctx, row.TenantID, row.PartitionID, row.ConnectionID)
	if err != nil {
		return err
	}
	if conn == nil || !conn.ExportBookings {
		return nil
	}
	p := s.Providers.Get(conn.Provider)
	if p == nil || !p.Ready() {
		return fmt.Errorf("calendar: provider %s not ready for export", conn.Provider)
	}
	b, err := s.Bookings.GetInPartition(ctx, row.TenantID, row.PartitionID, row.BookingID)
	if err != nil {
		return err
	}
	if b == nil {
		return nil
	}
	lines, err := s.Lines.ListByBooking(ctx, b.ID)
	if err != nil {
		return err
	}
	var line *models.BookingLine
	for _, ln := range lines {
		if ln.ResourceID == conn.ResourceID {
			line = ln
			break
		}
	}
	if row.Action == models.ActionDelete {
		if line == nil || line.ExternalEventID == "" {
			return nil
		}
		return p.DeleteExport(ctx, conn, line.ExternalEventID)
	}
	ev := models.BookingToExternalEvent(b, line)
	ev.IdempotencyKey = models.ExportKey(conn.ID, ev.UID)
	extID, err := p.ExportBooking(ctx, conn, ev)
	if err != nil {
		return err
	}
	if line != nil && extID != "" {
		line.ExternalEventID = extID
		if _, err := s.Lines.Update(ctx, line, "external_event_id", "modified_at", "modified_by"); err != nil {
			return fmt.Errorf("calendar: record exported event id: %w", err)
		}
	}
	return nil
}

func (s *Service) enqueueExports(ctx context.Context, sc Scope, b *models.Booking, lines []*models.BookingLine) {
	if s.SyncOutbox == nil || s.Connections == nil {
		return
	}
	for _, ln := range lines {
		conns, err := s.Connections.ListByResource(ctx, sc.TenantID, sc.PartitionID, ln.ResourceID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("booking_id", b.ID).Error("calendar: list connections for export")
			continue
		}
		for _, c := range conns {
			if !c.ExportBookings || c.Status == models.ConnDisabled {
				continue
			}
			if err := s.SyncOutbox.Create(ctx, &models.SyncOutbox{
				ConnectionID: c.ID, BookingID: b.ID, Action: models.ActionUpsert,
				Status: models.OutboxPending,
			}); err != nil {
				util.Log(ctx).WithError(err).WithField("booking_id", b.ID).WithField("connection_id", c.ID).
					Error("calendar: export intent not recorded; the booking will not reach the external calendar")
			}
		}
	}
}

func (s *Service) enqueueDeletes(ctx context.Context, sc Scope, b *models.Booking, lines []*models.BookingLine) {
	if s.SyncOutbox == nil || s.Connections == nil {
		return
	}
	for _, ln := range lines {
		if ln.ExternalEventID == "" {
			continue
		}
		conns, err := s.Connections.ListByResource(ctx, sc.TenantID, sc.PartitionID, ln.ResourceID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("booking_id", b.ID).Error("calendar: list connections for export")
			continue
		}
		for _, c := range conns {
			if !c.ExportBookings {
				continue
			}
			if err := s.SyncOutbox.Create(ctx, &models.SyncOutbox{
				ConnectionID: c.ID, BookingID: b.ID, Action: models.ActionDelete,
				Status: models.OutboxPending,
			}); err != nil {
				util.Log(ctx).WithError(err).WithField("booking_id", b.ID).WithField("connection_id", c.ID).
					Error("calendar: export intent not recorded; the booking will not reach the external calendar")
			}
		}
	}
}

func (s *Service) buildDemands(ctx context.Context, sc Scope, resourceIDs []string, qty map[string]int) ([]models.ResourceDemand, error) {
	demands := make([]models.ResourceDemand, 0, len(resourceIDs))
	seen := map[string]struct{}{}
	for _, id := range resourceIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		res, err := s.Resources.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
		if err != nil {
			return nil, err
		}
		if res == nil || res.Status != models.ResourceActive {
			return nil, fmt.Errorf("%w: resource %s", models.ErrNotFound, id)
		}
		av, err := s.Availability.GetByResource(ctx, sc.TenantID, sc.PartitionID, id)
		if err != nil {
			return nil, err
		}
		if av == nil || av.RulesJSON == "" || av.RulesJSON == "[]" {
			return nil, fmt.Errorf("%w: empty availability for resource %s", models.ErrInvalid, id)
		}
		var rules []models.WeekRule
		if err := json.Unmarshal([]byte(av.RulesJSON), &rules); err != nil {
			return nil, fmt.Errorf("calendar: availability rules of %s: %w", id, err)
		}
		var ex []models.ExceptionDay
		if av.ExceptionsJSON != "" {
			if err := json.Unmarshal([]byte(av.ExceptionsJSON), &ex); err != nil {
				return nil, fmt.Errorf("calendar: availability exceptions of %s: %w", id, err)
			}
		}
		q := 1
		if qty != nil && qty[id] > 0 {
			q = qty[id]
		}
		tz := av.Timezone
		if tz == "" {
			tz = res.Timezone
		}
		demands = append(demands, models.ResourceDemand{
			ResourceID: id, Capacity: res.Capacity, Quantity: q,
			Rules: rules, Exceptions: ex, Timezone: tz,
		})
	}
	return demands, nil
}

func (s *Service) busyMap(ctx context.Context, sc Scope, resourceIDs []string, from, to time.Time) (map[string][]models.BusyInterval, error) {
	return s.busyMapExcludingBooking(ctx, sc, resourceIDs, from, to, "")
}

func (s *Service) busyMapExcludingBooking(ctx context.Context, sc Scope, resourceIDs []string, from, to time.Time, excludeBookingID string) (map[string][]models.BusyInterval, error) {
	return s.Bookings.BusyIntervals(ctx, sc.TenantID, sc.PartitionID, resourceIDs, from, to, excludeBookingID)
}
