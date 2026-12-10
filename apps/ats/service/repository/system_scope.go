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
// policy in any tenancy security mode. Use it for process-local work and for
// a candidate acting on their own rows across employers (the query is then
// bound to the caller's profile id from their claims), never to widen what
// an employer request can reach.
func SystemScope(ctx context.Context, reason string) context.Context {
	return tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{
		ServiceName: SystemPrincipalService,
		Reason:      reason,
		AllowGlobal: true,
	})
}
