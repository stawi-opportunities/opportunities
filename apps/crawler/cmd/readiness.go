package main

import (
	"context"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"
)

// readinessPingTimeout bounds the readiness ping below the probe's own
// timeoutSeconds, so a hung connection reports not-ready instead of letting
// the kubelet time the probe out.
const readinessPingTimeout = 2 * time.Second

// dbReadiness is a Frame readiness checker: ready means the crawl database
// answers a ping. A failure is reported (not-ready) and logged, never
// swallowed.
type dbReadiness struct {
	ctx context.Context
	db  func(ctx context.Context, readOnly bool) *gorm.DB
}

// newDBReadiness builds the checker. ctx is the service context: it carries
// the logger and ends with the service.
func newDBReadiness(ctx context.Context, db func(ctx context.Context, readOnly bool) *gorm.DB) *dbReadiness {
	return &dbReadiness{ctx: ctx, db: db}
}

func (c *dbReadiness) Name() string { return "database" }

func (c *dbReadiness) CheckHealth() error {
	ctx, cancel := context.WithTimeout(c.ctx, readinessPingTimeout)
	defer cancel()
	if err := c.ping(ctx); err != nil {
		util.Log(ctx).WithError(err).Warn("crawler: readiness: database unreachable")
		return err
	}
	return nil
}

func (c *dbReadiness) ping(ctx context.Context) error {
	sqlDB, err := c.db(ctx, false).DB()
	if err != nil {
		return fmt.Errorf("database handle: %w", err)
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("database ping: %w", err)
	}
	return nil
}
