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

func (c countsFake) SubscriptionSummary(context.Context, string) (int, int, error) {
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
	q, d, err := s.SubscriptionSummary(context.Background(), "free")
	require.NoError(t, err)
	require.Equal(t, most, q)
	require.Equal(t, most, d)
	q, d, err = s.SubscriptionSummary(context.Background(), "paid")
	require.NoError(t, err)
	require.Equal(t, most+40, q)
	require.Equal(t, most+7, d)
}
