package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
)

// ReserveRequest is one booking to insert if its interval still fits.
type ReserveRequest struct {
	TenantID, PartitionID string
	Booking               *models.Booking
	Lines                 []*models.BookingLine
	// Fits reports whether the interval has capacity given the busy
	// intervals read inside the reservation transaction.
	Fits func(busy map[string][]models.BusyInterval) bool
}

// ErrNoCapacity means the requested interval no longer fits.
var ErrNoCapacity = errors.New("calendar: slot not available")

// Reserve inserts the booking and its lines in one transaction that claims
// optimistic guards per resource (sorted, so two reservations cannot
// deadlock) and on the idempotency key. Within the claims it replays an
// existing booking with the same idempotency key, re-reads busy time and
// calls Fits. Concurrent reservations of one resource therefore serialise
// via the guard's compare-and-set: a capacity-1 slot is booked once.
//
// replayed is true when an existing booking was returned for the key.
func (r *bookingRepository) Reserve(ctx context.Context, req ReserveRequest) (
	booking *models.Booking, lines []*models.BookingLine, replayed bool, err error,
) {
	b := req.Booking
	if b == nil || len(req.Lines) == 0 || req.Fits == nil {
		return nil, nil, false, fmt.Errorf("%w: booking, lines and capacity check required", models.ErrInvalid)
	}
	resourceIDs := make([]string, 0, len(req.Lines))
	for _, ln := range req.Lines {
		resourceIDs = append(resourceIDs, ln.ResourceID)
	}
	slices.Sort(resourceIDs)
	resourceIDs = slices.Compact(resourceIDs)

	err = r.Pool().DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		scope := req.TenantID + ":" + req.PartitionID + ":"
		if b.IdempotencyKey != "" {
			if err := claimReservation(tx, "cal_booking_idem:"+scope+b.IdempotencyKey); err != nil {
				return err
			}
			existing, err := bookingByIdempotency(tx, req.TenantID, req.PartitionID, b.IdempotencyKey)
			if err != nil {
				return err
			}
			if existing != nil && !holdsTime(existing, time.Now().UTC()) {
				// A canceled booking or a lapsed hold no longer holds the
				// slot: free its key so this request books afresh (and
				// never "replays" a booking that blocks nothing).
				if err := tx.Table(models.Booking{}.TableName()).Where("id = ?", existing.ID).
					Update("idempotency_key", "").Error; err != nil {
					return fmt.Errorf("calendar: release idempotency key: %w", err)
				}
				existing = nil
			}
			if existing != nil && (!existing.StartAt.Equal(b.StartAt) || !existing.EndAt.Equal(b.EndAt)) {
				return fmt.Errorf("%w: idempotency key already used for another time", models.ErrConflict)
			}
			if existing != nil {
				var got []*models.BookingLine
				if err := tx.Where("booking_id = ?", existing.ID).Find(&got).Error; err != nil {
					return fmt.Errorf("calendar: list lines: %w", err)
				}
				booking, lines, replayed = existing, got, true
				return nil
			}
		}
		for _, id := range resourceIDs {
			if err := claimReservation(tx, "cal_resource:"+scope+id); err != nil {
				return err
			}
		}
		busy, err := loadBusy(tx, req.TenantID, req.PartitionID, resourceIDs, b.StartAt, b.EndAt, "")
		if err != nil {
			return err
		}
		if !req.Fits(busy) {
			return ErrNoCapacity
		}
		if err := tx.Create(b).Error; err != nil {
			return fmt.Errorf("calendar: create booking: %w", err)
		}
		for _, ln := range req.Lines {
			ln.BookingID = b.ID
			ln.TenantID, ln.PartitionID = b.TenantID, b.PartitionID
			if err := tx.Create(ln).Error; err != nil {
				return fmt.Errorf("calendar: create booking line: %w", err)
			}
		}
		booking, lines = b, req.Lines
		return nil
	})
	if errors.Is(err, ErrNoCapacity) {
		return nil, nil, false, fmt.Errorf("%w: %w", models.ErrConflict, err)
	}
	if err != nil && data.ErrorIsDuplicateKey(err) {
		// Only reachable if the key was inserted outside Reserve.
		return nil, nil, false, fmt.Errorf("%w: idempotency key already used", models.ErrConflict)
	}
	if err != nil {
		return nil, nil, false, err
	}
	return booking, lines, replayed, nil
}

// BusyIntervals returns busy time per resource over [from, to): busy
// blocks plus one interval per booked unit of live bookings, leaving out
// excludeBookingID.
func (r *bookingRepository) BusyIntervals(ctx context.Context, tenantID, partitionID string, resourceIDs []string, from, to time.Time, excludeBookingID string) (map[string][]models.BusyInterval, error) {
	return loadBusy(r.Pool().DB(ctx, true), tenantID, partitionID, resourceIDs, from, to, excludeBookingID)
}

// holdsTime reports whether b still occupies its interval.
func holdsTime(b *models.Booking, now time.Time) bool {
	switch b.Status {
	case models.BookingConfirmed:
		return true
	case models.BookingHold:
		return b.HoldExpiresAt == nil || b.HoldExpiresAt.After(now)
	default:
		return false
	}
}

func claimReservation(tx *gorm.DB, key string) error {
	if err := dataguard.Claim(tx, key); err != nil {
		return fmt.Errorf("calendar: reservation claim: %w", err)
	}
	return nil
}

func bookingByIdempotency(db *gorm.DB, tenantID, partitionID, key string) (*models.Booking, error) {
	var b models.Booking
	err := db.Where("tenant_id = ? AND partition_id = ? AND idempotency_key = ?", tenantID, partitionID, key).
		First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("calendar: get booking by idempotency: %w", err)
	}
	return &b, nil
}

func loadBusy(db *gorm.DB, tenantID, partitionID string, resourceIDs []string, from, to time.Time, excludeBookingID string) (map[string][]models.BusyInterval, error) {
	out := map[string][]models.BusyInterval{}
	if len(resourceIDs) == 0 {
		return out, nil
	}
	var blocks []*models.BusyBlock
	if err := db.Where("tenant_id = ? AND partition_id = ? AND resource_id IN ? AND start_at < ? AND end_at > ?",
		tenantID, partitionID, resourceIDs, to, from).Find(&blocks).Error; err != nil {
		return nil, fmt.Errorf("calendar: list busy: %w", err)
	}
	for _, b := range blocks {
		out[b.ResourceID] = append(out[b.ResourceID], models.BusyInterval{
			ResourceID: b.ResourceID, Start: b.StartAt, End: b.EndAt, Source: b.Source, Note: b.Note,
		})
	}

	type bookedUnit struct {
		ResourceID    string
		Quantity      int
		StartAt       time.Time
		EndAt         time.Time
		Status        string
		HoldExpiresAt *time.Time
	}
	var units []bookedUnit
	q := db.Table(models.BookingLine{}.TableName()+" AS l").
		Select("l.resource_id, l.quantity, b.start_at, b.end_at, b.status, b.hold_expires_at").
		Joins("JOIN "+models.Booking{}.TableName()+" AS b ON b.id = l.booking_id AND b.deleted_at IS NULL").
		Where("l.deleted_at IS NULL AND l.resource_id IN ?", resourceIDs).
		Where("b.tenant_id = ? AND b.partition_id = ?", tenantID, partitionID).
		Where("b.status IN ? AND b.start_at < ? AND b.end_at > ?",
			[]string{models.BookingHold, models.BookingConfirmed}, to, from)
	if excludeBookingID != "" {
		q = q.Where("b.id <> ?", excludeBookingID)
	}
	if err := q.Scan(&units).Error; err != nil {
		return nil, fmt.Errorf("calendar: list booked time: %w", err)
	}
	now := time.Now().UTC()
	for _, u := range units {
		if u.Status == models.BookingHold && u.HoldExpiresAt != nil && u.HoldExpiresAt.Before(now) {
			continue
		}
		n := max(u.Quantity, 1)
		for range n {
			out[u.ResourceID] = append(out[u.ResourceID], models.BusyInterval{
				ResourceID: u.ResourceID, Start: u.StartAt, End: u.EndAt, Source: "booking",
			})
		}
	}
	return out, nil
}

// ConfirmHold turns hold b into a confirmed booking if its interval still
// fits, under the same per-resource locks as Reserve.
func (r *bookingRepository) ConfirmHold(ctx context.Context, tenantID, partitionID string, b *models.Booking,
	resourceIDs []string, fits func(busy map[string][]models.BusyInterval) bool,
) error {
	ids := slices.Clone(resourceIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	err := r.Pool().DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		scope := tenantID + ":" + partitionID + ":"
		for _, id := range ids {
			if err := claimReservation(tx, "cal_resource:"+scope+id); err != nil {
				return err
			}
		}
		busy, err := loadBusy(tx, tenantID, partitionID, ids, b.StartAt, b.EndAt, b.ID)
		if err != nil {
			return err
		}
		if !fits(busy) {
			return ErrNoCapacity
		}
		res := tx.Model(b).Where("id = ? AND status = ?", b.ID, models.BookingHold).
			Updates(map[string]any{"status": models.BookingConfirmed, "hold_expires_at": nil, "modified_at": time.Now().UTC()})
		if res.Error != nil {
			return fmt.Errorf("calendar: confirm booking: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: booking is no longer a hold", models.ErrConflict)
		}
		return nil
	})
	if errors.Is(err, ErrNoCapacity) {
		return fmt.Errorf("%w: slot no longer available", models.ErrConflict)
	}
	if err != nil {
		return err
	}
	b.Status = models.BookingConfirmed
	b.HoldExpiresAt = nil
	return nil
}
