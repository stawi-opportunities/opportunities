package v1

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCandidateReembedder_StepNoopWithoutConfiguration(t *testing.T) {
	ctx := context.Background()

	for name, r := range map[string]*CandidateReembedder{
		"nil receiver": nil,
		"empty":        {},
	} {
		t.Run(name, func(t *testing.T) {
			n, err := r.Step(ctx)
			require.NoError(t, err)
			require.Zero(t, n)
		})
	}
}
