package fx

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Retention is how long rates are kept. A purchase stores its own rate, so
// nothing depends on older rows.
const Retention = 400 * 24 * time.Hour

// history is how far back a refresh looks for held rates to confirm.
const history = 7 * 24 * time.Hour

// Store persists daily rates (fx_rates).
type Store struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewStore builds a Store over a Frame pool's DB function.
func NewStore(db func(ctx context.Context, readOnly bool) *gorm.DB) *Store { return &Store{db: db} }

// Add stores one daily table.
func (s *Store) Add(ctx context.Context, records []Record) error {
	if len(records) == 0 {
		return nil
	}
	if err := s.db(ctx, false).CreateInBatches(records, 200).Error; err != nil {
		return fmt.Errorf("fx: store rates: %w", err)
	}
	return nil
}

// Prune deletes rates fetched before t. Each currency keeps its latest
// accepted rate whatever its age, the one a new rate is compared with.
func (s *Store) Prune(ctx context.Context, t time.Time) error {
	newest := s.db(ctx, false).Model(&Record{}).Select("MAX(fetched_at)").Where("status = ?", StatusAccepted).Group("currency")
	if err := s.db(ctx, false).Where("fetched_at < ? AND fetched_at NOT IN (?)", t, newest).
		Delete(&Record{}).Error; err != nil {
		return fmt.Errorf("fx: prune rates: %w", err)
	}
	return nil
}

// Latest is each currency's last accepted rate, whatever its age.
func (s *Store) Latest(ctx context.Context) (map[string]Record, error) {
	newest := s.db(ctx, false).Model(&Record{}).Select("currency, MAX(fetched_at) AS fetched_at").
		Where("status = ?", StatusAccepted).Group("currency")
	var rows []Record
	if err := s.db(ctx, false).Table("fx_rates AS r").Select("r.*").
		Joins("JOIN (?) AS n ON n.currency = r.currency AND n.fetched_at = r.fetched_at", newest).
		Where("r.status = ?", StatusAccepted).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("fx: latest rates: %w", err)
	}
	out := make(map[string]Record, len(rows))
	for _, r := range rows {
		out[r.Currency] = r
	}
	return out, nil
}

// Held lists the rates held since t, oldest first.
func (s *Store) Held(ctx context.Context, t time.Time) ([]Record, error) {
	var rows []Record
	if err := s.db(ctx, false).Where("status = ? AND fetched_at >= ?", StatusHeld, t).
		Order("fetched_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("fx: held rates: %w", err)
	}
	return rows, nil
}

// Quotes lists the accepted rates a Table at now needs: every one fetched
// recently enough to be current, or to have been replaced within
// HonourWindow.
func (s *Store) Quotes(ctx context.Context, now time.Time) ([]Quote, error) {
	var rows []Record
	if err := s.db(ctx, false).
		Where("status = ? AND fetched_at >= ?", StatusAccepted, now.Add(-MaxAge-HonourWindow)).
		Order("currency, fetched_at DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("fx: read rates: %w", err)
	}
	out := make([]Quote, 0, len(rows))
	var newer *Record
	for i := range rows {
		r := &rows[i]
		q := Quote{Currency: r.Currency, RateID: r.SetID, Micros: r.Micros, At: r.FetchedAt.UTC()}
		if newer != nil && newer.Currency == r.Currency {
			at := newer.FetchedAt.UTC()
			q.ReplacedAt = &at
		}
		newer = r
		out = append(out, q)
	}
	return out, nil
}
