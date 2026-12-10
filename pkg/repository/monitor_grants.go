package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/util"
	"gorm.io/gorm"
)

// MonitorRole is the Postgres monitoring role the metrics exporter's custom
// queries run as (pg_monitor, predefined since PostgreSQL 10).
const MonitorRole = "pg_monitor"

// monitorStatusGrantSQL lets MonitorRole read the status column, and only
// that column, of the two queues the ingest and catalog alerts count
// (OpportunitiesIngestDeadItems, OpportunitiesIngestDeadItemsBurst,
// OpportunitiesCatalogCommandsDead). Granting a held column privilege again
// changes nothing.
const monitorStatusGrantSQL = `GRANT SELECT (status) ON public.job_ingest_queue, public.catalog_commands TO ` + MonitorRole

// ApplyMonitorGrants grants MonitorRole SELECT on the status column of
// job_ingest_queue and catalog_commands, when the role exists. It runs on
// every setup (Migrate), after the schema, like ApplyAPIRoleGrants, so the
// grant never depends on manual database access. A setup role not allowed
// to grant (it does not own the tables) is logged and does not fail the
// setup: the alerts then stay silent, which the warning names.
func ApplyMonitorGrants(ctx context.Context, dbPool pool.Pool) error {
	_, err := applyMonitorGrants(ctx, dbPool.DB(ctx, false).WithContext(ctx))
	return err
}

// applyMonitorGrants reports whether MonitorRole can read both status
// columns afterwards.
func applyMonitorGrants(ctx context.Context, db *gorm.DB) (bool, error) {
	log := util.Log(ctx).WithField("role", MonitorRole)
	var exists bool
	if err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = ?)`, MonitorRole).Scan(&exists).Error; err != nil {
		return false, fmt.Errorf("look up %s: %w", MonitorRole, err)
	}
	if !exists {
		log.Info("crawl migrate: monitor role absent; status grant skipped")
		return false, nil
	}
	if err := db.Exec(monitorStatusGrantSQL).Error; err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42501" {
			log.WithError(err).Warn("crawl migrate: not allowed to grant the monitor role the queue status columns; the dead-item alerts cannot read them")
			return false, nil
		}
		return false, fmt.Errorf("grant %s: %w", MonitorRole, err)
	}
	// A role holding a privilege on the tables without the grant option
	// gets only a server WARNING ("no privileges were granted"), not an
	// error: check what the role holds.
	var granted bool
	if err := db.Raw(`SELECT has_column_privilege(?, 'public.job_ingest_queue', 'status', 'SELECT')
			AND has_column_privilege(?, 'public.catalog_commands', 'status', 'SELECT')`, MonitorRole, MonitorRole).
		Scan(&granted).Error; err != nil {
		return false, fmt.Errorf("check %s grant: %w", MonitorRole, err)
	}
	if !granted {
		log.Warn("crawl migrate: the monitor role still cannot read the queue status columns; the dead-item alerts cannot read them")
		return false, nil
	}
	log.Info("crawl migrate: monitor role status grants applied")
	return true, nil
}
