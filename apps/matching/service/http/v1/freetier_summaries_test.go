package v1_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type countsFake struct{ queued, delivered int }

func (c countsFake) SubscriptionSummary(context.Context, string, matching.ReadyFilter) (int, int, error) {
	return c.queued, c.delivered, nil
}

type paidSet map[string]bool

func (p paidSet) Paid(_ context.Context, s string) (bool, error) { return p[s], nil }

type noShortlist struct{}

func (noShortlist) FreeShortlist(context.Context, string, int, int, float64) (matching.FreeShortlist, error) {
	return matching.FreeShortlist{}, nil
}

// An unpaid candidate's match counters never exceed what the free tier
// shows; a paid candidate's are untouched.
func TestFreeTierSummaries_CapsUnpaidCounts(t *testing.T) {
	limits := freetier.Default()
	most := limits.VisibleMatches + limits.LockedPreview
	s := v1.FreeTierSummaries{
		Inner: countsFake{queued: most + 40, delivered: most + 7},
		Gate:  &freetier.Gate{Limits: limits, Tier: paidSet{"paid": true}, Shortlist: noShortlist{}},
	}
	q, d, err := s.SubscriptionSummary(context.Background(), "free", matching.ReadyFilter{})
	require.NoError(t, err)
	require.Equal(t, most, q)
	require.Equal(t, most, d)
	q, d, err = s.SubscriptionSummary(context.Background(), "paid", matching.ReadyFilter{})
	require.NoError(t, err)
	require.Equal(t, most+40, q)
	require.Equal(t, most+7, d)
}

type floorFake struct{ got matching.ReadyFilter }

func (f *floorFake) SubscriptionSummary(_ context.Context, _ string, ready matching.ReadyFilter) (int, int, error) {
	f.got = ready
	return 0, 0, nil
}

// An unpaid candidate's count uses the floor and freshness of their shortlist.
func TestFreeTierSummaries_CountsFromTheListFloor(t *testing.T) {
	inner := &floorFake{}
	s := v1.FreeTierSummaries{Inner: inner, Gate: &freetier.Gate{
		Limits: freetier.Default(), Tier: paidSet{"paid": true}, Shortlist: noShortlist{}, MinScore: 0.8}}
	for who, want := range map[string]matching.ReadyFilter{
		"free": {MinScore: 0.8, CurrentProfile: true}, "paid": {},
	} {
		_, _, err := s.SubscriptionSummary(context.Background(), who, matching.ReadyFilter{})
		require.NoError(t, err)
		require.Equal(t, want, inner.got, who)
	}
}

// A nil gate is not paid: capped at the default limits, no panic.
func TestFreeTierSummaries_NilGateIsFree(t *testing.T) {
	limits := freetier.Default()
	most := limits.VisibleMatches + limits.LockedPreview
	q, d, err := v1.FreeTierSummaries{Inner: countsFake{queued: most + 1, delivered: most + 1}}.
		SubscriptionSummary(context.Background(), "c", matching.ReadyFilter{})
	require.NoError(t, err)
	require.Equal(t, []int{most, most}, []int{q, d})
}
