package v1_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	meV1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

func TestReembedCandidate_NothingToEmbedSettles(t *testing.T) {
	t.Parallel()
	err := meV1.ReembedCandidate(context.Background(), &meV1.Deps{Placement: &placement.Service{}}, "cand_1")
	require.ErrorIs(t, err, placement.ErrNothingToEmbed)

	require.Error(t, meV1.ReembedCandidate(context.Background(), &meV1.Deps{}, "cand_1"))
}
