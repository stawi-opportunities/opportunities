package main

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/pitabwire/frame/v3/tenancy"
)

// dbReadiness is the api's readiness check (/readyz): one connection ping,
// answered from a short cache so frequent probes from every replica do not
// turn into a stream of round trips. Liveness (/livez) never touches the
// database: a slow or failing database takes a replica out of the Service
// rotation, it must not restart the process.
type dbReadiness struct {
	db func(ctx context.Context) (*sql.DB, error)
	// timeout caps one ping. This is a deliberate exception to the rule of
	// client-level timeouts: frame.Checker.CheckHealth carries no caller
	// context, so the only bound on a probe against a hung database is the
	// one set here; without it every probe would pin a goroutine. 2s sits
	// inside the kubelet probe timeout so a slow database reads as not ready.
	timeout time.Duration
	// ttl is how long a ping result is reused.
	ttl time.Duration

	mu      sync.Mutex
	checked time.Time
	last    error
}

func newDBReadiness(db func(ctx context.Context) (*sql.DB, error)) *dbReadiness {
	return &dbReadiness{db: db, timeout: 2 * time.Second, ttl: 5 * time.Second}
}

// Name implements frame.NamedChecker.
func (c *dbReadiness) Name() string { return "database" }

// CheckHealth implements frame.Checker. Concurrent probes wait for the one
// ping in flight instead of each starting their own.
func (c *dbReadiness) CheckHealth() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.checked.IsZero() && time.Since(c.checked) < c.ttl {
		return c.last
	}
	// The probe scope is accepted by every tenancy mode and sees no tenant
	// data, as Frame's own pool ping uses.
	ctx, cancel := context.WithTimeout(tenancy.WithProbeScope(context.Background(), "api readiness"), c.timeout)
	defer cancel()
	c.last = c.ping(ctx)
	c.checked = time.Now()
	return c.last
}

func (c *dbReadiness) ping(ctx context.Context) error {
	db, err := c.db(ctx)
	if err != nil {
		return fmt.Errorf("database pool: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("database ping: %w", err)
	}
	return nil
}
