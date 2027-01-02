//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestEmployerStandingHandler(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	_, err := db.ExecContext(ctx, `
INSERT INTO opportunities
  (canonical_id, slug, kind, title, apply_url, source_id, status, hidden, hidden_reason)
VALUES
  ('job-clean', 'clean-role', 'job', 'Clean', 'https://x.test/c', 'stawi-hire', 'active', false, NULL),
  ('job-removed', 'removed-role', 'job', 'Removed', 'https://x.test/r', 'stawi-hire', 'active', true, 'moderation: scam classifier (score=95; fee)'),
  ('job-mod', 'moderator-hide', 'job', 'Hidden', 'https://x.test/h', 'stawi-hire', 'active', true, 'flag_resolved_hide: confirmed scam'),
  ('job-unlisted', 'unlisted-role', 'job', 'Unlisted', 'https://x.test/u', 'stawi-hire', 'active', true, 'employer_unlisted'),
  ('job-other', 'other-role', 'job', 'Other', 'https://x.test/o', 'stawi-hire', 'active', true, 'moderation: scam classifier (score=95; fee)')
`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
INSERT INTO employer_listings (job_id, tenant_id, partition_id, revision, listed)
VALUES
  ('job-clean', 't1', 'p1', 1, true),
  ('job-removed', 't1', 'p1', 1, false),
  ('job-mod', 't1', 'p1', 1, false),
  ('job-unlisted', 't1', 'p1', 1, false),
  ('job-other', 't2', 'p2', 1, false)
`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
INSERT INTO opportunity_flags
  (id, opportunity_slug, opportunity_kind, submitted_by, reason, resolved_at, resolution_action)
VALUES
  ('flag1', 'clean-role', 'job', 'user1', 'scam', now(), 'hide'),
  ('flag2', 'unlisted-role', 'job', 'user2', 'scam', now(), 'hide'),
  ('flag3', 'removed-role', 'job', 'user3', 'scam', now(), 'ignore'),
  ('flag4', 'removed-role', 'job', 'user4', 'scam', NULL, '')
`)
	require.NoError(t, err)

	h := v1.EmployerStandingHandler(db)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_internal/employers/standing?tenant_id=t1&partition_id=p1", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got v1.EmployerStanding
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "t1", got.TenantID)
	require.Equal(t, "p1", got.PartitionID)
	require.Equal(t, 2, got.ConfirmedScamFlags, "only resolved hide scam flags count")
	require.Equal(t, 2, got.RemovedListings, "moderation removal and moderator hide count; employer unlist does not")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_internal/employers/standing?tenant_id=t2&partition_id=p2", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	got = v1.EmployerStanding{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, 0, got.ConfirmedScamFlags)
	require.Equal(t, 1, got.RemovedListings, "another workspace's removals do not affect this one")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_internal/employers/standing?tenant_id=t1", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
