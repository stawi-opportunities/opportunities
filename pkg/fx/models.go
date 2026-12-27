package fx

import "time"

// Record is one currency's rate in one daily table, as fetched. Rows are
// only ever added, so every amount charged can be traced to the rate it came
// from; those older than Retention are deleted.
type Record struct {
	SetID    string `gorm:"primaryKey;type:text"`
	Currency string `gorm:"primaryKey;type:varchar(3);index:idx_fx_rates_currency_fetched,priority:1"`
	// Micros is units of the currency per US dollar, in millionths.
	Micros int64 `gorm:"not null"`
	// AsOf is the day the source gives the rate for.
	AsOf   time.Time `gorm:"type:date;not null"`
	Source string    `gorm:"type:text;not null"`
	// CheckMicros is the second source's rate (0: it has none).
	CheckMicros int64  `gorm:"not null;default:0"`
	CheckSource string `gorm:"type:text;not null;default:''"`
	// Status is accepted or held. A held rate is never used.
	Status string `gorm:"type:text;not null"`
	// Reason says why a rate was held.
	Reason    string    `gorm:"type:text;not null;default:''"`
	FetchedAt time.Time `gorm:"not null;index:idx_fx_rates_currency_fetched,priority:2,sort:desc;index:idx_fx_rates_fetched"`
}

// TableName of Record.
func (Record) TableName() string { return "fx_rates" }

// Schema is the package's tables.
func Schema() []any { return []any{&Record{}} }

const (
	// StatusAccepted rates are used.
	StatusAccepted = "accepted"
	// StatusHeld rates failed a check and are kept only as evidence.
	StatusHeld = "held"
)
