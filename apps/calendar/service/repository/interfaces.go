package repository

import (
	"context"
	"time"

	"github.com/pitabwire/frame/v3/datastore"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
)

type ResourceRepository interface {
	datastore.BaseRepository[*models.Resource]
	GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Resource, error)
	GetBySubject(ctx context.Context, tenantID, partitionID, kind, subjectID string) (*models.Resource, error)
	List(ctx context.Context, f ResourceFilter) ([]*models.Resource, error)
}

type AvailabilityRepository interface {
	datastore.BaseRepository[*models.Availability]
	GetByResource(ctx context.Context, tenantID, partitionID, resourceID string) (*models.Availability, error)
	UpsertForResource(ctx context.Context, a *models.Availability) error
}

type BusyRepository interface {
	datastore.BaseRepository[*models.BusyBlock]
	ListInRange(ctx context.Context, tenantID, partitionID string, resourceIDs []string, from, to time.Time) ([]*models.BusyBlock, error)
	UpsertExternal(ctx context.Context, b *models.BusyBlock) error
	DeleteBySourcePrefix(ctx context.Context, tenantID, partitionID, resourceID, sourcePrefix string) error
}

type BookingRepository interface {
	datastore.BaseRepository[*models.Booking]
	GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Booking, error)
	GetByIdempotency(ctx context.Context, tenantID, partitionID, key string) (*models.Booking, error)
	ListOverlapping(ctx context.Context, tenantID, partitionID string, resourceIDs []string, from, to time.Time) ([]*models.Booking, error)
	// Reserve inserts a booking with its lines atomically, serialised per
	// resource, if it still fits; see bookingRepository.Reserve.
	Reserve(ctx context.Context, req ReserveRequest) (*models.Booking, []*models.BookingLine, bool, error)
	// ConfirmHold confirms a hold under the same locks as Reserve.
	ConfirmHold(ctx context.Context, tenantID, partitionID string, b *models.Booking, resourceIDs []string,
		fits func(busy map[string][]models.BusyInterval) bool) error
	// BusyIntervals is busy time per resource (blocks + booked units).
	BusyIntervals(ctx context.Context, tenantID, partitionID string, resourceIDs []string, from, to time.Time,
		excludeBookingID string) (map[string][]models.BusyInterval, error)
}

type BookingLineRepository interface {
	datastore.BaseRepository[*models.BookingLine]
	ListByBooking(ctx context.Context, bookingID string) ([]*models.BookingLine, error)
	ListByBookings(ctx context.Context, bookingIDs []string) ([]*models.BookingLine, error)
}

type ExternalConnectionRepository interface {
	datastore.BaseRepository[*models.ExternalConnection]
	GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.ExternalConnection, error)
	ListActive(ctx context.Context, tenantID, partitionID string) ([]*models.ExternalConnection, error)
	ListByResource(ctx context.Context, tenantID, partitionID, resourceID string) ([]*models.ExternalConnection, error)
}

type SyncOutboxRepository interface {
	datastore.BaseRepository[*models.SyncOutbox]
	ListPending(ctx context.Context, limit int) ([]*models.SyncOutbox, error)
	// Claim leases up to limit deliverable rows (pending, or sending with an
	// expired lease) to one caller and counts the attempt. Concurrent drains
	// never get the same row.
	Claim(ctx context.Context, limit int, lease time.Duration) ([]*models.SyncOutbox, error)
	// Renew extends the caller's lease on one row; call it right before
	// exporting the row and skip the row on error.
	Renew(ctx context.Context, id, claimToken string, lease time.Duration) error
	// MarkSent and MarkFailed release a row the caller holds (status sending
	// and its claim token); anything else is an error. A failed row is
	// retried after retryAfter.
	MarkSent(ctx context.Context, id, claimToken string) error
	MarkFailed(ctx context.Context, id, claimToken, errMsg string, retryAfter time.Duration) error
}
