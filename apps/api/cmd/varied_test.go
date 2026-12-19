package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVariedOrder_CursorKeepsItsWindow(t *testing.T) {
	o := newVariedOrder(time.Date(2026, 12, 19, 23, 59, 0, 0, time.UTC))
	require.Equal(t, "varied|2026-12-12", o.String())

	cut := encodeCursor("sig", o.String(), nil, nil)
	got, ok := cursorVariedOrder(cut)
	require.True(t, ok)
	require.Equal(t, o, got)
	_, ok = cursorLocalFirst(cut)
	require.False(t, ok, "not a local-first cursor")

	for _, order := range []string{"", "KE|2026-12-12", "varied|", "varied|2026-13-01", "varied|2026-12-12' OR 1=1"} {
		_, ok := cursorVariedOrder(encodeCursor("sig", order, nil, nil))
		require.False(t, ok, order)
	}
	_, ok = cursorVariedOrder("not a cursor")
	require.False(t, ok)
}
