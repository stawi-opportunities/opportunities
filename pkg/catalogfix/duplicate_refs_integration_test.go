//go:build integration

package catalogfix_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Seekers' saved jobs and tracked applications follow a merged duplicate to
// the listing that survived, in the same setup run as the merge. A save the
// survivor already has is dropped; an application the survivor already has
// is kept where it is. A re-run changes nothing.
func TestRepointDuplicateReferences(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	day := func(d int) time.Time { return time.Date(2026, 12, d, 6, 0, 0, 0, time.UTC) }
	seedDuplicates(t, ctx, db, []dupRow{
		{id: "vf-1", source: "myjobmag", title: "Fleet Team Lead", issuer: "Victory Farms", country: "KE", city: "Nairobi", location: "Nairobi", firstSeen: day(3)},
		{id: "vf-2", source: "vfsite", title: "Fleet Team Lead at Victory Farms", issuer: "Victory Farms", country: "KE", city: "Nairobi", location: "Nairobi", firstSeen: day(4)},
		{id: "vf-3", source: "mabumbe", title: "Fleet Team Lead Job Victory Farms", issuer: "Victory Farms", country: "KE", location: "Kenya", firstSeen: day(4)},
		{id: "mk-1", source: "mabumbe", title: "Mechanical Operator", issuer: "Mikano International", country: "NG", location: "Nigeria", firstSeen: day(2)},
		{id: "mk-2", source: "mabumbe", title: "Mechanical Operator", issuer: "Mikano Internation", country: "NG", location: "Nigeria", firstSeen: day(4)},
		{id: "lv-1", source: "boarda", title: "Security Guard", issuer: "G4S Kenya", country: "KE", location: "Kenya", firstSeen: day(1)},
		// A chain left by earlier runs: ch-1 merged into ch-2, which was
		// later merged into ch-3.
		{id: "ch-1", source: "boarda", title: "Cook", issuer: "Hotel Lux", country: "KE", location: "Kenya", firstSeen: day(2), hidden: true},
		{id: "ch-2", source: "boardb", title: "Head Cook", issuer: "Hotel Lux", country: "KE", location: "Kenya", firstSeen: day(2), hidden: true},
		{id: "ch-3", source: "boardc", title: "Chef", issuer: "Hotel Lux", country: "KE", location: "Kenya", firstSeen: day(1)},
	})
	for dup, survivor := range map[string]string{"ch-1": "ch-2", "ch-2": "ch-3"} {
		require.NoError(t, g.Exec(`UPDATE opportunities SET hidden_reason = ? WHERE canonical_id = ?`,
			jobqueue.DuplicateHiddenReason(survivor), dup).Error)
	}

	savedAt := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	saves := []savedjobs.Record{
		{CandidateID: "cand-a", OpportunityID: "vf-2"}, // moves to vf-1
		{CandidateID: "cand-b", OpportunityID: "vf-2"}, // b already saved vf-1: dropped
		{CandidateID: "cand-b", OpportunityID: "vf-1", CreatedAt: savedAt},
		{CandidateID: "cand-c", OpportunityID: "vf-2"}, // moves to vf-1 ...
		{CandidateID: "cand-c", OpportunityID: "vf-3"}, // ... so this copy is dropped
		{CandidateID: "cand-d", OpportunityID: "lv-1"}, // not a duplicate
		{CandidateID: "cand-d", OpportunityID: "ch-1"}, // follows the chain to ch-3
	}
	for i := range saves {
		if saves[i].CreatedAt.IsZero() {
			saves[i].CreatedAt = savedAt.Add(time.Duration(i) * time.Hour)
		}
	}
	require.NoError(t, g.Create(&saves).Error)

	appliedAt := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	apps := []applications.ApplicationRecord{
		{ApplicationID: "app-a", CandidateID: "cand-a", OpportunityID: "vf-2"},  // moves to vf-1
		{ApplicationID: "app-b1", CandidateID: "cand-b", OpportunityID: "vf-1"}, // b's own on the survivor
		{ApplicationID: "app-b3", CandidateID: "cand-b", OpportunityID: "vf-3"}, // conflict: kept on vf-3
		{ApplicationID: "app-e", CandidateID: "cand-e", OpportunityID: "mk-2"},  // moves to mk-1
		{ApplicationID: "app-f", CandidateID: "cand-f", OpportunityID: "lv-1"},  // not a duplicate
	}
	for i := range apps {
		apps[i].MatchID = "manual_" + apps[i].ApplicationID
		apps[i].Status = "submitted"
		apps[i].Metadata = json.RawMessage(`{"method":"manual"}`)
		apps[i].CreatedAt, apps[i].UpdatedAt = appliedAt, appliedAt
	}
	require.NoError(t, g.Create(&apps).Error)
	require.NoError(t, g.Create(&applications.NoteRecord{NoteID: "note-a", ApplicationID: "app-a", Body: "Called HR"}).Error)

	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 3, rep.Duplicates, "vf-2, vf-3 and mk-2 are merged")
	// a, c (vf-2) and d (ch-1) saves moved; b's and c's extra copies
	// dropped; app-a and app-e moved.
	require.Equal(t, 7, rep.DuplicateReferences)

	savedBy := func(candidate string) map[string]time.Time {
		var rows []savedjobs.Record
		require.NoError(t, g.Where("candidate_id = ?", candidate).Find(&rows).Error)
		out := map[string]time.Time{}
		for _, r := range rows {
			out[r.OpportunityID] = r.CreatedAt.UTC()
		}
		return out
	}
	require.Equal(t, map[string]time.Time{"vf-1": savedAt}, savedBy("cand-a"), "moved, saved date kept")
	require.Equal(t, map[string]time.Time{"vf-1": savedAt}, savedBy("cand-b"), "the survivor save stays, the duplicate's is gone")
	require.Equal(t, map[string]time.Time{"vf-1": savedAt.Add(3 * time.Hour)}, savedBy("cand-c"), "two copies saved: one save of the survivor")
	require.Equal(t, map[string]time.Time{"lv-1": savedAt.Add(5 * time.Hour), "ch-3": savedAt.Add(6 * time.Hour)}, savedBy("cand-d"),
		"a live listing is untouched; a chain resolves to its last survivor")

	appOn := func(id string) applications.ApplicationRecord {
		var a applications.ApplicationRecord
		require.NoError(t, g.Where("application_id = ?", id).First(&a).Error)
		return a
	}
	for id, want := range map[string]string{"app-a": "vf-1", "app-b1": "vf-1", "app-b3": "vf-3", "app-e": "mk-1", "app-f": "lv-1"} {
		got := appOn(id)
		require.Equal(t, want, got.OpportunityID, id)
		require.True(t, got.UpdatedAt.Equal(appliedAt), "%s: the seeker's timeline is not touched", id)
	}
	var note applications.NoteRecord
	require.NoError(t, g.Where("note_id = ?", "note-a").First(&note).Error)
	require.Equal(t, "app-a", note.ApplicationID, "notes stay on the moved application")

	var audit catalogfix.RepairRecord
	require.NoError(t, g.Where("fixture = ? AND canonical_id = ?", "duplicate-references/v1", "vf-3").First(&audit).Error)
	require.Equal(t, "repoint", audit.Action)
	var after struct {
		Survivor         string   `json:"survivor"`
		SavesDropped     []string `json:"saves_dropped"`
		ApplicationsKept []struct {
			ApplicationID string `json:"application_id"`
		} `json:"applications_kept"`
	}
	require.NoError(t, json.Unmarshal(audit.After, &after))
	require.Equal(t, "vf-1", after.Survivor)
	require.Equal(t, []string{"cand-c"}, after.SavesDropped)
	require.Len(t, after.ApplicationsKept, 1)
	require.Equal(t, "app-b3", after.ApplicationsKept[0].ApplicationID)

	again, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Zero(t, again.DuplicateReferences, "a re-run changes nothing")
	var audits int64
	require.NoError(t, g.Raw(`SELECT count(*) FROM catalog_repairs WHERE fixture = 'duplicate-references/v1'`).Scan(&audits).Error)
	require.EqualValues(t, 4, audits, "vf-2, vf-3, mk-2 and ch-1, once each")
	require.Equal(t, "vf-3", appOn("app-b3").OpportunityID, "the kept application stays kept")
}
