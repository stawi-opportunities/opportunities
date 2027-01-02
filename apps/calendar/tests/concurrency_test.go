package tests

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/repository"
)

// bookableResource creates a capacity-1 resource open weekdays 09-17 in
// the actor's partition and returns it with its first free slot.
func (s *BusinessSuite) bookableResource(actor context.Context, deps *Deps, subject string) (*models.Resource, models.Slot) {
	t := s.T()
	res, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: subject, Timezone: "UTC", Capacity: 1,
	})
	require.NoError(t, err)
	_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{
		ResourceID: res.ID, Timezone: "UTC", Rules: weekdays9to5(),
	})
	require.NoError(t, err)
	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.NotEmpty(t, slots)
	return res, slots[0]
}

// H9 regression: before the reservation lock, 8 concurrent bookings of one
// capacity-1 slot produced 5 bookings.
func (s *BusinessSuite) TestCreateBooking_ConcurrentCallsNeverOverbook() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, tenancy.ModeHybrid)
	tenant := "t-race-" + util.IDString()
	actor := ClaimsContext(ctx, tenant, "p1", "recruiter-1")
	res, slot := s.bookableResource(actor, deps, "prof-race")

	const callers = 8
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		booked    []string
		conflicts int
		others    []error
	)
	start := make(chan struct{})
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			b, _, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
				Lines: []models.BookingLine{{ResourceID: res.ID, Quantity: 1}},
				Start: slot.Start, End: slot.End, Status: models.BookingConfirmed,
				IdempotencyKey: "race-" + string(rune('a'+i)),
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				booked = append(booked, b.ID)
			case strings.Contains(err.Error(), models.ErrConflict.Error()):
				conflicts++
			default:
				others = append(others, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	require.Empty(t, others, "only success or conflict is acceptable")
	require.Len(t, booked, 1, "a capacity-1 slot is booked exactly once")
	require.Equal(t, callers-1, conflicts)

	busy, err := deps.Svc.ListBusy(actor, []string{res.ID}, slot.Start, slot.End)
	require.NoError(t, err)
	require.Len(t, busy, 1, "one booked unit on the resource")
}

// Retries of one request (same idempotency key) racing each other return
// one booking, never a duplicate and never a spurious conflict.
func (s *BusinessSuite) TestCreateBooking_ConcurrentRetriesOfOneKeyReturnOneBooking() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, tenancy.ModeHybrid)
	tenant := "t-idem-" + util.IDString()
	actor := ClaimsContext(ctx, tenant, "p1", "recruiter-1")
	res, slot := s.bookableResource(actor, deps, "prof-idem")

	const callers = 8
	ids := make([]string, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			b, lines, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
				Lines: []models.BookingLine{{ResourceID: res.ID}},
				Start: slot.Start, End: slot.End, IdempotencyKey: "ats_interview_same",
			})
			errs[i] = err
			if err == nil {
				ids[i] = b.ID
				if len(lines) != 1 {
					errs[i] = fmt.Errorf("booking %s returned with %d lines, want 1", b.ID, len(lines))
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	for i := range callers {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i], "every retry returns the same booking")
	}

	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var n int64
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).Model(&models.Booking{}).
		Where("tenant_id = ? AND idempotency_key = ?", tenant, "ats_interview_same").Count(&n).Error)
	require.EqualValues(t, 1, n)
}

// The idempotency key is unique per partition, not globally, and the
// resource subject is unique per partition too (H10: the indexes were
// global, so a second employer could not have a resource for a profile).
func (s *BusinessSuite) TestUniqueIndexes_AreTenantScoped() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, tenancy.ModeHybrid)
	suffix := util.IDString()
	employerA := ClaimsContext(ctx, "t-a-"+suffix, "p1", "recruiter-a")
	employerB := ClaimsContext(ctx, "t-b-"+suffix, "p1", "recruiter-b")

	resA, slotA := s.bookableResource(employerA, deps, "prof-shared")
	resB, slotB := s.bookableResource(employerB, deps, "prof-shared")
	require.NotEqual(t, resA.ID, resB.ID, "each employer gets its own resource for the profile")

	bA, _, err := deps.Svc.CreateBooking(employerA, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: resA.ID}}, Start: slotA.Start, End: slotA.End,
		IdempotencyKey: "shared-key",
	})
	require.NoError(t, err)
	bB, _, err := deps.Svc.CreateBooking(employerB, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: resB.ID}}, Start: slotB.Start, End: slotB.End,
		IdempotencyKey: "shared-key",
	})
	require.NoError(t, err)
	require.NotEqual(t, bA.ID, bB.ID, "the same key in another tenant is a different booking")

	// Employer B cannot see employer A's resource.
	_, err = deps.Svc.GetResource(employerB, resA.ID)
	require.ErrorIs(t, err, models.ErrNotFound)
}

func (s *BusinessSuite) TestConfirmHold_LosesToAConfirmedBookingOfTheSameSlot() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, tenancy.ModeHybrid)
	actor := ClaimsContext(ctx, "t-hold-"+util.IDString(), "p1", "recruiter-1")
	res, slot := s.bookableResource(actor, deps, "prof-hold")

	hold, _, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: res.ID}}, Start: slot.Start, End: slot.End,
		Status: models.BookingHold, HoldTTLSeconds: 600,
	})
	require.NoError(t, err)
	// The hold occupies the slot: a confirmed booking of it conflicts.
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: res.ID}}, Start: slot.Start, End: slot.End,
	})
	require.ErrorIs(t, err, models.ErrConflict)

	confirmed, _, err := deps.Svc.ConfirmBooking(actor, hold.ID)
	require.NoError(t, err)
	require.Equal(t, models.BookingConfirmed, confirmed.Status)
	require.Nil(t, confirmed.HoldExpiresAt)
}

func (s *BusinessSuite) TestListSlots_WindowIsBounded() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	actor := ClaimsContext(ctx, "t-win-"+util.IDString(), "p1", "recruiter-1")
	res, _ := s.bookableResource(actor, deps, "prof-win")

	now := time.Now().UTC()
	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, now, now.AddDate(10, 0, 0))
	require.NoError(t, err, "a ten-year window is clamped, not rejected")
	require.NotEmpty(t, slots)
	last := slots[len(slots)-1]
	require.LessOrEqual(t, last.End.Sub(now), models.MaxSlotWindow+24*time.Hour)

	_, err = deps.Svc.ListSlots(actor, []string{res.ID}, 30, now, now.Add(-time.Hour))
	require.ErrorIs(t, err, models.ErrInvalid)
	_, err = deps.Svc.ListSlots(actor, []string{res.ID}, models.MaxSlotDurationMin+1, now, now.AddDate(0, 0, 1))
	require.ErrorIs(t, err, models.ErrInvalid)
	_, err = deps.Svc.ListBusy(actor, []string{res.ID}, now, now.AddDate(1, 0, 0))
	require.ErrorIs(t, err, models.ErrInvalid)
}

func (s *BusinessSuite) TestListResources_PagesWithoutGapsOrRepeats() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	actor := ClaimsContext(ctx, "t-page-"+util.IDString(), "p1", "recruiter-1")
	want := map[string]bool{}
	for i := range 5 {
		r, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
			Type: "room", SubjectKind: "external", SubjectID: "room-" + string(rune('a'+i)),
		})
		require.NoError(t, err)
		want[r.ID] = true
	}
	seen := map[string]bool{}
	token := ""
	for range 10 {
		rows, next, err := deps.Svc.ListResources(actor, business.ListResourcesInput{PageSize: 2, PageToken: token})
		require.NoError(t, err)
		require.LessOrEqual(t, len(rows), 2)
		for _, r := range rows {
			require.False(t, seen[r.ID], "no resource repeats across pages")
			seen[r.ID] = true
		}
		if next == "" {
			break
		}
		token = next
	}
	require.Equal(t, want, seen)

	_, _, err := deps.Svc.ListResources(actor, business.ListResourcesInput{PageToken: "not-a-token"})
	require.ErrorIs(t, err, models.ErrInvalid)
}

// Re-running the migration on a database the unlocked CreateBooking left
// with duplicate idempotency keys keeps the oldest booking's key, clears
// the rest, and builds the tenant-scoped unique index; the global indexes
// are gone.
func (s *BusinessSuite) TestMigrate_RepairsDuplicateKeysAndRetiresGlobalIndexes() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	owner := s.OwnerDatastore(t, deps)
	db := owner.GetPool(ctx, datastore.DefaultPoolName).DB(repository.SystemScope(ctx, "test"), false)
	m := db.Migrator()
	require.True(t, m.HasIndex(&models.Booking{}, "cal_booking_tenant_idem"))
	require.True(t, m.HasIndex(&models.Resource{}, "cal_res_tenant_subject"))
	require.True(t, m.HasIndex(&models.Availability{}, "cal_avail_tenant_res"))
	require.False(t, m.HasIndex(&models.Resource{}, "cal_res_subject"))
	require.False(t, m.HasIndex(&models.Availability{}, "cal_avail_res"))

	// Simulate the pre-fix state: no unique index, two bookings, one key.
	require.NoError(t, m.DropIndex(&models.Booking{}, "cal_booking_tenant_idem"))
	actor := ClaimsContext(ctx, "t-mig-"+util.IDString(), "p1", "recruiter-1")
	first := &models.Booking{StartAt: time.Now(), EndAt: time.Now().Add(time.Hour), IdempotencyKey: "dup", MetadataJSON: "{}"}
	second := &models.Booking{StartAt: time.Now(), EndAt: time.Now().Add(time.Hour), IdempotencyKey: "dup", MetadataJSON: "{}"}
	require.NoError(t, deps.Svc.Bookings.Create(actor, first))
	require.NoError(t, deps.Svc.Bookings.Create(actor, second))

	require.NoError(t, repository.Migrate(ctx, owner, "../migrations/0001"))
	require.True(t, m.HasIndex(&models.Booking{}, "cal_booking_tenant_idem"))

	var keys []string
	require.NoError(t, db.Model(&models.Booking{}).Where("id IN ?", []string{first.ID, second.ID}).
		Order("id").Pluck("idempotency_key", &keys).Error)
	require.Equal(t, []string{"dup", ""}, keys, "the oldest booking keeps the key")
}

// A canceled booking or a lapsed hold does not "replay" for its key: the
// retry books the slot again, and reusing a key for another time is a
// conflict, not a silent replay of the old booking.
func (s *BusinessSuite) TestCreateBooking_KeyOfACanceledBookingBooksAgain() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, tenancy.ModeHybrid)
	actor := ClaimsContext(ctx, "t-replay-"+util.IDString(), "p1", "recruiter-1")
	res, slot := s.bookableResource(actor, deps, "prof-replay")
	in := business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: res.ID}}, Start: slot.Start, End: slot.End,
		IdempotencyKey: "ats_interview_x",
	}
	first, _, err := deps.Svc.CreateBooking(actor, in)
	require.NoError(t, err)
	_, _, err = deps.Svc.CancelBooking(actor, first.ID, "rollback")
	require.NoError(t, err)

	second, _, err := deps.Svc.CreateBooking(actor, in)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID, "the canceled booking is not replayed")
	require.Equal(t, models.BookingConfirmed, second.Status)

	other := in
	other.Start, other.End = slot.Start.Add(time.Hour), slot.End.Add(time.Hour)
	_, _, err = deps.Svc.CreateBooking(actor, other)
	require.ErrorIs(t, err, models.ErrConflict, "the key belongs to another time")

	// A lapsed hold frees its key too.
	hold := in
	hold.IdempotencyKey, hold.Status, hold.HoldTTLSeconds = "hold-key", models.BookingHold, 1
	hold.Start, hold.End = slot.Start.Add(2*time.Hour), slot.End.Add(2*time.Hour)
	h, _, err := deps.Svc.CreateBooking(actor, hold)
	require.NoError(t, err)
	time.Sleep(1100 * time.Millisecond)
	again, _, err := deps.Svc.CreateBooking(actor, hold)
	require.NoError(t, err)
	require.NotEqual(t, h.ID, again.ID)
}

// Concurrent confirmations of two holds that fit together both land and keep
// their capacity check serialised on the guarded reservation path.
func (s *BusinessSuite) TestConfirmBooking_ConcurrentHoldsBothConfirm() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, tenancy.ModeHybrid)
	tenant := "t-confirm-" + util.IDString()
	actor := ClaimsContext(ctx, tenant, "p1", "recruiter-1")
	res, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof-confirm", Timezone: "UTC", Capacity: 2,
	})
	require.NoError(t, err)
	_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{
		ResourceID: res.ID, Timezone: "UTC", Rules: weekdays9to5(),
	})
	require.NoError(t, err)
	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.NotEmpty(t, slots)
	slot := slots[0]

	mk := func(key string) string {
		b, _, err := deps.Svc.CreateBooking(actor, business.CreateBookingInput{
			Lines: []models.BookingLine{{ResourceID: res.ID, Quantity: 1}},
			Start: slot.Start, End: slot.End, Status: models.BookingHold,
			HoldTTLSeconds: 600, IdempotencyKey: key,
		})
		require.NoError(t, err)
		return b.ID
	}
	first, second := mk("hold-a"), mk("hold-b")

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, 2)
	for i, id := range []string{first, second} {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			<-start
			_, _, errs[i] = deps.Svc.ConfirmBooking(actor, id)
		}(i, id)
	}
	close(start)
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	busy, err := deps.Svc.ListBusy(actor, []string{res.ID}, slot.Start, slot.End)
	require.NoError(t, err)
	require.Len(t, busy, 2, "both confirmed holds occupy one unit each")
}
