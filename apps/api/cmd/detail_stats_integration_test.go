//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// catalogRow is one serving row in a state the worker or reconcile can
// leave it in.
type catalogRow struct {
	slug, issuer, status string
	hidden, expired      bool
}

func seedCatalog(t *testing.T, ctx context.Context, db *sql.DB, rows []catalogRow) {
	t.Helper()
	for _, r := range rows {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, issuing_entity, country, apply_url, status, hidden, deadline, posted_at)
			VALUES ('c-'||$1::text, $1::text, 'job', 'Role '||$1::text, NULLIF($2,''), 'KE', 'https://x.test/'||$1::text,
			        $3, $4, CASE WHEN $5 THEN now() - interval '1 day' ELSE NULL END, now())`,
			r.slug, r.issuer, r.status, r.hidden, r.expired)
		require.NoError(t, err)
	}
}

func detailBackend(t *testing.T, ctx context.Context) (*jobsPostgres, *sql.DB) {
	t.Helper()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	return newJobsPostgres(func(context.Context, bool) *gorm.DB { return g }), db
}

func TestJobDetail_ServesOnlyLiveListings(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	seedCatalog(t, ctx, db, []catalogRow{
		{slug: "live", issuer: "Acme", status: "active"},
		{slug: "hidden", issuer: "Acme", status: "active", hidden: true},
		{slug: "expired", issuer: "Acme", status: "active", expired: true},
		{slug: "closed", issuer: "Acme", status: "inactive"},
		// Aged out by the retention rule (jobqueue.RetentionPolicy).
		{slug: "aged", issuer: "Acme", status: jobqueue.StatusExpired},
	})
	h := jobByIDHandler(jm)
	get := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id, nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}

	rec := get("live")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "live", body["slug"])

	// The canonical id resolves too (dashboard cards hold only the id).
	require.Equal(t, http.StatusOK, get("c-live").Code)

	// Unknown and hidden (moderation, flags, reconcile) are indistinguishable:
	// 404, never revealing that a hidden listing exists. Expired or closed
	// listings are 410 Gone. The body never carries the listing, and no
	// query parameter widens what an anonymous caller can read.
	cases := []struct {
		id     string
		status int
		err    string
	}{
		{"no-such-listing", http.StatusNotFound, "not found"},
		{"hidden", http.StatusNotFound, "not found"},
		{"hidden?include_closed=1", http.StatusNotFound, "not found"},
		{"hidden?include_hidden=1&include_closed=true", http.StatusNotFound, "not found"},
		{"expired", http.StatusGone, "gone"},
		{"expired?include_closed=1", http.StatusGone, "gone"},
		{"closed", http.StatusGone, "gone"},
		{"aged", http.StatusGone, "gone"},
	}
	for _, c := range cases {
		id, query, _ := strings.Cut(c.id, "?")
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id+"?"+query, nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		h(rec, req)
		require.Equal(t, c.status, rec.Code, "%s: %s", c.id, rec.Body.String())
		require.Equal(t, "application/json", rec.Header().Get("Content-Type"), c.id)
		var e map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e), c.id)
		require.Equal(t, map[string]any{"error": c.err}, e, "%s: the body carries nothing of the listing", c.id)
	}
}

func TestStats_CountsEmployersOfLiveListings(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	seedCatalog(t, ctx, db, []catalogRow{
		{slug: "a1", issuer: "Acme", status: "active"},
		{slug: "a2", issuer: " acme ", status: "active"},
		{slug: "b1", issuer: "Beta Ltd", status: "active"},
		{slug: "c1", issuer: "Gamma", status: "active", hidden: true},
		{slug: "d1", issuer: "Delta", status: "active", expired: true},
		{slug: "e1", issuer: "Epsilon", status: "inactive"},
		{slug: "f1", issuer: "Zeta", status: jobqueue.StatusExpired},
		{slug: "n1", issuer: "", status: "active"},
	})

	var got struct {
		TotalJobs      int            `json:"total_jobs"`
		TotalCompanies int            `json:"total_companies"`
		Countries      int            `json:"countries"`
		Kinds          map[string]int `json:"kinds"`
	}
	req := httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	rec := httptest.NewRecorder()
	jobStatsHandler(jm)(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, 4, got.TotalJobs)
	require.Equal(t, 2, got.TotalCompanies, "Acme (any case/spacing) and Beta Ltd")
	require.Equal(t, 1, got.Countries)
	require.Equal(t, map[string]int{"job": 4}, got.Kinds, "live listings per kind; an empty kind is absent")
}

// The related rail of a listing that is not live does not acknowledge it
// either: it answers like the detail endpoint.
func TestRelated_ForAListingThatIsNotLive(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	seedCatalog(t, ctx, db, []catalogRow{
		{slug: "live", issuer: "Acme", status: "active"},
		{slug: "hidden", issuer: "Acme", status: "active", hidden: true},
		{slug: "expired", issuer: "Acme", status: "active", expired: true},
	})
	for id, want := range map[string]int{
		"live": http.StatusOK, "hidden": http.StatusNotFound, "expired": http.StatusGone, "nope": http.StatusNotFound,
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id+"/related", nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		relatedHandler(jm)(rec, req)
		require.Equal(t, want, rec.Code, "%s: %s", id, rec.Body.String())
		if want != http.StatusOK {
			require.NotContains(t, rec.Body.String(), id)
		}
	}
}

// The public detail response never carries the raw stored copies of the
// description and title (the description copy can hold paywalled
// how-to-apply text before a peel), the content hash, or any how_to_apply*
// key. Descriptive attributes the job page renders stay.
func TestJobDetail_AttributesCarryNothingPrivate(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, description, how_to_apply, apply_url, status, posted_at, attributes)
		VALUES ('c-paywall', 'paywall', 'job', 'Nurse', 'Care for patients.',
		        'Email your CV to hr@example.test', 'https://x.test/paywall', 'active', now(),
		        jsonb_build_object(
		          'description', 'Care for patients. Email your CV to hr@example.test',
		          'title', 'NURSE (URGENT)',
		          'content_hash', 'abc123',
		          'how_to_apply', 'Email your CV to hr@example.test',
		          'how_to_apply_peel', 'stale',
		          'how_to_apply_peel_lease_owner', 'worker-1',
		          'employment_type', 'full_time',
		          'seniority', 'mid',
		          'logo_url', 'https://x.test/logo.png'))`)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/opportunities/paywall", nil)
	req.SetPathValue("id", "paywall")
	rec := httptest.NewRecorder()
	jobByIDHandler(jm)(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.NotContains(t, rec.Body.String(), "hr@example.test", "no paywalled text anywhere in the body")
	require.NotContains(t, rec.Body.String(), "abc123")
	var body struct {
		Description   string         `json:"description"`
		HasHowToApply bool           `json:"has_how_to_apply"`
		Attributes    map[string]any `json:"attributes"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.HasHowToApply)
	require.Contains(t, body.Description, "Care for patients.")
	require.Equal(t, map[string]any{
		"employment_type": "full_time",
		"seniority":       "mid",
		"logo_url":        "https://x.test/logo.png",
	}, body.Attributes)
}

// A peeled row's public detail carries only the peeled description: the
// instructions live in how_to_apply and (after a source edit) in the private
// description_raw, and none of them reaches the body, top-level or in
// attributes. Unpeeled text is not gated on peel state; what the column
// holds before a peel is decided by HOW_TO_APPLY_UNPEELED_MODE.
func TestJobDetail_PeeledRowExposesNoInstructions(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, description, description_raw, how_to_apply, apply_url, status, posted_at, attributes)
		VALUES ('c-peeled', 'peeled', 'job', 'Nurse', '<p>Care for patients.</p>',
		        '<p>Care for patients, nights.</p><p>Email jobs-new@example.test to apply.</p>',
		        'Email your CV to hr@example.test', 'https://x.test/peeled', 'active', now(),
		        jsonb_build_object(
		          'description', '<p>Care for patients.</p>',
		          'how_to_apply', 'Email your CV to hr@example.test',
		          'how_to_apply_peel', 'stale',
		          'employment_type', 'full_time'))`)
	require.NoError(t, err)

	for _, path := range []string{"/api/opportunities/peeled"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetPathValue("id", "peeled")
		rec := httptest.NewRecorder()
		jobByIDHandler(jm)(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		body := rec.Body.String()
		require.NotContains(t, body, "example.test", "no instruction text anywhere in the body")
		require.NotContains(t, body, "Email", "no instruction text anywhere in the body")
		var got struct {
			Description string         `json:"description"`
			Attributes  map[string]any `json:"attributes"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Contains(t, got.Description, "Care for patients.")
		require.NotContains(t, got.Attributes, "description")
		require.NotContains(t, got.Attributes, "how_to_apply")
	}

	// List rows carry only the snippet of the same column (no description).
	j, err := jm.GetBySlug(ctx, "peeled")
	require.NoError(t, err)
	sr := toSearchResult(*j, nil)
	require.NotEmpty(t, sr.Snippet)
	require.NotContains(t, sr.Snippet, "example.test")
}

// The detail's place shows a subdivision name, never a stored bucket or a
// bare subdivision code, in anchor_location and in attributes.
func TestJobDetail_RegionIsADisplayName(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, description, apply_url, status, posted_at, country, region, city, attributes)
		VALUES
		('c-code', 'code', 'job', 'Guard', 'Guard.', 'https://x.test/code', 'active', now(), 'MW', '09', 'Lilongwe',
		 jsonb_build_object('region', '09', 'city', 'Lilongwe')),
		('c-bucket', 'bucket', 'job', 'Guard', 'Guard.', 'https://x.test/bucket', 'active', now(), 'MW', 'southern_africa', NULL,
		 jsonb_build_object('region', 'southern_africa'))`)
	require.NoError(t, err)

	cases := []struct {
		slug       string
		wantRegion string
	}{{"code", "Central Region"}, {"bucket", ""}}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+c.slug, nil)
		req.SetPathValue("id", c.slug)
		rec := httptest.NewRecorder()
		jobByIDHandler(jm)(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Anchor     map[string]any `json:"anchor_location"`
			Attributes map[string]any `json:"attributes"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, c.wantRegion, body.Anchor["region"], c.slug)
		if c.wantRegion == "" {
			require.NotContains(t, body.Attributes, "region", c.slug)
		} else {
			require.Equal(t, c.wantRegion, body.Attributes["region"], c.slug)
		}
		require.NotContains(t, rec.Body.String(), "southern_africa")
	}
}
