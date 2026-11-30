//go:build integration

package seeds_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
)

// releasedRetirements are the retirements v8.3.6 to v8.3.8 shipped for the
// global boards (pkg/seeds/retired.json then): a setup Job of one of those
// releases may already have paused the boards.
const releasedRetirements = `[
  {"id": "themuse-arbeitnow-2026-11", "dropped": true, "reason": "released",
   "sources": [{"source_type": "api", "base_url": "https://www.themuse.com"},
               {"source_type": "api", "base_url": "https://arbeitnow.com"}]},
  {"id": "remote-feeds-2026-12", "dropped": true, "reason": "released",
   "sources": [{"source_type": "api", "base_url": "https://remoteok.com"},
               {"source_type": "api", "base_url": "https://jobicy.com"}]}
]`

// Africa first, not only: the setup Job resumes the global boards a
// released retirement paused (RemoteOK, Arbeitnow), and only while that
// retirement still holds them. A board paused for failures before the
// retirement (Jobicy here) and The Muse (still retired) stay paused, and a
// second run changes nothing.
func TestApplyUnretirements_ResumesOnlySourcesTheRetirementStillHolds(t *testing.T) {
	ctx := context.Background()
	db, _ := seedDB(t, ctx)
	sources := repository.NewSourceRepository(db)
	retirements := repository.NewSeedRetirementRepository(db)
	_, err := seeds.LoadAndInsert(ctx, "../../seeds", sources, nil)
	require.NoError(t, err)
	inserted, err := sources.InsertIfAbsent(ctx, &domain.Source{Type: domain.SourceAPI, BaseURL: "https://www.themuse.com",
		Status: domain.SourceActive, Kinds: pq.StringArray{"job"}})
	require.NoError(t, err)
	require.True(t, inserted)

	get := func(base string) *domain.Source {
		t.Helper()
		row, err := sources.GetByTypeAndURL(ctx, domain.SourceAPI, base)
		require.NoError(t, err)
		require.NotNil(t, row, base)
		return row
	}
	// Jobicy failed five times in a row before the release: the crawler
	// paused it for failures.
	jobicy := get("https://jobicy.com")
	require.NoError(t, sources.RecordFailure(ctx, jobicy.ID, 0.2, 5))
	require.Equal(t, domain.SourcePaused, get("https://jobicy.com").Status)

	var released []seeds.Retirement
	require.NoError(t, json.Unmarshal([]byte(releasedRetirements), &released))
	n, err := seeds.ApplyRetirements(ctx, retirements, released)
	require.NoError(t, err)
	require.Equal(t, 3, n, "The Muse, Arbeitnow and RemoteOK paused; Jobicy was already paused")
	require.Equal(t, "seed-retire:remote-feeds-2026-12", get("https://remoteok.com").LastStoppedBy)
	current, err := seeds.Retirements()
	require.NoError(t, err)
	_, err = seeds.ApplyRetirements(ctx, retirements, current) // the other retirements, as setup applies them
	require.NoError(t, err)

	list, err := seeds.Unretirements()
	require.NoError(t, err)
	n, err = seeds.ApplyUnretirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Equal(t, 2, n, "RemoteOK and Arbeitnow resumed")

	for base, want := range map[string]domain.SourceStatus{
		"https://remoteok.com":    domain.SourceActive,
		"https://arbeitnow.com":   domain.SourceActive,
		"https://jobicy.com":      domain.SourcePaused, // paused for failures, not by the retirement
		"https://www.themuse.com": domain.SourcePaused, // still retired
	} {
		row := get(base)
		require.Equal(t, want, row.Status, base)
		if want == domain.SourceActive {
			require.Empty(t, row.LastStoppedBy, "%s: no retirement marker, so its listings are not drained", base)
			require.Zero(t, row.ConsecutiveFailures, base)
		}
	}
	require.Equal(t, "seed-retire:themuse-arbeitnow-2026-11", get("https://www.themuse.com").LastStoppedBy)

	// The current retirement list no longer names them, and the released
	// retirements are recorded: neither pauses them again.
	n, err = seeds.ApplyRetirements(ctx, retirements, append(current, released...))
	require.NoError(t, err)
	require.Zero(t, n)
	n, err = seeds.ApplyUnretirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Zero(t, n, "idempotent")
	require.Equal(t, domain.SourceActive, get("https://remoteok.com").Status)
}

// A retired source changed since (an operator's pause or stop, a health
// transition clears the marker) or held by another retirement is never
// resumed by taking a retirement back.
func TestApplyUnretirements_LeavesSourcesPausedForOtherReasons(t *testing.T) {
	ctx := context.Background()
	db, _ := seedDB(t, ctx)
	sources := repository.NewSourceRepository(db)
	retirements := repository.NewSeedRetirementRepository(db)

	bases := []string{"https://a.example.org", "https://b.example.org", "https://c.example.org", "https://d.example.org", "https://e.example.org"}
	ids := map[string]string{}
	for _, b := range bases {
		src := &domain.Source{Type: domain.SourceAPI, BaseURL: b, Status: domain.SourceActive, Kinds: pq.StringArray{"job"}}
		inserted, err := sources.InsertIfAbsent(ctx, src)
		require.NoError(t, err)
		require.True(t, inserted)
		row, err := sources.GetByTypeAndURL(ctx, domain.SourceAPI, b)
		require.NoError(t, err)
		ids[b] = row.ID
	}
	retire := func(id string, bases ...string) seeds.Retirement {
		r := seeds.Retirement{ID: id, Reason: "test"}
		for _, b := range bases {
			r.Sources = append(r.Sources, struct {
				SourceType domain.SourceType `json:"source_type"`
				BaseURL    string            `json:"base_url"`
			}{domain.SourceAPI, b})
		}
		return r
	}
	n, err := seeds.ApplyRetirements(ctx, retirements, []seeds.Retirement{
		retire("taken-back", bases[0], bases[1], bases[2], bases[3]),
		retire("kept", bases[4]),
	})
	require.NoError(t, err)
	require.Equal(t, 5, n)

	// a: still held by the retirement. b: an operator paused it again.
	// c: an operator stopped it. d: a failure after the retirement.
	require.NoError(t, sources.PauseSource(ctx, ids[bases[1]]))
	require.NoError(t, sources.StopSource(ctx, ids[bases[2]], "operator@example.org", time.Now()))
	require.NoError(t, sources.RecordFailure(ctx, ids[bases[3]], 0.1, 6))

	var back seeds.Unretirement
	require.NoError(t, json.Unmarshal([]byte(`{"retirement_id": "taken-back", "reason": "test", "sources": [
		{"source_type": "api", "base_url": "https://a.example.org"},
		{"source_type": "api", "base_url": "https://b.example.org"},
		{"source_type": "api", "base_url": "https://c.example.org"},
		{"source_type": "api", "base_url": "https://d.example.org"},
		{"source_type": "api", "base_url": "https://e.example.org"},
		{"source_type": "api", "base_url": "https://missing.example.org"}]}`), &back))
	n, err = seeds.ApplyUnretirements(ctx, retirements, []seeds.Unretirement{back})
	require.NoError(t, err)
	require.Equal(t, 1, n, "only a, still held by the retirement taken back")

	for b, want := range map[string]domain.SourceStatus{
		bases[0]: domain.SourceActive,
		bases[1]: domain.SourcePaused,
		bases[2]: domain.SourceDisabled,
		bases[3]: domain.SourcePaused,
		bases[4]: domain.SourcePaused, // held by another retirement
	} {
		row, err := sources.GetByTypeAndURL(ctx, domain.SourceAPI, b)
		require.NoError(t, err)
		require.Equal(t, want, row.Status, b)
	}
}
