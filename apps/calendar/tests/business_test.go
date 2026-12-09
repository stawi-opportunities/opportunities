package tests

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/repository"
)

type BusinessSuite struct {
	CalendarBaseTestSuite
}

func TestBusinessSuite(t *testing.T) {
	suite.Run(t, new(BusinessSuite))
}

func weekdays9to5() []models.WeekRule {
	var rules []models.WeekRule
	for d := 1; d <= 5; d++ {
		rules = append(rules, models.WeekRule{Weekday: d, Start: "09:00", End: "17:00"})
	}
	return rules
}

func (s *BusinessSuite) TestResourceSlotsBookConflictAndICS() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	actor := ClaimsContext(ctx, "t1", "p1", "user-1")

	// Person + room
	person, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof_recruiter",
		DisplayName: "Recruiter", Timezone: "UTC", Capacity: 1,
	})
	require.NoError(t, err)
	room, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "room", SubjectKind: "external", SubjectID: "room-3a",
		DisplayName: "Room 3A", Capacity: 1,
	})
	require.NoError(t, err)

	// Equipment with capacity 2
	kit, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "equipment", SubjectKind: "inventory", SubjectID: "cam-kit",
		DisplayName: "Camera kit", Capacity: 2,
	})
	require.NoError(t, err)

	for _, id := range []string{person.ID, room.ID, kit.ID} {
		_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{
			ResourceID: id, Timezone: "UTC", Rules: weekdays9to5(),
		})
		require.NoError(t, err)
	}

	// Multi-resource slots
	slots, err := deps.Svc.ListSlots(actor, []string{person.ID, room.ID, kit.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.NotEmpty(t, slots)

	// Book exclusive person+room
	b, lines, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{
			{ResourceID: person.ID, Quantity: 1},
			{ResourceID: room.ID, Quantity: 1},
		},
		Start: slots[0].Start, End: slots[0].End,
		Status: models.BookingConfirmed, Source: "ats", SourceRef: "interview:1",
		Title: "Interview", IdempotencyKey: "book-1",
	})
	require.NoError(t, err)
	require.Len(t, lines, 2)
	require.Equal(t, models.BookingConfirmed, b.Status)

	// Idempotent replay
	b2, _, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: person.ID}},
		Start: slots[0].Start, End: slots[0].End,
		IdempotencyKey: "book-1",
	})
	require.NoError(t, err)
	require.Equal(t, b.ID, b2.ID)

	// Conflict on same person slot
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: person.ID}},
		Start: slots[0].Start, End: slots[0].End,
		IdempotencyKey: "book-2",
	})
	require.ErrorIs(t, err, models.ErrConflict)

	// Capacity: kit can take two concurrent
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: kit.ID, Quantity: 1}},
		Start: slots[0].Start, End: slots[0].End, IdempotencyKey: "kit-1",
	})
	require.NoError(t, err)
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: kit.ID, Quantity: 1}},
		Start: slots[0].Start, End: slots[0].End, IdempotencyKey: "kit-2",
	})
	require.NoError(t, err)
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: kit.ID, Quantity: 1}},
		Start: slots[0].Start, End: slots[0].End, IdempotencyKey: "kit-3",
	})
	require.ErrorIs(t, err, models.ErrConflict)

	ics, err := deps.Svc.GetBookingICS(actor, b.ID)
	require.NoError(t, err)
	require.Contains(t, ics, "BEGIN:VCALENDAR")
}

func (s *BusinessSuite) TestHoldConfirmAndExternalSync() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	actor := ClaimsContext(ctx, "t1", "p1", "user-1")

	res, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof_a", Timezone: "UTC",
	})
	require.NoError(t, err)
	_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{
		ResourceID: res.ID, Timezone: "UTC", Rules: weekdays9to5(),
	})
	require.NoError(t, err)

	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.NotEmpty(t, slots)

	// Wire external connection first so confirmed bookings export.
	conn, err := deps.Svc.UpsertExternalConnection(actor, business.UpsertConnectionInput{
		ResourceID: res.ID, Provider: "memory",
		ExternalCalendarID: "primary", ImportBusy: true, ExportBookings: true,
	})
	require.NoError(t, err)

	hold, _, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: res.ID}},
		Start: slots[0].Start, End: slots[0].End,
		Status: models.BookingHold, HoldTTLSeconds: 600, IdempotencyKey: "hold-1",
	})
	require.NoError(t, err)
	require.Equal(t, models.BookingHold, hold.Status)

	// Second hold same slot conflicts
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: res.ID}},
		Start: slots[0].Start, End: slots[0].End,
		Status: models.BookingHold, IdempotencyKey: "hold-2",
	})
	require.ErrorIs(t, err, models.ErrConflict)

	confirmed, _, err := deps.Svc.ConfirmBooking(actor, hold.ID)
	require.NoError(t, err)
	require.Equal(t, models.BookingConfirmed, confirmed.Status)

	sent, errs := deps.Svc.DrainExportOutbox(ctx, 20)
	require.Equal(t, 0, errs)
	require.GreaterOrEqual(t, sent, 1)
	require.NotEmpty(t, deps.Memory.Events)

	// A delivered export must be closed: a second drain must not re-export it.
	sentAgain, errsAgain := deps.Svc.DrainExportOutbox(ctx, 20)
	require.Equal(t, 0, errsAgain)
	require.Equal(t, 0, sentAgain, "export outbox rows stay pending after a successful export")

	// Import busy from memory
	resSync, err := deps.Svc.TriggerSync(actor, conn.ID, true, false)
	require.NoError(t, err)
	require.GreaterOrEqual(t, resSync.Imported, 1)

	_, _, err = deps.Svc.CancelBooking(actor, confirmed.ID, "reschedule")
	require.NoError(t, err)
}

// I1: the calendar's two drain entry points (the sync worker and TriggerSync)
// can run at once, on one pod or two; each export intent is exported once.
func (s *BusinessSuite) TestConcurrentExportDrains_ExportEachBookingOnce() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	deps.Memory.ExportDelay = 20 * time.Millisecond
	actor := ClaimsContext(ctx, "t1", "p1", "user-2")

	res, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof_conc", Timezone: "UTC",
	})
	require.NoError(t, err)
	_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{
		ResourceID: res.ID, Timezone: "UTC", Rules: weekdays9to5(),
	})
	require.NoError(t, err)
	_, err = deps.Svc.UpsertExternalConnection(actor, business.UpsertConnectionInput{
		ResourceID: res.ID, Provider: "memory", ExternalCalendarID: "primary", ExportBookings: true,
	})
	require.NoError(t, err)
	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	booked := 0
	var lastEnd time.Time
	for _, sl := range slots {
		if booked == 3 {
			break
		}
		if sl.Start.Before(lastEnd) {
			continue // overlaps the previous booking
		}
		_, _, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
			Lines: []models.BookingLine{{ResourceID: res.ID}},
			Start: sl.Start, End: sl.End,
			Status: models.BookingConfirmed, IdempotencyKey: "conc-" + sl.Start.String(),
		})
		require.NoError(t, err)
		lastEnd = sl.End
		booked++
	}
	require.Equal(t, 3, booked)

	var wg sync.WaitGroup
	sent := make([]int, 3)
	for i := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sent[i], _ = deps.Svc.DrainExportOutbox(ctx, 100)
		}()
	}
	wg.Wait()

	require.Equal(t, 3, sent[0]+sent[1]+sent[2], "each pending export is delivered by one drain")
	require.Equal(t, 3, deps.Memory.ExportCalls(), "no booking is exported twice")
	again, _ := deps.Svc.DrainExportOutbox(ctx, 100)
	require.Zero(t, again)
}

// A drain that died holding export rows loses them when the lease expires;
// the next drain exports them.
func (s *BusinessSuite) TestExportDrain_RetriesRowsOfAnExpiredLease() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	actor := ClaimsContext(ctx, "t1", "p1", "user-3")
	res, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof_lease", Timezone: "UTC",
	})
	require.NoError(t, err)
	_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{ResourceID: res.ID, Timezone: "UTC", Rules: weekdays9to5()})
	require.NoError(t, err)
	_, err = deps.Svc.UpsertExternalConnection(actor, business.UpsertConnectionInput{
		ResourceID: res.ID, Provider: "memory", ExternalCalendarID: "primary", ExportBookings: true,
	})
	require.NoError(t, err)
	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: res.ID}}, Start: slots[0].Start, End: slots[0].End,
		Status: models.BookingConfirmed, IdempotencyKey: "lease-1",
	})
	require.NoError(t, err)

	crashed, err := deps.SyncOutbox.Claim(ctx, 100, time.Second)
	require.NoError(t, err)
	require.NotEmpty(t, crashed)
	sent, _ := deps.Svc.DrainExportOutbox(ctx, 100)
	require.Zero(t, sent, "a live lease is not taken over")

	time.Sleep(1100 * time.Millisecond)
	sent, errs := deps.Svc.DrainExportOutbox(ctx, 100)
	require.Zero(t, errs)
	require.Equal(t, len(crashed), sent)
	require.Error(t, deps.SyncOutbox.MarkSent(ctx, crashed[0].ID, crashed[0].ClaimToken), "the expired holder no longer owns the row")
}

// I-1: an export drain that holds a batch longer than its lease must not
// export the rows another drain reclaimed in the meantime (a duplicate
// external event per booking otherwise).
//
// The lease bounds one row's delivery, not the batch: each row is renewed
// right before it is delivered. So the scenario is a drain paused inside
// its first delivery while the rest of its batch lapses. The test pauses
// the first drain in the provider and lapses the other rows' leases in the
// database, instead of racing wall-clock sleeps against a short lease (a
// slow runner then stretched one delivery past the lease and the second
// drain legitimately reclaimed the in-flight row).
func (s *BusinessSuite) TestExportDrain_LeaseExpiredMidBatch_ExportsEachBookingOnce() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	actor := ClaimsContext(ctx, "t1", "p1", "user-4")
	res, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof_midbatch", Timezone: "UTC",
	})
	require.NoError(t, err)
	_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{ResourceID: res.ID, Timezone: "UTC", Rules: weekdays9to5()})
	require.NoError(t, err)
	_, err = deps.Svc.UpsertExternalConnection(actor, business.UpsertConnectionInput{
		ResourceID: res.ID, Provider: "memory", ExternalCalendarID: "primary", ExportBookings: true,
	})
	require.NoError(t, err)
	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	bookingByUID := map[string]string{}
	var lastEnd time.Time
	for _, sl := range slots {
		if len(bookingByUID) == 5 {
			break
		}
		if sl.Start.Before(lastEnd) {
			continue
		}
		b, _, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
			Lines: []models.BookingLine{{ResourceID: res.ID}}, Start: sl.Start, End: sl.End,
			Status: models.BookingConfirmed, IdempotencyKey: "midbatch-" + sl.Start.String(),
		})
		require.NoError(t, err)
		bookingByUID[b.ICSUID] = b.ID
		lastEnd = sl.End
	}
	require.Len(t, bookingByUID, 5)

	paused := make(chan string, 1)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(release) // a failed assertion must not leave the first drain parked
	// Only the first delivery parks (sync.Once would also block the second
	// drain's deliveries until the first returned).
	var parked atomic.Bool
	deps.Memory.BeforeExport = func(ev models.ExternalEvent) {
		if parked.CompareAndSwap(false, true) {
			paused <- ev.UID
			<-resume
		}
	}

	sentFirst := make(chan int, 1)
	go func() {
		n, _ := deps.Svc.DrainExportOutbox(ctx, 100)
		sentFirst <- n
	}()
	var inFlight string
	select {
	case uid := <-paused:
		inFlight = bookingByUID[uid]
	case <-time.After(30 * time.Second):
		t.Fatal("the first drain never started a delivery")
	}
	require.NotEmpty(t, inFlight)

	// The first drain holds all five rows and is delivering one; the other
	// four were claimed but not yet renewed. Their leases lapse.
	owner := s.OwnerDatastore(t, deps)
	db := owner.GetPool(ctx, datastore.DefaultPoolName).DB(repository.SystemScope(ctx, "test"), false)
	lapsed := db.Table(models.SyncOutbox{}.TableName()).
		Where("status = ? AND booking_id <> ?", models.OutboxSending, inFlight).
		Update("lease_until", time.Now().Add(-time.Minute))
	require.NoError(t, lapsed.Error)
	require.EqualValues(t, 4, lapsed.RowsAffected, "the first drain holds the rest of its batch")

	sentSecond, errsSecond := deps.Svc.DrainExportOutbox(ctx, 100)
	release()
	require.Zero(t, errsSecond)
	require.Equal(t, 4, sentSecond, "the second drain reclaims and exports the lapsed rows")
	require.Equal(t, 1, <-sentFirst, "the first drain exports only the row it still holds")

	require.Equal(t, 5, deps.Memory.ExportCalls(), "each booking is exported exactly once")
	again, _ := deps.Svc.DrainExportOutbox(ctx, 100)
	require.Zero(t, again, "every row is sent")
}
