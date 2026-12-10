//go:build integration

package catalogquality_test

import (
	"context"
	"encoding/json"
	"fmt"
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
	require.NoError(t, db.Where("actor_id = ? AND resource_type = ?", catalogquality.Actor, "opportunity").
		Order("resource_id, action").Find(&out).Error)
	return out
}

func auditOf(t *testing.T, audits []adminaudit.Entry, id string) (adminaudit.Entry, map[string]any, map[string]any) {
	t.Helper()
	for _, a := range audits {
		if a.ResourceID == id {
			var before, after map[string]any
			require.NoError(t, json.Unmarshal(a.Before, &before))
			require.NoError(t, json.Unmarshal(a.After, &after))
			return a, before, after
		}
	}
	t.Fatalf("no audit row for %s", id)
	return adminaudit.Entry{}, nil, nil
}

func TestRun_FixesBadRowsAuditsAndIsANoOpOnRerun(t *testing.T) {
	ctx, db := setupJobDB(t)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	firstSeen := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	past := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	future := time.Date(2027, 11, 30, 0, 0, 0, 0, time.UTC)

	seed(t, db, []seedRow{
		// A future posting date: becomes the first sighting, or now when
		// the first sighting is itself ahead of the clock.
		{id: "future", title: "Accountant", country: "KE", posted: future,
			firstSeen: firstSeen, attrs: map[string]any{"posted_at": "2027-11-30T00:00:00Z"}},
		{id: "future-seen-ahead", title: "Accountant", country: "KE", posted: future,
			firstSeen: now.Add(time.Hour)},
		// Employment type spellings: one stored key, column and attribute,
		// across batch boundaries (batch size 2).
		{id: "emp-a", title: "Accountant", country: "KE", employment: "Full-Time", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"employment_type": "Full-Time"}},
		{id: "emp-b", title: "Clerk", country: "KE", employment: "FULL_TIME", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"employment_type": "full time"}},
		{id: "emp-c", title: "Clerk", country: "KE", employment: "contractor", posted: past, firstSeen: firstSeen},
		{id: "emp-d", title: "Clerk", country: "KE", employment: "full_time ", posted: past, firstSeen: firstSeen},
		{id: "emp-e", title: "Clerk", country: "KE", employment: "Part Time", posted: past, firstSeen: firstSeen},
		// The NEAIMS housemaid flagged remote: on-site, not remote.
		{id: "maid", title: "HOUSEMAID", country: "SA", remote: true, geoScope: "remote", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote", "geo_scope": "remote", "occupation": "Housekeeper"}},
		// Its only remote flag is attributes.remote_type.
		{id: "maid-attr", title: "House Maid", country: "SA", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote"}},
		// Remote jobs, and an on-site title the listing says is remote, stay.
		{id: "remote-ok", title: "Customer Support Agent", country: "KE", remote: true, posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote"}},
		{id: "remote-cook", title: "Remote Recipe Tester / Cook", country: "KE", remote: true, posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote"}},
		{id: "remote-loc", title: "Cook", country: "KE", remote: true, posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"remote_type": "remote", "location_text": "Remote (work from home)"}},
		// Two-letter countries that are no country: re-derived, else cleared;
		// "UK" is Great Britain.
		{id: "ac-derive", title: "Driver", country: "AC", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"country": "AC", "location_text": "Nairobi, Kenya"}},
		{id: "ac-clear", title: "Teacher", country: "AC", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"country": "AC"}},
		{id: "uk", title: "Teacher", country: "UK", posted: past, firstSeen: firstSeen},
		{id: "uk-lower", title: "Teacher", country: "uk", posted: past, firstSeen: firstSeen},
		// The column holds no country but the attribute a valid one.
		{id: "xx-attr", title: "Teacher", country: "XX", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"country": "KE"}},
		// Already clean.
		{id: "clean", title: "Nurse", country: "KE", employment: "part_time", posted: past, firstSeen: firstSeen,
			attrs: map[string]any{"employment_type": "part_time"}},
	})

	fix := &catalogquality.Backfill{DB: db, BatchSize: 2, Now: func() time.Time { return now }}
	rep, err := fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{PostedAt: 2, EmploymentType: 5, Remote: 2, Country: 5}, rep)

	r, attrs := load(t, db, "future")
	require.True(t, firstSeen.Equal(r.PostedAt.UTC()), "posted_at %s", r.PostedAt)
	require.Equal(t, firstSeen.Format(time.RFC3339), attrs["posted_at"])
	r, attrs = load(t, db, "future-seen-ahead")
	require.True(t, now.Equal(r.PostedAt.UTC()), "posted_at %s", r.PostedAt)
	require.NotContains(t, attrs, "posted_at", "no attribute is added where the row had none")

	for id, want := range map[string]string{"emp-a": "full_time", "emp-b": "full_time", "emp-c": "contract",
		"emp-d": "full_time", "emp-e": "part_time"} {
		r, attrs = load(t, db, id)
		require.Equal(t, want, *r.EmploymentType, id)
		if _, ok := attrs["employment_type"]; ok {
			require.Equal(t, want, attrs["employment_type"], id)
		}
	}

	r, attrs = load(t, db, "maid")
	require.False(t, r.Remote)
	require.Nil(t, r.GeoScope)
	require.Equal(t, "", attrs["remote_type"])
	require.NotContains(t, attrs, "geo_scope")
	_, attrs = load(t, db, "maid-attr")
	require.Equal(t, "", attrs["remote_type"])
	for _, id := range []string{"remote-ok", "remote-cook", "remote-loc"} {
		r, _ = load(t, db, id)
		require.True(t, r.Remote, id)
	}

	r, attrs = load(t, db, "ac-derive")
	require.Equal(t, "KE", *r.Country)
	require.Equal(t, "KE", attrs["country"])
	r, attrs = load(t, db, "ac-clear")
	require.Nil(t, r.Country)
	require.NotContains(t, attrs, "country")
	for _, id := range []string{"uk", "uk-lower"} {
		r, _ = load(t, db, id)
		require.Equal(t, "GB", *r.Country, id)
	}
	r, attrs = load(t, db, "xx-attr")
	require.Equal(t, "KE", *r.Country, "the attribute's valid code is kept")
	require.Equal(t, "KE", attrs["country"])

	audits := auditRows(t, db)
	require.Len(t, audits, 14, "one audit row per changed row")
	for _, a := range audits {
		require.Equal(t, "opportunity", a.ResourceType)
		require.NotEmpty(t, a.Reason)
	}
	a, before, after := auditOf(t, audits, "future")
	require.Equal(t, catalogquality.ActionPostedAt, a.Action)
	require.Equal(t, "2027-11-30T00:00:00Z", before["posted_at"])
	require.Equal(t, firstSeen.Format(time.RFC3339), after["posted_at"])
	a, before, after = auditOf(t, audits, "emp-b")
	require.Equal(t, catalogquality.ActionEmploymentType, a.Action)
	require.Equal(t, "FULL_TIME", before["employment_type"])
	require.Equal(t, "full time", before["attributes.employment_type"])
	require.Equal(t, "full_time", after["employment_type"])
	require.Equal(t, "full_time", after["attributes.employment_type"])
	a, before, after = auditOf(t, audits, "maid")
	require.Equal(t, catalogquality.ActionRemote, a.Action)
	require.Equal(t, true, before["remote"])
	require.Equal(t, "remote", before["geo_scope"])
	require.Equal(t, "remote", before["attributes.geo_scope"])
	require.Equal(t, "remote", before["attributes.remote_type"])
	require.Equal(t, false, after["remote"])
	require.Equal(t, "", after["geo_scope"])
	require.Equal(t, "", after["attributes.geo_scope"])
	require.Equal(t, "", after["attributes.remote_type"])
	a, before, after = auditOf(t, audits, "ac-clear")
	require.Equal(t, catalogquality.ActionCountry, a.Action)
	require.Equal(t, "AC", before["country"])
	require.Equal(t, "", after["country"])
	_, before, after = auditOf(t, audits, "uk-lower")
	require.Equal(t, "uk", before["country"])
	require.Equal(t, "GB", after["country"])
	for _, id := range []string{"clean", "remote-ok", "remote-cook", "remote-loc"} {
		for _, a := range audits {
			require.NotEqual(t, id, a.ResourceID)
		}
	}

	// The audit log is append-only in the product database too.
	require.Error(t, db.Exec(`UPDATE admin_audit_log SET reason = 'x' WHERE actor_id = ?`, catalogquality.Actor).Error)
	require.Error(t, db.Exec(`DELETE FROM admin_audit_log WHERE actor_id = ?`, catalogquality.Actor).Error)

	// The employment-type pass changed rows: not done until a run finds
	// nothing left.
	require.Zero(t, campaignMarks(t, db))

	// A second run (the next setup Job) changes nothing and audits nothing
	// but closes the employment-type pass.
	rep, err = fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{}, rep)
	require.Len(t, auditRows(t, db), 14)
	require.Equal(t, 1, campaignMarks(t, db))
	rep, err = fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{}, rep)
	require.Equal(t, 1, campaignMarks(t, db), "marked once")

	// The employment-type pass is one-shot: a later row in a board's
	// spelling (none arrive since ingest stores the key) is not read again.
	seed(t, db, []seedRow{{id: "emp-late", title: "Clerk", country: "KE", employment: "Full-Time", posted: past, firstSeen: firstSeen}})
	rep, err = fix.Run(ctx)
	require.NoError(t, err)
	require.Zero(t, rep.EmploymentType)
	r, _ = load(t, db, "emp-late")
	require.Equal(t, "Full-Time", *r.EmploymentType)
}

func campaignMarks(t *testing.T, db *gorm.DB) int {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&adminaudit.Entry{}).Where("actor_id = ? AND action = ? AND resource_id = ?",
		catalogquality.Actor, catalogquality.ActionCampaignDone, catalogquality.EmploymentTypeCampaign).Count(&n).Error)
	return int(n)
}

// A row changed by ingest between the read and the write is not
// overwritten and not audited; the next run sees it again.
func TestApply_LostRaceLeavesRowAndAuditsNothing(t *testing.T) {
	ctx, db := setupJobDB(t)
	firstSeen := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	seed(t, db, []seedRow{{id: "emp", title: "Clerk", country: "KE", employment: "Part-Time",
		posted: firstSeen, firstSeen: firstSeen}})

	// The backfill read "Full-Time"; ingest has since written "Part-Time".
	n, err := catalogquality.ApplyEmploymentChange(ctx, db, "emp", "Full-Time", "full_time")
	require.NoError(t, err)
	require.Zero(t, n)
	r, _ := load(t, db, "emp")
	require.Equal(t, "Part-Time", *r.EmploymentType)
	require.Empty(t, auditRows(t, db))
}

// A row whose write fails is skipped and reported; the rest of its batch
// and the other repairs still apply.
func TestRun_FailingRowDoesNotStopTheRest(t *testing.T) {
	ctx, db := setupJobDB(t)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	firstSeen := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	seed(t, db, []seedRow{
		{id: "emp-bad", title: "Clerk", country: "KE", employment: "Full-Time", posted: firstSeen, firstSeen: firstSeen},
		{id: "emp-ok", title: "Clerk", country: "KE", employment: "Part-Time", posted: firstSeen, firstSeen: firstSeen},
		{id: "ac", title: "Teacher", country: "AC", posted: firstSeen, firstSeen: firstSeen},
	})
	// A trigger stands in for any row-level failure (a constraint, a bad value).
	require.NoError(t, db.Exec(`CREATE FUNCTION fail_emp_bad() RETURNS trigger AS $$
		BEGIN IF NEW.canonical_id = 'emp-bad' THEN RAISE EXCEPTION 'row refused'; END IF; RETURN NEW; END $$ LANGUAGE plpgsql`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_emp_bad BEFORE UPDATE ON opportunities
		FOR EACH ROW EXECUTE FUNCTION fail_emp_bad()`).Error)

	fix := &catalogquality.Backfill{DB: db, BatchSize: 10, Now: func() time.Time { return now }}
	rep, err := fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{EmploymentType: 1, Country: 1, Failed: 1}, rep)
	r, _ := load(t, db, "emp-ok")
	require.Equal(t, "part_time", *r.EmploymentType)
	r, _ = load(t, db, "emp-bad")
	require.Equal(t, "Full-Time", *r.EmploymentType)
	require.Len(t, auditRows(t, db), 2)
	require.Zero(t, campaignMarks(t, db), "a pass with a failed row is not done")

	// Once the row can be written, the next run repairs it and completes
	// the pass.
	require.NoError(t, db.Exec(`DROP TRIGGER fail_emp_bad ON opportunities`).Error)
	rep, err = fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{EmploymentType: 1}, rep)
	r, _ = load(t, db, "emp-bad")
	require.Equal(t, "full_time", *r.EmploymentType)
	require.Zero(t, campaignMarks(t, db), "a run that changed rows does not close the pass")
	_, err = fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, campaignMarks(t, db))
}

// A batch larger than one write transaction is written in several, every
// row repaired and audited once.
func TestRun_BatchSpansSeveralWriteTransactions(t *testing.T) {
	ctx, db := setupJobDB(t)
	at := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	rows := make([]seedRow, 0, 120)
	for i := range 120 {
		rows = append(rows, seedRow{id: fmt.Sprintf("emp-%03d", i), title: "Clerk", country: "KE",
			employment: "Full-Time", posted: at, firstSeen: at})
	}
	seed(t, db, rows)

	fix := &catalogquality.Backfill{DB: db, BatchSize: 500, Now: func() time.Time { return at.Add(time.Hour) }}
	rep, err := fix.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogquality.Report{EmploymentType: 120}, rep)
	require.Len(t, auditRows(t, db), 120)
	var left int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM opportunities WHERE employment_type <> 'full_time'`).Scan(&left).Error)
	require.Zero(t, left)
}
