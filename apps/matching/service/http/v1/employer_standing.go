package v1

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// EmployerStanding is one employer workspace's catalog moderation history,
// consumed by the ATS employer verification evaluation.
type EmployerStanding struct {
	TenantID           string `json:"tenant_id"`
	PartitionID        string `json:"partition_id"`
	ConfirmedScamFlags int    `json:"confirmed_scam_flags"`
	RemovedListings    int    `json:"removed_listings"`
}

// EmployerStandingHandler serves GET /_internal/employers/standing?tenant_id=&partition_id=
// for service callers only (the ATS). Confirmed scam flags are resolved scam
// flags whose resolution was "hide"; removed listings are the workspace's
// Hire listings hidden by the scam classifier/moderation or a moderator's
// hide, excluding employer-initiated unlist/close/expiry reasons.
func EmployerStandingHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		partitionID := strings.TrimSpace(r.URL.Query().Get("partition_id"))
		if tenantID == "" || partitionID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "tenant_and_partition_required", "tenant_id and partition_id are required")
			return
		}
		standing, err := readEmployerStanding(r.Context(), db, tenantID, partitionID)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_internal/employers/standing: read")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "read_failed", "could not read employer standing")
			return
		}
		writeJSON(w, standing)
	}
}

func readEmployerStanding(ctx context.Context, db *sql.DB, tenantID, partitionID string) (EmployerStanding, error) {
	out := EmployerStanding{TenantID: tenantID, PartitionID: partitionID}
	err := db.QueryRowContext(ctx, `
SELECT
  (SELECT COUNT(*) FROM opportunity_flags f
     JOIN opportunities o ON o.slug = f.opportunity_slug
     JOIN employer_listings el ON el.job_id = o.canonical_id
    WHERE el.tenant_id = $1 AND el.partition_id = $2
      AND f.reason = 'scam'
      AND f.resolved_at IS NOT NULL
      AND f.resolution_action = 'hide'
      AND f.deleted_at IS NULL) AS confirmed_scam_flags,
  (SELECT COUNT(*) FROM opportunities o
     JOIN employer_listings el ON el.job_id = o.canonical_id
    WHERE el.tenant_id = $1 AND el.partition_id = $2
      AND o.source_id = 'stawi-hire'
      AND o.hidden = true
      AND (COALESCE(o.hidden_reason, '') LIKE 'moderation:%'
        OR COALESCE(o.hidden_reason, '') LIKE 'flag_resolved_hide%'
        OR COALESCE(o.hidden_reason, '') = 'scam flag threshold')) AS removed_listings`,
		tenantID, partitionID).Scan(&out.ConfirmedScamFlags, &out.RemovedListings)
	return out, err
}
