package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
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
		{"api key not configured (USAJOBS)", fmt.Errorf("recipe slice: %w", fmt.Errorf("%w: %w", recipe.ErrAuthorizationPending, httpx.ErrCredentialMissing)), CodeAuthorizationPending},
		{"credential bound to another host is a failure", fmt.Errorf("recipe slice: %w", httpx.ErrCredentialRefused), ""},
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

// After about a week of unproductive crawls a waiting source is demoted to
// degraded (visible in health reporting); before that it is not.
func TestPageCompletedLongWaitEscalates(t *testing.T) {
	for _, tc := range []struct {
		runs int
		want bool
	}{{WaitEscalateRuns - 2, false}, {WaitEscalateRuns - 1, true}} {
		since := time.Now().Add(-48 * time.Hour)
		repo := newFakeHealthRepo()
		repo.src = &domain.Source{Status: domain.SourceActive, CrawlIntervalSec: 43200, HealthScore: 1,
			WaitingSince: &since, WaitingState: CodeAuthorizationPending, UnproductiveRuns: tc.runs}
		runPageCompleted(t, NewPageCompletedHandler(repo), eventsv1.CrawlPageCompletedV1{SourceID: "rw", ErrorCode: CodeAuthorizationPending})
		if got := repo.statuses["rw"] == domain.SourceDegraded; got != tc.want {
			t.Fatalf("after %d earlier runs: degraded=%v, want %v", tc.runs, got, tc.want)
		}
		if _, set := repo.tuning["rw"]; set {
			t.Fatal("needs_tuning touched")
		}
	}
}

// The waiting state always describes the latest crawl: a failure (or a
// tuning outcome) ends it, so a source briefly closed and then failing for
// another reason is not taken down as closed; and entering a state from
// any other restarts its clock, so the takedown grace always applies.
func TestPageCompletedWaitingStateFollowsTheLatestCrawl(t *testing.T) {
	since := time.Now().Add(-72 * time.Hour)
	cases := []struct {
		name      string
		ev        eventsv1.CrawlPageCompletedV1
		wantSince bool // still (or newly) waiting
		restarted bool // since moved to now
		wantState string
	}{
		{"failure ends the wait", eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: CodeRobotsUnreachable}, false, false, ""},
		{"tuning outcome ends the wait", eventsv1.CrawlPageCompletedV1{SourceID: "s", JobsFound: 10, JobsRejected: 9}, false, false, ""},
		{"same state keeps its clock", eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: CodeAuthorizationPending}, true, false, CodeAuthorizationPending},
		{"another state restarts the clock", eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: CodeRobotsDisallowed}, true, true, CodeRobotsDisallowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeHealthRepo()
			repo.src = &domain.Source{Status: domain.SourceActive, CrawlIntervalSec: 43200, HealthScore: 1,
				WaitingSince: &since, WaitingState: CodeAuthorizationPending, UnproductiveRuns: 5}
			before := time.Now()
			runPageCompleted(t, NewPageCompletedHandler(repo), tc.ev)
			w, touched := repo.waiting["s"]
			switch {
			case !tc.wantSince:
				if !touched || w != nil || repo.waitState["s"] != "" {
					t.Fatalf("waiting not cleared: %v %q", w, repo.waitState["s"])
				}
			case tc.restarted:
				if w == nil || w.Before(before) || repo.waitState["s"] != tc.wantState {
					t.Fatalf("waiting = %v %q, want restarted at now in %s", w, repo.waitState["s"], tc.wantState)
				}
			default:
				if touched {
					t.Fatalf("waiting rewritten: %v %q", w, repo.waitState["s"])
				}
			}
		})
	}
}

// A tuning outcome in the middle of a run does not move last_seen_at.
func TestPageCompletedTuningPathRespectsPassEnded(t *testing.T) {
	for _, ended := range []bool{false, true} {
		repo := newFakeHealthRepo()
		runPageCompleted(t, NewPageCompletedHandler(repo),
			eventsv1.CrawlPageCompletedV1{SourceID: "s", JobsFound: 10, JobsRejected: 9, PassEnded: ended})
		if _, moved := repo.lastSeen["s"]; moved != ended {
			t.Fatalf("pass_ended=%v: last_seen_at moved=%v", ended, moved)
		}
	}
}

// last_seen_at feeds the sitemap lastmod cutoff, so it only moves after a
// finished, untruncated pass that saw listings: not mid-run, not after a
// failure, and not after an empty pass.
func TestPageCompletedLastSeenOnlyAfterCoverage(t *testing.T) {
	cases := []struct {
		name string
		ev   eventsv1.CrawlPageCompletedV1
		want bool
	}{
		{"finished pass", eventsv1.CrawlPageCompletedV1{SourceID: "s", JobsFound: 5, JobsEmitted: 5, PassEnded: true}, true},
		{"slice in the middle of a run", eventsv1.CrawlPageCompletedV1{SourceID: "s", JobsFound: 5, JobsEmitted: 5}, false},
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

type failingBumpRepo struct{ *fakeSourceHealthRepo }

func (failingBumpRepo) BumpUnproductive(context.Context, string, string) (bool, error) {
	return false, errors.New("db down")
}

// The waiting bookkeeping is not lost on a database error: the event is
// not acknowledged, so it is redelivered.
func TestPageCompletedWaitingWriteFailureIsRetried(t *testing.T) {
	repo := failingBumpRepo{newFakeHealthRepo()}
	h := NewPageCompletedHandler(repo)
	env := eventsv1.NewEnvelope(eventsv1.TopicCrawlPageCompleted, eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: CodeRobotsDisallowed})
	raw, _ := json.Marshal(env)
	rm := json.RawMessage(raw)
	if err := h.Execute(context.Background(), &rm); err == nil {
		t.Fatal("a failed waiting write must fail the event")
	}
}

// flakySetWaitingRepo fails the first SetWaiting, as a database blip would.
type flakySetWaitingRepo struct {
	*fakeSourceHealthRepo
	failed bool
}

func (r *flakySetWaitingRepo) SetWaiting(ctx context.Context, id string, at *time.Time, state string) error {
	if !r.failed {
		r.failed = true
		return errors.New("db blip")
	}
	return r.fakeSourceHealthRepo.SetWaiting(ctx, id, at, state)
}

// A waiting event redelivered after a later write failed counts its crawl
// once: the bump is keyed by the event, so retries (up to the consumer's
// max_deliver) do not hasten the degrade escalation.
func TestPageCompletedRedeliveryCountsTheCrawlOnce(t *testing.T) {
	repo := &flakySetWaitingRepo{fakeSourceHealthRepo: newFakeHealthRepo()}
	h := NewPageCompletedHandler(repo)
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlPageCompleted,
		eventsv1.CrawlPageCompletedV1{SourceID: "s", RequestID: "req-1", ErrorCode: CodeRobotsDisallowed}))
	if err != nil {
		t.Fatal(err)
	}
	rm := json.RawMessage(raw)
	if err := h.Execute(context.Background(), &rm); err == nil {
		t.Fatal("the failed SetWaiting must fail the event so it is redelivered")
	}
	if err := h.Execute(context.Background(), &rm); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if got := repo.unproductive["s"]; got != 1 {
		t.Fatalf("unproductive runs = %d after one crawl delivered twice, want 1", got)
	}
	if repo.waitState["s"] != CodeRobotsDisallowed {
		t.Fatalf("waiting state = %q", repo.waitState["s"])
	}

	// A different crawl's event counts again.
	runPageCompleted(t, h, eventsv1.CrawlPageCompletedV1{SourceID: "s", RequestID: "req-2", ErrorCode: CodeRobotsDisallowed})
	if got := repo.unproductive["s"]; got != 2 {
		t.Fatalf("unproductive runs = %d after a second crawl, want 2", got)
	}
}

// A rate-limited slice changes nothing about the source: no health decay,
// failure, unproductive count or waiting state.
func TestPageCompletedRateLimitedChangesNothing(t *testing.T) {
	repo := newFakeHealthRepo()
	runPageCompleted(t, NewPageCompletedHandler(repo), eventsv1.CrawlPageCompletedV1{SourceID: "s", ErrorCode: CodeRateLimited})
	if len(repo.failure) != 0 || len(repo.unproductive) != 0 || len(repo.waitState) != 0 || len(repo.nextSeen) != 0 {
		t.Fatalf("rate-limited slice touched the source: failure=%v unproductive=%v wait=%v next=%v",
			repo.failure, repo.unproductive, repo.waitState, repo.nextSeen)
	}
}
