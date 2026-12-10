//go:build integration

package catalogquality_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/migrate"
	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/catalogquality"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// setupJobDB opens the product database where the matching setup Job runs
// the backfill: after migrate.Run, under the system principal, in a secure
// tenancy mode that refuses claimless statements.
func setupJobDB(t *testing.T) (context.Context, *gorm.DB) {
	t.Helper()
	t.Setenv("FRAME_TENANCY_SECURITY_MODE", "hybrid")
	ctx := context.Background()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)

	var cfg candidatesconfig.CandidatesConfig
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join(filepath.Dir(file), "..", "..", "apps", "matching", "migrations", "0001")
	cfg.DoSetup = true

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("catalogquality-setup-test"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	require.NoError(t, migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	ctx = migrate.SystemScope(ctx, "catalog quality backfill")
	return ctx, svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)
}

type seedRow struct {
	id, title, country, employment, geoScope string
	remote                                   bool
	posted, firstSeen                        time.Time
	attrs                                    map[string]any
}

func seed(t *testing.T, db *gorm.DB, rows []seedRow) {
	t.Helper()
	for _, r := range rows {
		if r.attrs == nil {
			r.attrs = map[string]any{}
		}
		raw, err := json.Marshal(r.attrs)
		require.NoError(t, err)
		require.NoError(t, db.Exec(`INSERT INTO opportunities
			(canonical_id, slug, kind, title, country, employment_type, geo_scope, remote, apply_url,
			 posted_at, first_seen_at, last_seen_at, attributes)
			VALUES (?, 'slug-'||?, 'job', ?, NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), ?, 'https://x.test/'||?, ?, ?, ?, ?::jsonb)`,
			r.id, r.id, r.title, r.country, r.employment, r.geoScope, r.remote, r.id,
			r.posted, r.firstSeen, r.firstSeen, string(raw)).Error)
	}
}

type storedRow struct {
	Title          string
	Country        *string
	EmploymentType *string
	GeoScope       *string
	Remote         bool
	PostedAt       time.Time
	Attributes     []byte
}

func load(t *testing.T, db *gorm.DB, id string) (storedRow, map[string]any) {
	t.Helper()
	var r storedRow
	require.NoError(t, db.Raw(`SELECT title, country, employment_type, geo_scope, remote, posted_at, attributes
		FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
	var attrs map[string]any
	require.NoError(t, json.Unmarshal(r.Attributes, &attrs))
	return r, attrs
}

func auditRows(t *testing.T, db *gorm.DB) []adminaudit.Entry {
	t.Helper()
	var out []adminaudit.Entry
	require.NoError(t, db.Where("actor_id = ?", catalogquality.Actor).Order("resource_id, action").Find(&out).Error)
	return out
}

func TestRun_FixesBadRowsAuditsAndIsANoOpOnRerun(t *testing.T) {
	ctx, db := setupJobDB(t)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	firstSeen := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	past := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

	seed(t, db, []seedRow{
		// A future posting date: becomes the first sighting.
		{id: "future", title: "Accountant", country: "KE", posted: time.Date(2027, 11, 30, 0, 0, 0, 0, time.UTC),
			firstSeen: firstSeen, attrs: map[string]any{"posted_at": "2027-11-30T00:00:00Z"}},
		// Employment type spellings: one stored key, column and attribute.
		{id: "emp-a", title: "Accountant", country: "KE", employment: "Full-Time", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"employment_type": "Full-Time"}},
		{id: "emp-b", title: "Clerk", country: "KE", employment: "FULL_TIME", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"employment_type": "full time"}},
		// The NEAIMS housemaid flagged remote: on-site, not remote.
		{id: "maid", title: "HOUSEMAID", country: "SA", remote: true, geoScope: "remote", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote", "geo_scope": "remote", "occupation": "Housekeeper"}},
		// A remote job and a remote cook whose title says so stay remote.
		{id: "remote-ok", title: "Customer Support Agent", country: "KE", remote: true, posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote"}},
		{id: "remote-cook", title: "Remote Recipe Tester / Cook", country: "KE", remote: true, posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote"}},
		// A reserved country code: re-derived from the location, else cleared.
		{id: "ac-derive", title: "Driver", country: "AC", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"country": "AC", "location_text": "Nairobi, Kenya"}},
		{id: "ac-clear", title: "Teacher", country: "AC", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"country": "AC"}},
		// Already clean.
		{id: "clean", title: "Nurse", country: "KE", employment: "part_time", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"employment_type": "part_time"}},
	})

	fix := &catalogquality.Backfill{DB: db, BatchSize: 2, Now: func() time.Time { return now }}
	rep, err := fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{PostedAt: 1, EmploymentType: 2, Remote: 1, Country: 2}, rep)

	r, attrs := load(t, db, "future")
	require.True(t, firstSeen.Equal(r.PostedAt.UTC()), "posted_at %s", r.PostedAt)
	require.Equal(t, firstSeen.Format(time.RFC3339), attrs["posted_at"])

	for _, id := range []string{"emp-a", "emp-b"} {
		r, attrs = load(t, db, id)
		require.Equal(t, "full_time", *r.EmploymentType, id)
		require.Equal(t, "full_time", attrs["employment_type"], id)
	}

	r, attrs = load(t, db, "maid")
	require.False(t, r.Remote)
	require.Nil(t, r.GeoScope)
	require.Equal(t, "", attrs["remote_type"])
	require.NotContains(t, attrs, "geo_scope")
	for _, id := range []string{"remote-ok", "remote-cook"} {
		r, _ = load(t, db, id)
		require.True(t, r.Remote, id)
	}

	r, attrs = load(t, db, "ac-derive")
	require.Equal(t, "KE", *r.Country)
	require.Equal(t, "KE", attrs["country"])
	r, attrs = load(t, db, "ac-clear")
	require.Nil(t, r.Country)
	require.NotContains(t, attrs, "country")

	audits := auditRows(t, db)
	require.Len(t, audits, 6, "one audit row per changed row")
	byID := map[string]adminaudit.Entry{}
	for _, a := range audits {
		require.Equal(t, "opportunity", a.ResourceType)
		require.NotEmpty(t, a.Reason)
		byID[a.ResourceID] = a
	}
	require.Equal(t, catalogquality.ActionRemote, byID["maid"].Action)
	var before, after map[string]any
	require.NoError(t, json.Unmarshal(byID["maid"].Before, &before))
	require.NoError(t, json.Unmarshal(byID["maid"].After, &after))
	require.Equal(t, true, before["remote"])
	require.Equal(t, false, after["remote"])
	require.NoError(t, json.Unmarshal(byID["ac-clear"].Before, &before))
	require.Equal(t, "AC", before["country"])
	require.NotContains(t, byID, "clean")
	require.NotContains(t, byID, "remote-ok")

	// A second run (the next setup Job) changes nothing and audits nothing.
	rep, err = fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{}, rep)
	require.Len(t, auditRows(t, db), 6)
}
