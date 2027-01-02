package alerts

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDispatcher_SweepNoopWithoutDatabase(t *testing.T) {
	ctx := context.Background()

	var nilDispatcher *Dispatcher
	sum, err := nilDispatcher.Sweep(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, sum)

	sum, err = (&Dispatcher{}).Sweep(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, sum)
}
