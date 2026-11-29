// Package background runs every long-running loop of a service as its one
// Frame background consumer.
//
// Frame keeps a single background consumer per service:
// frame.WithBackgroundConsumer stores the function in one field, so a second
// call replaces the first and the earlier loop never starts (frame v2.1.7
// options_worker.go and v3 main are the same). Services therefore register
// all their loops through Option, exactly once, and never call
// frame.WithBackgroundConsumer directly; a repository test enforces that.
package background

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"
	"golang.org/x/sync/errgroup"
)

// Loop is one long-running loop. Run blocks until ctx is cancelled and
// returns nil then; a non-nil error stops the service.
type Loop struct {
	Name string
	Run  func(ctx context.Context) error
}

// Consumer returns a function that runs every loop concurrently and returns
// once all of them have returned.
//
// A loop that fails (or panics) cancels the others, and the first failure is returned
// (prefixed with the loop name) so Frame stops the service. A loop that
// returns nil before ctx is cancelled has simply finished; the others keep
// running, matching Frame's rule that a nil background exit is not a service
// exit.
func Consumer(loops ...Loop) func(context.Context) error {
	loops = runnable(loops)
	return func(ctx context.Context) error {
		g, gctx := errgroup.WithContext(ctx)
		for _, l := range loops {
			g.Go(func() error {
				err := runLoop(gctx, l)
				switch {
				case err == nil:
					if gctx.Err() == nil {
						util.Log(ctx).WithField("loop", l.Name).Info("background: loop finished")
					}
					return nil
				case errors.Is(err, context.Canceled) && ctx.Err() != nil:
					return nil
				default:
					return fmt.Errorf("background loop %s: %w", l.Name, err)
				}
			})
		}
		return g.Wait()
	}
}

// runLoop runs one loop and turns a panic into an error, so a crashing loop
// stops the service through Frame instead of killing the process.
func runLoop(ctx context.Context, l Loop) (err error) {
	defer func() {
		if r := recover(); r != nil {
			util.Log(ctx).WithField("loop", l.Name).WithField("stack", string(debug.Stack())).
				Error("background: loop panicked")
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return l.Run(ctx)
}

// Option registers loops as the service's background consumer. With no
// runnable loop it registers nothing. Call it once per service with every
// loop: like frame.WithBackgroundConsumer, a later call replaces an earlier
// one.
func Option(loops ...Loop) frame.Option {
	loops = runnable(loops)
	if len(loops) == 0 {
		return func(context.Context, *frame.Service) {}
	}
	return frame.WithBackgroundConsumer(Consumer(loops...))
}

// Names lists the runnable loops, for startup logs and tests.
func Names(loops ...Loop) []string {
	loops = runnable(loops)
	out := make([]string, 0, len(loops))
	for _, l := range loops {
		out = append(out, l.Name)
	}
	return out
}

func runnable(loops []Loop) []Loop {
	out := make([]Loop, 0, len(loops))
	for _, l := range loops {
		if l.Run != nil {
			out = append(out, l)
		}
	}
	return out
}
