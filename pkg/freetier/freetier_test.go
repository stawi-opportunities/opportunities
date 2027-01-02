package freetier_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// The server reads the very file the UI reads.
func TestDefault_IsUIDataFreeTier(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "ui", "data", "free_tier.json"))
	require.NoError(t, err)
	var want map[string]any
	require.NoError(t, json.Unmarshal(raw, &want))

	l := freetier.Default()
	require.EqualValues(t, want["visibleMatches"], l.VisibleMatches)
	require.GreaterOrEqual(t, l.VisibleMatches, 1, "free shortlist shows at least one match")
	require.LessOrEqual(t, l.VisibleMatches, 3, "free shortlist shows at most three matches")
	require.EqualValues(t, want["lockedPreview"], l.LockedPreview)
	require.EqualValues(t, want["alertDelayHours"], l.AlertDelayHours)
	require.EqualValues(t, want["savedJobsLimit"], l.SavedJobsLimit)
	require.Equal(t, want["directApply"], l.DirectApply)
	require.Equal(t, want["fitScore"], l.FitScore)
	require.Equal(t, want["atsReportFullMatches"], l.ATSReportFullMatches)
	require.False(t, l.ATSReportFullMatches, "the safe default until the owner decides")
	require.Equal(t, time.Duration(l.AlertDelayHours)*time.Hour, l.AlertDelay())
}

func TestParse_RejectsInvalidLimits(t *testing.T) {
	for _, raw := range []string{
		`{`,
		`{"visibleMatches":-1,"lockedPreview":6,"alertDelayHours":48,"savedJobsLimit":10}`,
		`{"visibleMatches":3,"lockedPreview":6,"alertDelayHours":-2,"savedJobsLimit":10}`,
		`{"visibleMatches":3,"lockedPreview":6,"alertDelayHours":48,"savedJobsLimit":-1}`,
		`{"visibleMatches":4,"lockedPreview":6,"alertDelayHours":48,"savedJobsLimit":10}`,
		`{"lockedPreview":6,"alertDelayHours":48,"savedJobsLimit":10}`,
	} {
		_, err := freetier.Parse([]byte(raw))
		require.Error(t, err, raw)
	}
}

type tierFake struct {
	paid map[string]bool
	err  error
}

func (f tierFake) Paid(_ context.Context, subject string) (bool, error) {
	return f.paid[subject], f.err
}

type shortlistFake struct {
	calls int
	list  matching.FreeShortlist
}

func (f *shortlistFake) FreeShortlist(_ context.Context, _ string, visible, locked int, _ float64) (matching.FreeShortlist, error) {
	f.calls++
	out := f.list
	if len(out.Unlocked) > visible {
		out.Unlocked = out.Unlocked[:visible]
	}
	if out.LockedCount > locked {
		out.LockedCount = locked
	}
	return out, nil
}

func TestGate_View(t *testing.T) {
	ctx := context.Background()
	sl := &shortlistFake{list: matching.FreeShortlist{Unlocked: []string{"a", "b", "c"}, LockedCount: 9}}
	lim := freetier.Default()
	lim.VisibleMatches = 3 // the gate's mechanics, with a free shortlist configured
	g := &freetier.Gate{Limits: lim, Tier: tierFake{paid: map[string]bool{"paid-user": true}}, Shortlist: sl}

	v, err := g.View(ctx, "paid-user", "paid-user")
	require.NoError(t, err)
	require.True(t, v.Paid)
	require.True(t, v.Allows("anything"))
	require.True(t, v.ShowFitScore())
	require.True(t, v.ShowDirectApply())
	require.Zero(t, sl.calls, "a paid user needs no shortlist")
	n, unlimited := v.SavedJobsCap()
	require.True(t, unlimited)
	require.Zero(t, n)

	v, err = g.View(ctx, "free-user", "cand-free")
	require.NoError(t, err)
	require.False(t, v.Paid)
	require.True(t, v.Allows("a"))
	require.False(t, v.Allows("d"))
	require.Equal(t, 6, v.LockedCount)
	require.False(t, v.ShowFitScore())
	require.False(t, v.ShowDirectApply())
	n, unlimited = v.SavedJobsCap()
	require.False(t, unlimited)
	require.Equal(t, 10, n)

	// The shipped free tier shows its top match (visibleMatches 1) and the
	// locked count; the rest of the shortlist stays locked.
	shipped := &freetier.Gate{Limits: freetier.Default(), Tier: tierFake{}, Shortlist: sl}
	v, err = shipped.View(ctx, "free-user", "cand-free")
	require.NoError(t, err)
	require.True(t, v.Allows("a"))
	require.False(t, v.Allows("b"))
	require.Equal(t, []string{"a"}, v.Unlocked())
	require.Equal(t, 6, v.LockedCount)

	// The tier lookup failing is an error, never a silent upgrade.
	g.Tier = tierFake{err: errors.New("db down")}
	_, err = g.View(ctx, "paid-user", "paid-user")
	require.Error(t, err)

	// No gate configured fails closed: unpaid, nothing unlocked, capped.
	var none *freetier.Gate
	v, err = none.View(ctx, "x", "x")
	require.NoError(t, err)
	require.False(t, v.Paid)
	require.False(t, v.Allows("a"))
	require.False(t, v.ShowFitScore())
	paid, err := none.Paid(ctx, "x")
	require.NoError(t, err)
	require.False(t, paid)
	require.Equal(t, freetier.Default(), none.Lim())

	// AllPaid is the explicit opt-out.
	v, err = freetier.AllPaid().View(ctx, "x", "x")
	require.NoError(t, err)
	require.True(t, v.Paid)
}
