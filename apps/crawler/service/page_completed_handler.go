package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// SourceHealthRepo is the slice of SourceRepository used to reconcile
// a crawl's outcome back onto the Postgres sources row. Narrow so
// tests can fake it without ceremony.
type SourceHealthRepo interface {
	GetByID(ctx context.Context, id string) (*domain.Source, error)
	RecordSuccess(ctx context.Context, id string, newHealth float64) error
	// RecordFailure counts a failed run once (runKey), pausing the source
	// when pause is set; counted is false for a run already counted.
	RecordFailure(ctx context.Context, id, runKey string, newHealth float64, consecutive int, pause bool) (counted bool, err error)
	// FailureShare counts the other sources with a crawl outcome since
	// since, and how many of them are failing.
	FailureShare(ctx context.Context, since time.Time, excludeID string) (failing, crawled int64, err error)
	FlagNeedsTuning(ctx context.Context, id string, flag bool) error
	UpdateNextCrawl(ctx context.Context, id string, next, verified time.Time, health float64) error
	// ScheduleNextCrawl sets next_crawl_at without moving last_seen_at.
	ScheduleNextCrawl(ctx context.Context, id string, next time.Time, health float64) error
	// SetWaiting records when, and in which state, the source started
	// waiting (RecordSuccess clears it).
	SetWaiting(ctx context.Context, id string, since *time.Time, state string) error
	// BumpUnproductive counts a crawl that was not a success, once per
	// event: bumped is false when eventID was already counted (a
	// redelivery).
	BumpUnproductive(ctx context.Context, id, eventID string) (bumped bool, err error)
	// TransitionStatus is compare-and-set: it only moves a source whose
	// current status is in from, so it never overwrites an operator stop.
	TransitionStatus(ctx context.Context, id string, from []domain.SourceStatus, to domain.SourceStatus) (bool, error)
}

// Defaults of the failure breaker's mass-failure valve
// (PageCompletedHandler.MassFailure*).
const (
	DefaultMassFailurePercent    = 30
	DefaultMassFailureWindow     = time.Hour
	DefaultMassFailureMinSources = 10
)

// WaitEscalateRuns is how many consecutive unproductive crawls (waiting or
// failed) a waiting source may have before it is demoted to degraded, so a
// wait that is not resolving shows in health reporting: about a week at
// SourceWaitRecheck.
const WaitEscalateRuns = 28

// PageCompletedHandler consumes crawl.page.completed.v1 and updates
// the sources row's health_score / consecutive_failures / needs_tuning
// / next_crawl_at fields. This is split out so the crawl
// hot path is pure emit + the reconciliation runs on its own consumer
// group (its slowness never back-pressures fetches).
type PageCompletedHandler struct {
	repo SourceHealthRepo

	// EmitRegenerate, when non-nil, is invoked to trigger a recipe
	// regeneration for drift recovery. Only called for recipe-driven
	// sources (ExtractionRecipe set). nil disables the drift trigger
	// entirely (e.g. when RECIPE_ENABLED is off).
	EmitRegenerate func(ctx context.Context, sourceID, reason string)

	// RegenRejectRate / RegenMinPages gate the regenerate trigger
	// independently of the (hardcoded 0.8) needs_tuning flag. A
	// regenerate is emitted only when JobsFound >= RegenMinPages and
	// rejectRate >= RegenRejectRate. Zero RegenRejectRate disables it.
	RegenRejectRate float64
	RegenMinPages   int

	// The mass-failure valve: when more than MassFailurePercent of the
	// sources with a crawl outcome in the last MassFailureWindow are failing
	// (and at least MassFailureMinSources had one), the problem is most
	// likely ours, not theirs. The breaker then counts the failure but pauses
	// nobody. Zero MassFailurePercent disables the valve.
	MassFailurePercent    float64
	MassFailureWindow     time.Duration
	MassFailureMinSources int
}

// NewPageCompletedHandler wires the handler.
func NewPageCompletedHandler(repo SourceHealthRepo) *PageCompletedHandler {
	return &PageCompletedHandler{
		repo:                  repo,
		MassFailurePercent:    DefaultMassFailurePercent,
		MassFailureWindow:     DefaultMassFailureWindow,
		MassFailureMinSources: DefaultMassFailureMinSources,
	}
}

// Name implements frame.EventI.
func (h *PageCompletedHandler) Name() string { return eventsv1.TopicCrawlPageCompleted }

// PayloadType returns a raw message — typed decode happens inside Execute.
func (h *PageCompletedHandler) PayloadType() any {
	var raw json.RawMessage
	return &raw
}

// Validate ensures the payload is non-empty.
func (h *PageCompletedHandler) Validate(_ context.Context, payload any) error {
	raw, ok := payload.(*json.RawMessage)
	if !ok || raw == nil || len(*raw) == 0 {
		return errors.New("page-completed: empty payload")
	}
	return nil
}

// unproductiveKey identifies the crawl an event reports, for counting it
// once: the envelope's event id, else the request id.
func unproductiveKey(env eventsv1.Envelope[eventsv1.CrawlPageCompletedV1]) string {
	if env.EventID != "" {
		return env.EventID
	}
	return env.Payload.RequestID
}

// failureKey identifies the failed crawl an event reports, for counting it
// once against the source: its run (every re-drive of a run reports the
// same one), else the event.
func failureKey(env eventsv1.Envelope[eventsv1.CrawlPageCompletedV1]) string {
	if env.Payload.RunID != "" {
		return env.Payload.RunID
	}
	return unproductiveKey(env)
}

// massFailure reports whether, counting this failure, more than
// MassFailurePercent of the sources with a crawl outcome in the last
// MassFailureWindow are failing.
func (h *PageCompletedHandler) massFailure(ctx context.Context, sourceID string, now time.Time) (mass bool, failing, crawled int64, err error) {
	if h.MassFailurePercent <= 0 || h.MassFailureWindow <= 0 {
		return false, 0, 0, nil
	}
	failing, crawled, err = h.repo.FailureShare(ctx, now.Add(-h.MassFailureWindow), sourceID)
	if err != nil {
		return false, 0, 0, err
	}
	failing, crawled = failing+1, crawled+1
	if crawled < int64(h.MassFailureMinSources) {
		return false, failing, crawled, nil
	}
	return float64(failing)*100 > h.MassFailurePercent*float64(crawled), failing, crawled, nil
}

// Execute applies success/failure bookkeeping and stamps next_crawl_at.
func (h *PageCompletedHandler) Execute(ctx context.Context, payload any) error {
	raw, ok := payload.(*json.RawMessage)
	if !ok || raw == nil {
		return errors.New("page-completed: wrong payload type")
	}
	var env eventsv1.Envelope[eventsv1.CrawlPageCompletedV1]
	if err := json.Unmarshal(*raw, &env); err != nil {
		return fmt.Errorf("page-completed: decode: %w", err)
	}
	p := env.Payload

	log := util.Log(ctx).WithField("source_id", p.SourceID).WithField("request_id", p.RequestID)

	src, err := h.repo.GetByID(ctx, p.SourceID)
	if err != nil {
		return fmt.Errorf("page-completed: GetByID: %w", err)
	}
	if src == nil {
		log.Warn("page-completed: source vanished; dropping")
		return nil
	}

	now := time.Now().UTC()
	// Align with Trustage MinCrawlInterval (12h) so next_crawl_at does not
	// mark sources due hours before the schedule can fire.
	intervalSec := src.CrawlIntervalSec
	const minIntervalSec = 12 * 3600
	if intervalSec < minIntervalSec {
		intervalSec = minIntervalSec
	}
	next := now.Add(time.Duration(intervalSec) * time.Second)

	rejectRate := 0.0
	if p.JobsFound > 0 {
		rejectRate = float64(p.JobsRejected) / float64(p.JobsFound)
	}

	// source_not_eligible is the crawler refusing a source that is not
	// crawlable (stopped, paused, pending...), not a failure of the source:
	// recording it would decay health and could demote/overwrite status.
	// A rate-limited slice (HTTP 429) is the host asking the crawler to
	// slow down: the run backs off and resumes; nothing about the source's
	// health, failures or waiting state changes.
	// A slice that failed on the crawler's own network (infra_unavailable)
	// is treated the same way: the problem is ours, not the source's.
	if p.ErrorCode == CodeRateLimited || p.ErrorCode == CodeInfraUnavailable {
		// Surfaced in source health reporting (the health-event metric),
		// without touching the source's score.
		telemetry.RecordSourceHealthEvent(p.ErrorCode)
		log.WithField("error_code", p.ErrorCode).Debug("page-completed: back-off slice; no health bookkeeping")
		return nil
	}
	if p.ErrorCode == "source_not_eligible" {
		log.WithField("status", src.Status).Debug("page-completed: source not eligible; no health bookkeeping")
		return nil
	}

	// Any crawl that is not a success counts toward escalation; a success
	// resets the count (RecordSuccess).
	// The count is keyed by the event, so a redelivery (any later write
	// failing returns an error and the queue redelivers, up to the
	// consumer's max_deliver) does not count the same crawl again.
	unproductive := src.UnproductiveRuns
	if p.ErrorCode != "" {
		// The waiting bookkeeping drives escalation and parking: a failed
		// write is retried (the event is not acknowledged), not dropped.
		bumped, err := h.repo.BumpUnproductive(ctx, src.ID, unproductiveKey(env))
		if err != nil {
			return fmt.Errorf("page-completed: bump unproductive runs: %w", err)
		}
		if bumped {
			unproductive++
		}
	}
	// The waiting state always describes the latest crawl: any other
	// outcome (failure, tuning, success) ends it. The takedown of closed
	// sources (jobqueue.ExpireStale) relies on this: a source briefly
	// closed and then failing for another reason is not "closed" any more.
	if !isWaitingCode(p.ErrorCode) && (src.WaitingState != "" || src.WaitingSince != nil) {
		if err := h.repo.SetWaiting(ctx, src.ID, nil, ""); err != nil {
			return fmt.Errorf("page-completed: clear waiting state: %w", err)
		}
	}

	switch {
	case isWaitingCode(p.ErrorCode):
		// Waiting on the provider or on the opt-out list: not a
		// fault of the source or its recipe. Health, failure count and
		// needs_tuning stay as they are, last_seen_at does not move (the
		// run observed nothing), and the source is looked at again in
		// SourceWaitRecheck. After WaitEscalateRuns unproductive crawls the
		// source is demoted to degraded so it shows in health reporting.
		telemetry.RecordSourceHealthEvent(p.ErrorCode)
		// Entering a state (from any other, waiting or not) starts its
		// clock, so a takedown-capable state always gets its full grace
		// period (an appname pending that turns into an opt-out starts
		// afresh).
		if src.WaitingSince == nil || src.WaitingState != p.ErrorCode {
			if err := h.repo.SetWaiting(ctx, src.ID, &now, p.ErrorCode); err != nil {
				return fmt.Errorf("page-completed: record waiting state: %w", err)
			}
		}
		if unproductive >= WaitEscalateRuns && src.Status == domain.SourceActive {
			moved, err := h.repo.TransitionStatus(ctx, src.ID,
				[]domain.SourceStatus{domain.SourceActive}, domain.SourceDegraded)
			if err != nil {
				log.WithError(err).Warn("page-completed: degrade transition failed (waiting source)")
			} else if moved {
				telemetry.RecordSourceHealthEvent("waiting_escalated")
				log.WithField("state", p.ErrorCode).WithField("unproductive_runs", unproductive).
					Info("page-completed: source waiting for a long time; demoted to degraded")
			}
		}
		if err := h.repo.ScheduleNextCrawl(ctx, src.ID, now.Add(SourceWaitRecheck), src.HealthScore); err != nil {
			log.WithError(err).Warn("page-completed: ScheduleNextCrawl failed (waiting source)")
		}
		return nil

	case p.ErrorCode != "":
		// A failed run: circuit-breaker style decay, counted once per run.
		// The watchdog re-drives a failing run up to its stuck ceiling and
		// every slice reports the failure; only the first counts.
		key := failureKey(env)
		if key != "" && key == src.FailureRun {
			telemetry.RecordSourceHealthEvent("failure_same_run")
			log.WithField("run_id", p.RunID).Debug("page-completed: failure of a run already counted")
			return nil
		}
		newHealth := src.HealthScore - 0.2
		if newHealth < 0 {
			newHealth = 0
		}
		consecutive := src.ConsecutiveFailures + 1
		// The breaker pauses a crawling source at AutoPauseFailures, unless
		// so many sources are failing at once that the fault is most likely
		// ours (an outage the crawler did not recognise as one).
		pause, suppressed := false, false
		var failing, crawled int64
		if consecutive >= repository.AutoPauseFailures &&
			(src.Status == domain.SourceActive || src.Status == domain.SourceDegraded) {
			mass, f, c, err := h.massFailure(ctx, src.ID, now)
			if err != nil {
				return fmt.Errorf("page-completed: mass-failure check: %w", err)
			}
			pause, suppressed, failing, crawled = !mass, mass, f, c
		}
		counted, err := h.repo.RecordFailure(ctx, src.ID, key, newHealth, consecutive, pause)
		if err != nil {
			return fmt.Errorf("page-completed: record failure: %w", err)
		}
		if !counted {
			telemetry.RecordSourceHealthEvent("failure_same_run")
			log.WithField("run_id", p.RunID).Debug("page-completed: failure of a run already counted")
			return nil
		}
		telemetry.RecordSourceHealthEvent("failure")
		switch {
		case pause:
			telemetry.RecordSourceHealthEvent("paused")
			log.WithField("consecutive_failures", consecutive).WithField("error_message", p.ErrorMessage).
				Error("page-completed: source paused by the failure breaker after persistent failures")
		case suppressed:
			telemetry.RecordSourceHealthEvent("pause_suppressed_mass_failure")
			log.WithField("consecutive_failures", consecutive).
				WithField("failing_sources", failing).WithField("crawled_sources", crawled).
				WithField("threshold_percent", h.MassFailurePercent).WithField("window", h.MassFailureWindow.String()).
				Error("page-completed: mass crawl failure; the failure breaker pauses no source (the fault is likely ours)")
		}
		// No exponential backoff on failure: health decay is the gating
		// signal. A failed run observed nothing reliable: last_seen_at stays.
		if err := h.repo.ScheduleNextCrawl(ctx, src.ID, next, newHealth); err != nil {
			log.WithError(err).Warn("page-completed: ScheduleNextCrawl failed (err path)")
		}

	case rejectRate > 0.8 && p.JobsFound > 0:
		// High reject rate — flag for review but keep crawling.
		telemetry.RecordSourceHealthEvent("needs_tuning")
		if err := h.repo.FlagNeedsTuning(ctx, src.ID, true); err != nil {
			log.WithError(err).Warn("page-completed: FlagNeedsTuning failed")
		}
		// The pass_ended invariant holds here too: only a finished pass
		// moves last_seen_at.
		if p.PassEnded {
			if err := h.repo.UpdateNextCrawl(ctx, src.ID, next, now, src.HealthScore); err != nil {
				log.WithError(err).Warn("page-completed: UpdateNextCrawl failed (tuning path)")
			}
		} else if err := h.repo.ScheduleNextCrawl(ctx, src.ID, next, src.HealthScore); err != nil {
			log.WithError(err).Warn("page-completed: ScheduleNextCrawl failed (tuning path)")
		}

	default:
		newHealth := src.HealthScore + 0.1
		if newHealth > 1.0 {
			newHealth = 1.0
		}
		if err := h.repo.RecordSuccess(ctx, src.ID, newHealth); err != nil {
			log.WithError(err).Warn("page-completed: RecordSuccess failed")
		}
		if src.NeedsTuning && rejectRate < 0.5 {
			if err := h.repo.FlagNeedsTuning(ctx, src.ID, false); err != nil {
				log.WithError(err).Warn("page-completed: FlagNeedsTuning(clear) failed")
			}
		}
		// Auto-recover an auto-demoted source once health is back.
		if src.Status == domain.SourceDegraded && newHealth >= 0.8 {
			telemetry.RecordSourceHealthEvent("recovered")
			log.Info("page-completed: degraded source recovered; promoting to active")
			if _, err := h.repo.TransitionStatus(ctx, src.ID,
				[]domain.SourceStatus{domain.SourceDegraded}, domain.SourceActive); err != nil {
				log.WithError(err).Warn("page-completed: recover transition failed")
			}
		}
		// Only a finished, untruncated pass moves last_seen_at (the next
		// incremental crawl's lastmod cutoff): a slice in the middle of a
		// run, a truncated pass or one that saw nothing must not make the
		// next crawl skip what it never read.
		if p.PassEnded && p.JobsFound > 0 {
			if err := h.repo.UpdateNextCrawl(ctx, src.ID, next, now, newHealth); err != nil {
				log.WithError(err).Warn("page-completed: UpdateNextCrawl failed (success path)")
			}
		} else if err := h.repo.ScheduleNextCrawl(ctx, src.ID, next, newHealth); err != nil {
			log.WithError(err).Warn("page-completed: ScheduleNextCrawl failed (empty pass)")
		}
	}

	// Drift recovery: independently of the needs_tuning flag (fixed 0.8),
	// emit a recipe regeneration once the configurable reject-rate drift
	// thresholds are crossed for a recipe-driven source. No-op when the
	// trigger is unwired or RegenRejectRate is zero (disabled).
	if h.EmitRegenerate != nil && h.RegenRejectRate > 0 && p.JobsFound >= h.RegenMinPages &&
		rejectRate >= h.RegenRejectRate && src.ExtractionRecipe != "" && src.ExtractionRecipe != "{}" {
		h.EmitRegenerate(ctx, src.ID, fmt.Sprintf("reject_rate=%.2f", rejectRate))
	}

	return nil
}
