package opening

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOpenedAtTheEnds(t *testing.T) {
	ctx := context.Background()
	assert.False(t, Opened(ctx, "job-1"), "no share set: nothing more than before")
	assert.False(t, Opened(WithShare(ctx, 0), "job-1"))
	assert.False(t, Opened(WithShare(ctx, -5), "job-1"))
	assert.True(t, Opened(WithShare(ctx, 100), "job-1"))
	assert.True(t, Opened(WithShare(ctx, 250), "job-1"))
	assert.False(t, Opened(WithShare(ctx, 50), ""), "a job without an id is never opened by chance")
}

// The share is close to what was asked, the same on every pass, and a higher
// share keeps every job a lower one did.
func TestOpenedIsAStableGrowingShare(t *testing.T) {
	const n = 20000
	prev := map[string]bool{}
	for _, pct := range []int{1, 10, 25, 50, 90} {
		ctx := WithShare(context.Background(), pct)
		in := map[string]bool{}
		for i := range n {
			key := fmt.Sprintf("https://careers.example.com/job/R-%d", i)
			if Opened(ctx, key) {
				in[key] = true
			}
			assert.Equal(t, in[key], Opened(ctx, key))
		}
		assert.InDelta(t, pct, float64(len(in))*100/n, 1.5, "share %d", pct)
		for key := range prev {
			assert.True(t, in[key], "%s dropped when the share rose to %d", key, pct)
		}
		prev = in
	}
}
