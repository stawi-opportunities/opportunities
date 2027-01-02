package cvupload_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
)

func TestReaper_NoopWithoutJobs(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	sum, err := cvupload.ReapOnceLimit(ctx, nil, now, 10)
	require.NoError(t, err)
	require.Zero(t, sum)

	sum, err = cvupload.ReapOnce(ctx, nil, now)
	require.NoError(t, err)
	require.Zero(t, sum)

	runner := cvupload.ReaperRunner{Now: func() time.Time { return now }}
	sum, err = runner.RunOnce(ctx)
	require.NoError(t, err)
	require.Zero(t, sum)
}
