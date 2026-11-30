package repository

import (
	"context"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/util"
)

// APIRole is the opportunities api's own crawl-database role, provisioned by
// the deployment (CNPG DatabaseRole). It owns nothing.
const APIRole = "opportunities_api_crawl"

// apiRoleGrantsSQL grants APIRole exactly what the api's admin surface
// needs. admin_audit_log: INSERT and SELECT only, so the api can neither
// change nor remove its rows (nor, owning nothing, drop the append-only
// trigger). It is idempotent and applied on every setup run
// (ApplyAPIRoleGrants), not once as a migration file: when the deployment
// creates the role after a setup run, the next run grants it, and a table
// added here reaches an existing role. A crawl table the admin surface
// starts to use needs its grant here; the restricted-role integration test
// (apps/api/cmd) fails until it has one.
const apiRoleGrantsSQL = `DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '` + APIRole + `') THEN
        GRANT USAGE ON SCHEMA public TO ` + APIRole + `;
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            sources, source_recipes, crawl_runs, url_frontier, catalog_commands, crawl_settings
            TO ` + APIRole + `;
        GRANT SELECT, UPDATE ON closed_source_parks TO ` + APIRole + `;
        GRANT SELECT ON
            crawl_jobs, crawl_settings_effective, job_ingest_queue, job_ingest_events, crawl_signals
            TO ` + APIRole + `;
        GRANT SELECT, INSERT ON admin_audit_log TO ` + APIRole + `;
        REVOKE UPDATE, DELETE, TRUNCATE ON admin_audit_log FROM ` + APIRole + `;
    END IF;
END
$grants$`

// ApplyAPIRoleGrants grants APIRole its privileges when the role exists. It
// runs on every setup (Migrate), after the schema, so it is safe to repeat.
func ApplyAPIRoleGrants(ctx context.Context, dbPool pool.Pool) error {
	if err := dbPool.DB(ctx, false).WithContext(ctx).Exec(apiRoleGrantsSQL).Error; err != nil {
		return fmt.Errorf("grant %s: %w", APIRole, err)
	}
	util.Log(ctx).WithField("role", APIRole).Info("crawl migrate: api role grants applied (when the role exists)")
	return nil
}
