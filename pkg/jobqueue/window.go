package jobqueue

import (
	"context"
	"errors"
	"fmt"

	"github.com/lib/pq"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// A window-feed source lists only its newest postings (recipe.WindowFeed:
// RemoteOK, Jobicy, ReliefWeb's latest 500). None of its passes saw the
// whole board, including the ones recorded complete before window feeds
// were recognised, so neither its crawl history nor a reconcile may take
// down a listing it no longer shows.

// sourceIsWindowFeed classifies one source from the crawl database.
func (s *Store) sourceIsWindowFeed(ctx context.Context, sourceID string) (bool, error) {
	var rows []struct{ BaseURL, ExtractionRecipe string }
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT base_url, extraction_recipe::text AS extraction_recipe
		FROM sources WHERE id = ?`, sourceID).Scan(&rows).Error; err != nil {
		return false, fmt.Errorf("read source %s: %w", sourceID, err)
	}
	return len(rows) == 1 && recipe.IsWindowSource(rows[0].BaseURL, rows[0].ExtractionRecipe), nil
}

// windowFeedSources lists the crawl database's window-feed sources.
func (s *Store) windowFeedSources(ctx context.Context) ([]string, error) {
	var rows []struct{ ID, BaseURL, ExtractionRecipe string }
	if err := s.db(ctx, false).WithContext(ctx).Raw(`SELECT id, base_url, extraction_recipe::text AS extraction_recipe
		FROM sources WHERE deleted_at IS NULL`).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	var ids []string
	for _, r := range rows {
		if recipe.IsWindowSource(r.BaseURL, r.ExtractionRecipe) {
			ids = append(ids, r.ID)
		}
	}
	return ids, nil
}

// WindowFeedFixture is a crawler setup data fixture (idempotent): the crawl
// runs of window-feed sources recorded complete before window feeds were
// recognised are marked truncated (feed_window), so the expiry sweep's
// crawl-history rule does not rely on them, and their open or parked
// reconcile_source commands are superseded, so none runs or can be forced.
func (s *Store) WindowFeedFixture(ctx context.Context) (runs, commands int64, err error) {
	if s == nil || s.db == nil {
		return 0, 0, errors.New("jobqueue: database is not configured")
	}
	ids, err := s.windowFeedSources(ctx)
	if err != nil || len(ids) == 0 {
		return 0, 0, err
	}
	db := s.db(ctx, false).WithContext(ctx)
	res := db.Exec(`UPDATE crawl_runs SET truncated = ? WHERE source_id = ANY(?) AND truncated = ''`,
		recipe.TruncatedFeedWindow, pq.Array(ids))
	if res.Error != nil {
		return 0, 0, fmt.Errorf("mark window-feed crawl runs truncated: %w", res.Error)
	}
	runs = res.RowsAffected
	res = db.Exec(`UPDATE catalog_commands SET status = 'superseded', outcome = ?, last_error = ?, updated_at = now(),
			lease_expires_at = NULL, claimed_by = NULL
		WHERE kind = ? AND source_id = ANY(?) AND status IN ('pending', 'dead')`,
		string(CommandSuperseded), windowFeedNote, CommandReconcileSource, pq.Array(ids))
	if res.Error != nil {
		return runs, 0, fmt.Errorf("supersede window-feed reconciles: %w", res.Error)
	}
	commands = res.RowsAffected
	if runs > 0 || commands > 0 {
		util.Log(ctx).WithField("sources", len(ids)).WithField("runs", runs).WithField("reconciles", commands).
			Info("window-feed sources: complete runs marked truncated, reconciles superseded")
	}
	return runs, commands, nil
}

const windowFeedNote = "superseded: the source is a window feed (newest postings only); its passes never saw the whole board"
