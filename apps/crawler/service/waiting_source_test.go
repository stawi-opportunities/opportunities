package service

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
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
		{"terms", fmt.Errorf("fetch: %w", crawlpolicy.ErrTermsForbidden), CodeTermsForbidden},
		{"robots unreachable is a failure, not a wait", fmt.Errorf("fetch: %w", robots.ErrUnreachable), ""},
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
	for _, code := range []string{CodeAuthorizationPending, CodeRobotsDisallowed, CodeTermsForbidden} {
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
			if _, moved := repo.lastSeen["rw-ke"]; moved {
				t.Fatal("last_seen_at moved on a waiting run")
			}
			if repo.waiting["rw-ke"] == nil {
				t.Fatal("waiting_since not recorded")
			}
		})
	}
}

// A wait longer than a week demotes the source to degraded (visible in
// health reporting); a shorter one does not.
func TestPageCompletedLongWaitEscalates(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		want bool
	}{{6 * 24 * time.Hour, false}, {WaitEscalateAfter + time.Hour, true}} {
		since := time.Now().Add(-tc.age)
		repo := newFakeHealthRepo()
		repo.src = &domain.Source{Status: domain.SourceActive, CrawlIntervalSec: 43200, HealthScore: 1, WaitingSince: &since}
		h := NewPageCompletedHandler(repo)
		runPageCompleted(t, h, eventsv1.CrawlPageCompletedV1{SourceID: "rw", ErrorCode: CodeAuthorizationPending})
		got := repo.statuses["rw"] == domain.SourceDegraded
		if got != tc.want {
			t.Fatalf("waiting %s: degraded=%v, want %v", tc.age, got, tc.want)
		}
		if _, set := repo.tuning["rw"]; set {
			t.Fatal("needs_tuning touched")
		}
	}
}

// A completion that is not a wait clears waiting_since.
func TestPageCompletedClearsWaitingOnRecovery(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	repo := newFakeHealthRepo()
	repo.src = &domain.Source{Status: domain.SourceActive, CrawlIntervalSec: 43200, HealthScore: 1, WaitingSince: &since}
	runPageCompleted(t, NewPageCompletedHandler(repo), eventsv1.CrawlPageCompletedV1{SourceID: "rw", JobsFound: 3, JobsEmitted: 3})
	if w, ok := repo.waiting["rw"]; !ok || w != nil {
		t.Fatalf("waiting_since not cleared: %v %v", ok, w)
	}
}

// last_seen_at feeds the sitemap lastmod cutoff, so it only moves after a
// run that saw listings: not after a failure, and not after an empty pass.
func TestPageCompletedLastSeenOnlyAfterCoverage(t *testing.T) {
	cases := []struct {
		name string
		ev   eventsv1.CrawlPageCompletedV1
		want bool
	}{
		{"listings seen", eventsv1.CrawlPageCompletedV1{SourceID: "s", JobsFound: 5, JobsEmitted: 5}, true},
		{"empty pass", eventsv1.CrawlPageCompletedV1{SourceID: "s"}, false},
		{"failure", eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: "iterator_failed"}, false},
		{"robots unreachable", eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: CodeRobotsUnreachable}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeHealthRepo()
			runPageCompleted(t, NewPageCompletedHandler(repo), tc.ev)
			if _, moved := repo.lastSeen["s"]; moved != tc.want {
				t.Fatalf("last_seen_at moved=%v, want %v", moved, tc.want)
			}
			if _, scheduled := repo.nextSeen["s"]; !scheduled {
				t.Fatal("next crawl not scheduled")
			}
		})
	}
}

// robots_unreachable takes the normal failure path: health decays.
func TestPageCompletedRobotsUnreachableIsAFailure(t *testing.T) {
	repo := newFakeHealthRepo()
	runPageCompleted(t, NewPageCompletedHandler(repo), eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: CodeRobotsUnreachable})
	if len(repo.failure) != 1 {
		t.Fatalf("failure not recorded: %v", repo.failure)
	}
}
