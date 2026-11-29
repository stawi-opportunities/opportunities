package repository

import (
	"context"

	"github.com/pitabwire/frame/v3/tenancy"
)

// SystemPrincipalService is the service name allowlisted for match-all
// tenancy elevation (frame.WithSystemPrincipalAllowGlobal in cmd/main.go).
const SystemPrincipalService = "service_ats"

// SystemScope marks ctx for cross-tenant background work such as
// the notification outbox drain. Every row is visible under the fail-closed RLS
// policy in any tenancy security mode. Use it only for process-local work,
// never for a request context.
func SystemScope(ctx context.Context, reason string) context.Context {
	return tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{
		ServiceName: SystemPrincipalService,
		Reason:      reason,
		AllowGlobal: true,
	})
}
