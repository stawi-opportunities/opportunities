// Package schemafix holds the pre-AutoMigrate steps gorm tags cannot
// express: dropping an index a model no longer declares (AutoMigrate only
// ever adds indexes) and clearing duplicate values that would stop a new
// unique index from being created.
package schemafix

import (
	"fmt"

	"gorm.io/gorm"
)

// DropIndexes drops each named index of model's table that exists. A table
// that does not exist yet (a fresh database) is skipped.
func DropIndexes(db *gorm.DB, model any, names ...string) error {
	m := db.Migrator()
	if !m.HasTable(model) {
		return nil
	}
	for _, name := range names {
		if !m.HasIndex(model, name) {
			continue
		}
		if err := m.DropIndex(model, name); err != nil {
			return fmt.Errorf("schemafix: drop index %s: %w", name, err)
		}
	}
	return nil
}

// ClearDuplicates sets column to clearTo on every row of table that shares
// (keyColumns..., column) with an older row (by created_at, id), for rows
// where column <> clearTo. It is a data fix that lets a unique index over
// those columns be created; the oldest row keeps its value.
func ClearDuplicates(db *gorm.DB, table string, keyColumns []string, column, clearTo string) (int64, error) {
	if !db.Migrator().HasTable(table) {
		return 0, nil
	}
	partition := ""
	for _, c := range keyColumns {
		partition += c + ", "
	}
	partition += column
	res := db.Exec(
		`UPDATE `+table+` SET `+column+` = ? WHERE id IN (
			SELECT id FROM (
				SELECT id, row_number() OVER (PARTITION BY `+partition+` ORDER BY created_at, id) AS rn
				FROM `+table+` WHERE `+column+` <> ?
			) d WHERE d.rn > 1)`,
		clearTo, clearTo)
	if res.Error != nil {
		return 0, fmt.Errorf("schemafix: clear duplicate %s.%s: %w", table, column, res.Error)
	}
	return res.RowsAffected, nil
}
