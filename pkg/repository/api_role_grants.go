package repository

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/util"
)

// APIRole is the opportunities api's own crawl-database role, provisioned by
// the deployment (CNPG DatabaseRole). It owns nothing.
const APIRole = "opportunities_api_crawl"

// apiRoleGrants is everything APIRole may do in the crawl database: table ->
// privileges. ApplyAPIRoleGrants makes the role hold exactly this. A crawl
// table the admin surface starts to use needs its entry here; the
// restricted-role integration test (apps/api/cmd) fails until it has one.
// admin_audit_log: INSERT and SELECT only, so the api can neither change nor
// remove its rows (nor, owning nothing, drop the append-only trigger).
var apiRoleGrants = map[string][]string{
	"sources":             {"SELECT", "INSERT", "UPDATE", "DELETE"},
	"source_recipes":      {"SELECT", "INSERT", "UPDATE", "DELETE"},
	"crawl_runs":          {"SELECT", "INSERT", "UPDATE", "DELETE"},
	"url_frontier":        {"SELECT", "INSERT", "UPDATE", "DELETE"},
	"catalog_commands":    {"SELECT", "INSERT", "UPDATE", "DELETE"},
	"crawl_settings":      {"SELECT", "INSERT", "UPDATE", "DELETE"},
	"closed_source_parks": {"SELECT", "UPDATE"},
	// crawl_opt_outs: the admin's opt-out list (add, list, remove; the
	// api's own provider reads it before every admin probe).
	"crawl_opt_outs": {"SELECT", "INSERT", "DELETE"},
	// seed_retirements: the expiry preview and closed-source release tell a
	// retired source (it drains) from an operator-paused one.
	"seed_retirements":         {"SELECT"},
	"crawl_jobs":               {"SELECT"},
	"crawl_settings_effective": {"SELECT"},
	"job_ingest_queue":         {"SELECT"},
	"job_ingest_events":        {"SELECT"},
	"crawl_signals":            {"SELECT"},
	"admin_audit_log":          {"SELECT", "INSERT"},
}

// APIRoleGrants returns a copy of the table privileges APIRole holds after
// ApplyAPIRoleGrants.
func APIRoleGrants() map[string][]string {
	out := make(map[string][]string, len(apiRoleGrants))
	for t, p := range apiRoleGrants {
		out[t] = slices.Clone(p)
	}
	return out
}

// apiRoleGrantsSQL makes APIRole hold exactly apiRoleGrants: it first revokes
// every privilege on the public schema's tables, views, sequences and
// functions that the setup role owns (REVOKE on an object it does not own
// fails, and the setup role owns the whole crawl schema), the schema's CREATE
// and the database's CREATE and TEMPORARY when it owns those, then grants the
// list. One DO block is one transaction, so the api never sees the role
// between the revoke and the grant. Table names are the constants above.
func apiRoleGrantsSQL() string {
	var b strings.Builder
	b.WriteString(`DO $grants$
DECLARE
    obj text;
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '` + APIRole + `') THEN
        FOR obj IN
            SELECT format('%s %I.%I', CASE c.relkind WHEN 'S' THEN 'SEQUENCE' ELSE 'TABLE' END, n.nspname, c.relname)
              FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
             WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')
               AND pg_has_role(current_user, c.relowner, 'USAGE')
            UNION ALL
            SELECT format('%s %s', CASE p.prokind WHEN 'p' THEN 'PROCEDURE' ELSE 'FUNCTION' END, p.oid::regprocedure)
              FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
             WHERE n.nspname = 'public' AND p.prokind IN ('f', 'p')
               AND pg_has_role(current_user, p.proowner, 'USAGE')
        LOOP
            EXECUTE format('REVOKE ALL ON %s FROM ` + APIRole + `', obj);
        END LOOP;
        IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'public' AND pg_has_role(current_user, nspowner, 'USAGE')) THEN
            REVOKE CREATE ON SCHEMA public FROM ` + APIRole + `;
        END IF;
        IF EXISTS (SELECT 1 FROM pg_database WHERE datname = current_database() AND pg_has_role(current_user, datdba, 'USAGE')) THEN
            EXECUTE format('REVOKE CREATE, TEMPORARY ON DATABASE %I FROM ` + APIRole + `', current_database());
        END IF;
        GRANT USAGE ON SCHEMA public TO ` + APIRole + `;
`)
	for _, t := range slices.Sorted(maps.Keys(apiRoleGrants)) {
		fmt.Fprintf(&b, "        GRANT %s ON %s TO %s;\n", strings.Join(apiRoleGrants[t], ", "), t, APIRole)
	}
	b.WriteString(`    END IF;
END
$grants$`)
	return b.String()
}

// ApplyAPIRoleGrants makes APIRole hold exactly its privileges when the role
// exists. It runs on every setup (Migrate), after the schema, not once as a
// migration file: when the deployment creates the role after a setup run,
// the next run grants it; a table added here reaches an existing role; and a
// privilege granted by hand outside the list is revoked.
func ApplyAPIRoleGrants(ctx context.Context, dbPool pool.Pool) error {
	if err := dbPool.DB(ctx, false).WithContext(ctx).Exec(apiRoleGrantsSQL()).Error; err != nil {
		return fmt.Errorf("grant %s: %w", APIRole, err)
	}
	util.Log(ctx).WithField("role", APIRole).Info("crawl migrate: api role grants applied (when the role exists)")
	return nil
}
