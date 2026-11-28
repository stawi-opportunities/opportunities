package howtoapply

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ResolveTargetDB picks the database that holds the opportunities table.
//
// The backfill peels rows of the product catalog (the matching database).
// In the split deployment the crawler's own DATABASE_URL is the crawl
// database, which has no opportunities table, so the crawler must be given
// PRODUCT_DATABASE_URL. Without it, the crawl handle is used only when it
// holds opportunities (single-database dev setups); otherwise an error names
// the missing setting instead of failing every tick with a SQL error.
func ResolveTargetDB(ctx context.Context, product, crawl *sql.DB) (*sql.DB, error) {
	if product != nil {
		ok, err := hasOpportunitiesTable(ctx, product)
		if err != nil {
			return nil, fmt.Errorf("howtoapply: check product database: %w", err)
		}
		if !ok {
			return nil, errors.New("howtoapply: PRODUCT_DATABASE_URL has no opportunities table (point it at the matching database)")
		}
		return product, nil
	}
	if crawl == nil {
		return nil, errors.New("howtoapply: no database configured")
	}
	ok, err := hasOpportunitiesTable(ctx, crawl)
	if err != nil {
		return nil, fmt.Errorf("howtoapply: check crawl database: %w", err)
	}
	if !ok {
		return nil, errors.New("howtoapply: the crawl database has no opportunities table; set PRODUCT_DATABASE_URL to the matching database")
	}
	return crawl, nil
}

func hasOpportunitiesTable(ctx context.Context, db *sql.DB) (bool, error) {
	var reg sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('public.opportunities')::text`).Scan(&reg); err != nil {
		return false, err
	}
	return reg.Valid && reg.String != "", nil
}
