// Package dataguard provides a portable optimistic coordination row for
// writes that must be serialised per key without database locks.
//
// A caller claims a key inside its transaction by compare-and-set updating
// the guard row's version. The update is committed with the transaction, so
// a writer that loses the race sees the new version, retries against the
// committed state and re-evaluates its business rule. Claims are taken in
// sorted key order so transactions claiming several keys cannot deadlock.
package dataguard

import (
	"context"
	"database/sql"
	"fmt"
	"sort"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Record is one optimistic guard row. Version only ever increases.
type Record struct {
	Key     string `gorm:"primaryKey;type:text"`
	Version int64  `gorm:"not null;default:0"`
}

// TableName binds Record to data_guards.
func (Record) TableName() string { return "data_guards" }

func uniqueSorted(keys []string) []string {
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Claim takes every key for the caller's GORM transaction. It is safe to
// call repeatedly: the guard rows are created lazily and claimed with a
// compare-and-set on their version. The caller's transaction keeps the
// claims until commit or rollback.
func Claim(tx *gorm.DB, keys ...string) error {
	keys = uniqueSorted(keys)
	ctx := tx.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	for _, key := range keys {
		if err := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
			Create(&Record{Key: key}).Error; err != nil {
			return fmt.Errorf("dataguard: ensure %q: %w", key, err)
		}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			var current Record
			if err := tx.WithContext(ctx).Where("key = ?", key).Take(&current).Error; err != nil {
				return fmt.Errorf("dataguard: read %q: %w", key, err)
			}
			res := tx.WithContext(ctx).Exec(
				`UPDATE data_guards SET version = version + 1 WHERE key = ? AND version = ?`,
				key, current.Version)
			if res.Error != nil {
				return fmt.Errorf("dataguard: claim %q: %w", key, res.Error)
			}
			if res.RowsAffected == 1 {
				break
			}
		}
	}
	return nil
}

// ClaimSQL is Claim for a database/sql transaction.
func ClaimSQL(ctx context.Context, tx *sql.Tx, keys ...string) error {
	keys = uniqueSorted(keys)
	for _, key := range keys {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO data_guards (key, version) VALUES ($1, 0) ON CONFLICT (key) DO NOTHING`, key); err != nil {
			return fmt.Errorf("dataguard: ensure %q: %w", key, err)
		}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			var current int64
			if err := tx.QueryRowContext(ctx, `SELECT version FROM data_guards WHERE key = $1`, key).Scan(&current); err != nil {
				return fmt.Errorf("dataguard: read %q: %w", key, err)
			}
			res, err := tx.ExecContext(ctx,
				`UPDATE data_guards SET version = version + 1 WHERE key = $1 AND version = $2`, key, current)
			if err != nil {
				return fmt.Errorf("dataguard: claim %q: %w", key, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("dataguard: claim %q rows: %w", key, err)
			}
			if n == 1 {
				break
			}
		}
	}
	return nil
}
