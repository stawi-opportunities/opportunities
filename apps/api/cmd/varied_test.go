package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVariedOrder_CursorKeepsItsStart(t *testing.T) {
	o := newVariedOrder(time.Date(2026, 12, 19, 23, 59, 1, 2345, time.UTC))
	require.Equal(t, "varied|2026-12-19T23:59:01.000002Z", o.String())

	cut := encodeCursor("sig", o.String(), nil, nil)
	got, ok := cursorVariedOrder(cut)
	require.True(t, ok)
	require.Equal(t, o, got)
	_, ok = cursorLocalFirst(cut)
	require.False(t, ok, "not a local-first cursor")

	for _, order := range []string{"", "KE|2026-12-12", "varied|", "varied|2026-12-12", "varied|0001-01-01T00:00:00Z", "varied|2026-12-12T00:00:00Z' OR 1=1"} {
		_, ok := cursorVariedOrder(encodeCursor("sig", order, nil, nil))
		require.False(t, ok, order)
	}
	_, ok = cursorVariedOrder("not a cursor")
	require.False(t, ok)
}
