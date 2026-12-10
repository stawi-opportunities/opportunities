//go:build integration

package catalogfix_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestExpireStaleListings_ExpiresOnceWithAnAuditRow(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	now := time.Now().UTC()
	day := 24 * time.Hour

	type listing struct {
		id, source          string
		posted, deadline    *time.Time
		firstSeen, lastSeen time.Time
		status              string
	}
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	rows := []listing{
		{id: "cook-2021", posted: ago(1782 * day), firstSeen: now.Add(-3 * day), lastSeen: now},
		{id: "aged", posted: ago(150 * day), firstSeen: now.Add(-150 * day), lastSeen: now.Add(-30 * day)},
		{id: "unposted", firstSeen: now.Add(-130 * day), lastSeen: now.Add(-30 * day)},
		{id: "reconfirmed", posted: ago(200 * day), firstSeen: now.Add(-200 * day), lastSeen: now.Add(-1 * day)},
		{id: "fresh", posted: ago(20 * day), firstSeen: now.Add(-20 * day), lastSeen: now.Add(-20 * day)},
		{id: "deadline", posted: ago(900 * day), deadline: ago(-10 * day), firstSeen: now.Add(-900 * day), lastSeen: now.Add(-90 * day)},
		{id: "hire", source: jobqueue.EmployerSourceID, posted: ago(900 * day), firstSeen: now.Add(-900 * day), lastSeen: now.Add(-90 * day)},
	}
	for _, r := range rows {
		var src *string
		if r.source != "" {
			src = &r.source
		}
		require.NoError(t, g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, source_id, title, apply_url, posted_at, deadline, first_seen_at, last_seen_at)
			VALUES (?, ?, 'job', ?, 'Cook', 'https://x.test/'||?, ?, ?, ?, ?)`,
			r.id, "s-"+r.id, src, r.id, r.posted, r.deadline, r.firstSeen, r.lastSeen).Error)
	}

	n, err := catalogfix.ExpireStaleListings(g, jobqueue.DefaultRetentionPolicy(), now)
	require.NoError(t, err)
	require.Equal(t, 3, n)

	status := func(id string) string {
		var st string
		require.NoError(t, g.Raw(`SELECT status FROM opportunities WHERE canonical_id = ?`, id).Scan(&st).Error)
		return st
	}
	for id, want := range map[string]string{
		"cook-2021": jobqueue.StatusExpired, "aged": jobqueue.StatusExpired, "unposted": jobqueue.StatusExpired,
		"reconfirmed": jobqueue.StatusActive, "fresh": jobqueue.StatusActive, "deadline": jobqueue.StatusActive, "hire": jobqueue.StatusActive,
	} {
		require.Equal(t, want, status(id), id)
	}

	var audit []catalogfix.RepairRecord
	require.NoError(t, g.Where("fixture = ?", catalogfix.RetentionFixture).Order("canonical_id").Find(&audit).Error)
	require.Len(t, audit, 3)
	require.Equal(t, "aged", audit[0].CanonicalID)
	require.Equal(t, "expire", audit[0].Action)
	require.Contains(t, audit[0].Reason, "not seen by a crawl")
	require.Equal(t, "cook-2021", audit[1].CanonicalID)
	require.Contains(t, audit[1].Reason, "over 8760h0m0s ago")
	require.JSONEq(t, `{"status":"expired"}`, string(audit[1].After))

	// Idempotent: a re-run changes and records nothing.
	n, err = catalogfix.ExpireStaleListings(g, jobqueue.DefaultRetentionPolicy(), now)
	require.NoError(t, err)
	require.Zero(t, n)
	var count int64
	require.NoError(t, g.Model(&catalogfix.RepairRecord{}).Where("fixture = ?", catalogfix.RetentionFixture).Count(&count).Error)
	require.EqualValues(t, 3, count)

	// A disabled policy does nothing.
	n, err = catalogfix.ExpireStaleListings(g, jobqueue.RetentionPolicy{}, now.Add(1000*day))
	require.NoError(t, err)
	require.Zero(t, n)
}
