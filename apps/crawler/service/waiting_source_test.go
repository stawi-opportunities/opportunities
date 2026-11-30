package service

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

func TestWaitingCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"none", nil, ""},
		{"appname not approved", fmt.Errorf("recipe slice: %w", fmt.Errorf("%w: api page x returned status 403", recipe.ErrAuthorizationPending)), CodeAuthorizationPending},
		{"robots", fmt.Errorf("fetch: %w", robots.ErrDisallowed), CodeRobotsDisallowed},
		{"ordinary failure", errors.New("api page x returned status 500"), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := waitingCode(tc.err); got != tc.want {
				t.Fatalf("waitingCode = %q, want %q", got, tc.want)
			}
		})
	}
}

// A source waiting on its provider (ReliefWeb's 403 until the appname is
// approved) or closed by robots.txt keeps its health, failure count and
// tuning flag, stays active, and is rechecked in SourceWaitRecheck.
func TestPageCompletedWaitingSourceIsNotAFailure(t *testing.T) {
	for _, code := range []string{CodeAuthorizationPending, CodeRobotsDisallowed} {
		t.Run(code, func(t *testing.T) {
			repo := newFakeHealthRepo()
			repo.src = &domain.Source{Status: domain.SourceActive, ConsecutiveFailures: 4, CrawlIntervalSec: 43200, HealthScore: 0.9}
			h := NewPageCompletedHandler(repo)
			before := time.Now()

			runPageCompleted(t, h, eventsv1.CrawlPageCompletedV1{SourceID: "rw-ke", ErrorCode: code, HTTPStatus: 403})

			if len(repo.failure) != 0 || len(repo.success) != 0 {
				t.Fatalf("health bookkeeping ran: failure=%v success=%v", repo.failure, repo.success)
			}
			if _, set := repo.tuning["rw-ke"]; set {
				t.Fatal("needs_tuning touched")
			}
			if _, changed := repo.statuses["rw-ke"]; changed {
				t.Fatalf("status changed to %q (fifth failure would have degraded it)", repo.statuses["rw-ke"])
			}
			next, ok := repo.nextSeen["rw-ke"]
			if !ok {
				t.Fatal("recheck not scheduled")
			}
			if d := next.Sub(before); d < SourceWaitRecheck-time.Minute || d > SourceWaitRecheck+time.Minute {
				t.Fatalf("recheck in %s, want %s", d, SourceWaitRecheck)
			}
		})
	}
}
