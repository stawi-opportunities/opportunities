package jobqueue

import (
	"context"
	"fmt"
	"time"
)

// SourceSweepRecord is a committed per-source lease shared by reconciliation
// and the retention expiry sweep. It replaces the transaction-scoped advisory
// lock: workers claim it with a conditional insert/update, release it when
// done, and a crashed worker's lease expires.
type SourceSweepRecord struct {
	SourceID  string    `gorm:"primaryKey;type:varchar(20)"`
	Owner     string    `gorm:"type:text;not null;default:''"`
	ExpiresAt time.Time `gorm:"type:timestamptz;not null;default:now()"`
}

func (SourceSweepRecord) TableName() string { return "source_sweep_leases" }

const sourceSweepLeaseTTL = 5 * time.Minute

// acquireSourceSweep claims the per-source sweep lease. With wait it retries
// until the active lease is released or ctx is cancelled; without wait it
// reports false when another sweep holds the lease.
func (s *Store) acquireSourceSweep(ctx context.Context, sourceID, owner string, wait bool) (bool, error) {
	for {
		res := s.product()(ctx, false).WithContext(ctx).Exec(`
INSERT INTO source_sweep_leases (source_id, owner, expires_at)
VALUES (?, ?, now() + make_interval(secs => ?))
ON CONFLICT (source_id) DO UPDATE
   SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at
 WHERE source_sweep_leases.expires_at < now() OR source_sweep_leases.owner = EXCLUDED.owner`,
			sourceID, owner, sourceSweepLeaseTTL.Seconds())
		if res.Error != nil {
			return false, fmt.Errorf("claim source sweep %s: %w", sourceID, res.Error)
		}
		if res.RowsAffected == 1 {
			return true, nil
		}
		if !wait {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *Store) releaseSourceSweep(ctx context.Context, sourceID, owner string) {
	if ctx == nil || ctx.Err() != nil {
		// Release must still run after a cancelled request; the lease is
		// committed data, not request work.
		ctx = context.Background()
	}
	_ = s.product()(ctx, false).WithContext(ctx).
		Exec(`DELETE FROM source_sweep_leases WHERE source_id = ? AND owner = ?`, sourceID, owner).Error
}
