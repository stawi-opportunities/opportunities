package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

func TestMapConnectErr(t *testing.T) {
	rawSQL := errors.New(`ERROR: relation "ats_jobs" does not exist: SELECT * FROM "ats_jobs" WHERE tenant_id = 'secret'`)
	dup := fmt.Errorf("ats: create: %w", &pgconn.PgError{Code: "23505", Message: `duplicate key value violates unique constraint "ats_app_active_unique"`})
	cases := []struct {
		name     string
		err      error
		code     connect.Code
		noLeakOf string
	}{
		{"not found", models.ErrNotFound, connect.CodeNotFound, ""},
		{"conflict", fmt.Errorf("%w: active application already exists", models.ErrConflict), connect.CodeAlreadyExists, ""},
		{"unique violation (23505)", dup, connect.CodeAlreadyExists, "ats_app_active_unique"},
		{"invalid", fmt.Errorf("%w: title required", models.ErrInvalid), connect.CodeInvalidArgument, ""},
		{"forbidden", models.ErrForbidden, connect.CodePermissionDenied, ""},
		{"rate limited", models.ErrRateLimited, connect.CodeResourceExhausted, ""},
		{"unavailable", models.ErrUnavailable, connect.CodeUnavailable, ""},
		// A peer's reason (here service-profile's) is logged, not returned.
		{"unavailable with a peer's reason", fmt.Errorf("%w: profile: %w", models.ErrUnavailable,
			errors.New("pq: relation profiles_secret does not exist")), connect.CodeUnavailable, "profiles_secret"},
		{"raw database error", rawSQL, connect.CodeInternal, "SELECT"},
		{"canceled", context.Canceled, connect.CodeCanceled, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapConnectErr(context.Background(), tc.err)
			var ce *connect.Error
			require.ErrorAs(t, got, &ce)
			require.Equal(t, tc.code, ce.Code())
			if tc.noLeakOf != "" {
				require.False(t, strings.Contains(ce.Message(), tc.noLeakOf), "message %q leaks %q", ce.Message(), tc.noLeakOf)
			}
		})
	}
}
