package business

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// A calendar refusal is retried only while the bound workspace is new
// (its grant may still be on its way), and only a refusal.
func TestFreshRetry(t *testing.T) {
	old := freshRetryDelays
	freshRetryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { freshRetryDelays = old })

	denied := connect.NewError(connect.CodePermissionDenied, "no grant yet")
	bound := func(created time.Time) context.Context {
		ws := &models.Workspace{Name: "Acme"}
		ws.ID, ws.CreatedAt = "ws", created
		return WithWorkspace(context.Background(), ws, models.RoleOwner)
	}
	calls := func(ctx context.Context, results ...error) (int, error) {
		n := 0
		_, err := freshRetry(ctx, func() (int, error) {
			n++
			if n <= len(results) {
				return 0, results[n-1]
			}
			return 1, nil
		})
		return n, err
	}

	n, err := calls(bound(time.Now()), denied, denied)
	require.NoError(t, err, "a new workspace's refusal is retried until the grant arrives")
	require.Equal(t, 3, n)

	n, err = calls(bound(time.Now()), denied, denied, denied, denied, denied)
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "bounded")
	require.Equal(t, 4, n)

	n, err = calls(bound(time.Now().Add(-2*time.Minute)), denied)
	require.Error(t, err, "an older workspace's refusal is final")
	require.Equal(t, 1, n)

	n, err = calls(bound(time.Now()), connect.NewError(connect.CodeInvalidArgument, "bad"))
	require.Error(t, err)
	require.Equal(t, 1, n, "only a refusal is retried")

	n, err = calls(context.Background(), denied)
	require.Error(t, err)
	require.Equal(t, 1, n, "no workspace bound (a candidate call): no retry")
}
