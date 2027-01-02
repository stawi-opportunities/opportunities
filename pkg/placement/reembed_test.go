package placement_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

func TestReembedWorker_SweepNoopWithoutConfiguration(t *testing.T) {
	ctx := context.Background()

	var nilWorker *placement.ReembedWorker
	sum, err := nilWorker.Sweep(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, sum)

	sum, err = (&placement.ReembedWorker{}).Sweep(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, sum)
}
