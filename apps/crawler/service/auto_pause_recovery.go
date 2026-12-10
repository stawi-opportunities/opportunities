package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
)

// AutoPauseRecoveryActor is the audit actor of the automatic recovery of
// sources the crawler paused on its own. Its audit rows also mark a source
// as handled: the recovery never resumes the same source twice, so running
// the setup Job again does nothing.
const AutoPauseRecoveryActor = "system:auto-pause-recovery"

// Pause causes the recovery takes back. Every one is a failure of the
// crawler or the cluster, not of the source.
const (
	// CauseRobotsUnreachable: the failure breaker paused the source after
	// its robots.txt could not be read. robots.txt no longer gates crawling
	// (v8.3.25), so the cause cannot recur.
	CauseRobotsUnreachable = "robots_unreachable"
	// CauseConnectorNotRegistered: the crawler paused a source whose engine
	// was missing from the build (the pdf_adverts engine without tzdata,
	// fixed in v8.3.26) and the engine is registered now.
	CauseConnectorNotRegistered = "connector_not_registered"
	// CauseDNSResolverFailure: the failure breaker paused the source while
	// the cluster's DNS resolver answered SERVFAIL ("server misbehaving"),
	// the cluster outage that also made robots.txt unreachable.
	CauseDNSResolverFailure = "dns_resolver_failure"
)

// Reasons a paused source is left paused.
const (
	SkipAlreadyRecovered = "already_recovered"
	SkipSeededPaused     = "seeded_paused_for_review"
	SkipSeedRetired      = "seed_retired"
	SkipOperatorPaused   = "operator_paused"
	SkipOptedOut         = "opted_out"
	SkipOtherCause       = "other_cause"
	// SkipChanged: the source changed between listing and resuming (an
	// operator acted meanwhile).
	SkipChanged = "changed_since_listed"
)

// resolverFailure matches Go's error for a DNS lookup the resolver answered
// with SERVFAIL.
var resolverFailure = regexp.MustCompile(`lookup \S+ on \S+: server misbehaving`)

// AutoPauseRecovery resumes, once and audited, the sources the crawler
// paused on its own for a cause that is gone. It runs in the crawler's setup
// Job. A source is resumed only when all of these hold:
//
//   - the crawler paused it: it is paused, nobody stopped it, it is not a
//     discovery waiting for review, it is not seeded paused for review
//     (seeds with status "paused", such as seeds/policy/), and the latest
//     operator change in the audit log did not leave it paused;
//   - the cause is one of the Cause* above;
//   - its site is not on the crawl opt-out list.
//
// Each resume makes the operator resume's change (status active, failure
// count reset, waiting state cleared) and writes an admin_audit_log row in
// the same transaction. Resumed sources are due one Spacing apart, sources
// of one host as far apart as possible, so the overdue sweep and the
// per-host rate limiters take them in gradually. Their Trustage schedules
// are created by the schedule reconcile (every 10 minutes).
type AutoPauseRecovery struct {
	// DB is the crawl database.
	DB func(ctx context.Context, readOnly bool) *gorm.DB
	// PausedSeeds are the seed entries seeded paused for review.
	PausedSeeds map[seeds.SeedKey]string
	// Dropped are the boards a dropped seed retirement gave up for good
	// (seeds.DroppedBoards): never resumed, whatever paused them.
	Dropped seeds.Dropped
	// EngineRegistered reports whether the crawler has an engine for a
	// source type.
	EngineRegistered func(domain.SourceType) bool
	// Spacing separates the resumed sources' next crawls.
	Spacing time.Duration
	// Now is the clock (tests); nil is time.Now.
	Now func() time.Time
}

// AutoPauseRecoveryReport counts what one recovery did.
type AutoPauseRecoveryReport struct {
	// Candidates is the number of paused sources nobody stopped.
	Candidates int
	// Resumed counts resumed sources by cause.
	Resumed map[string]int
	// Skipped counts the sources left paused by reason.
	Skipped map[string]int
}

// Total is the number of sources resumed.
func (r AutoPauseRecoveryReport) Total() int {
	n := 0
	for _, v := range r.Resumed {
		n += v
	}
	return n
}

type recoveryCandidate struct {
	src   *domain.Source
	cause string
}

// Run resumes the eligible sources.
func (a *AutoPauseRecovery) Run(ctx context.Context) (AutoPauseRecoveryReport, error) {
	rep := AutoPauseRecoveryReport{Resumed: map[string]int{}, Skipped: map[string]int{}}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	db := repository.TxAware(a.DB)
	sources := repository.NewSourceRepository(db)
	crawls := repository.NewCrawlRepository(db)
	audit := adminaudit.NewRepository(db)
	retirements := repository.NewSeedRetirementRepository(db)

	optOuts, err := loadOptOuts(ctx, db)
	if err != nil {
		return rep, err
	}
	paused, err := sources.ListAutoPauseCandidates(ctx)
	if err != nil {
		return rep, err
	}
	rep.Candidates = len(paused)

	var eligible []recoveryCandidate
	for _, src := range paused {
		reason, cause, err := a.classify(ctx, src, crawls, audit, retirements, optOuts)
		if err != nil {
			return rep, err
		}
		if reason != "" {
			rep.Skipped[reason]++
			continue
		}
		eligible = append(eligible, recoveryCandidate{src: src, cause: cause})
	}

	start := now().UTC()
	for i, c := range interleaveByHost(eligible) {
		next := start.Add(time.Duration(i) * a.Spacing)
		ok, err := a.resume(ctx, db, sources, c, next)
		if err != nil {
			return rep, err
		}
		if !ok {
			rep.Skipped[SkipChanged]++
			continue
		}
		rep.Resumed[c.cause]++
		util.Log(ctx).WithField("source_id", c.src.ID).WithField("base_url", c.src.BaseURL).
			WithField("cause", c.cause).WithField("next_crawl_at", next).
			Info("auto-pause recovery: source resumed")
	}
	return rep, nil
}

// classify returns why src stays paused (skip reason), or its pause cause.
func (a *AutoPauseRecovery) classify(
	ctx context.Context, src *domain.Source,
	crawls *repository.CrawlRepository, audit *adminaudit.Repository,
	retirements *repository.SeedRetirementRepository, optOuts crawlpolicy.OptOutList,
) (skip, cause string, err error) {
	done, err := audit.List(ctx, adminaudit.Filter{
		ActorID: AutoPauseRecoveryActor, ResourceType: "source", ResourceID: src.ID, Limit: 1,
	})
	if err != nil {
		return "", "", err
	}
	if len(done) > 0 {
		return SkipAlreadyRecovered, "", nil
	}
	if _, ok := a.PausedSeeds[seeds.SeedKey{Type: src.Type, BaseURL: src.BaseURL}]; ok {
		return SkipSeededPaused, "", nil
	}
	// A dropped retirement gave the board up: a retirement that found it
	// already paused records it without pausing it, so PausedBy below
	// does not know it.
	if _, ok := a.Dropped.Match(src.Type, src.BaseURL); ok {
		return SkipSeedRetired, "", nil
	}
	// A seed retirement paused it (the marker in last_stopped_by is cleared
	// by any later status bookkeeping, the record is not).
	retired, err := retirements.PausedBy(ctx, src.Type, src.BaseURL)
	if err != nil {
		return "", "", err
	}
	if retired {
		return SkipSeedRetired, "", nil
	}
	held, err := operatorHeld(ctx, audit, src.ID)
	if err != nil {
		return "", "", err
	}
	if held {
		return SkipOperatorPaused, "", nil
	}
	if _, ok := optOuts.Match(src.BaseURL); ok {
		return SkipOptedOut, "", nil
	}
	cause, err = a.pauseCause(ctx, src, crawls)
	if err != nil {
		return "", "", err
	}
	if cause == "" {
		return SkipOtherCause, "", nil
	}
	return "", cause, nil
}

// pauseCause names a recoverable cause of src's pause, or "".
func (a *AutoPauseRecovery) pauseCause(ctx context.Context, src *domain.Source, crawls *repository.CrawlRepository) (string, error) {
	if src.ConsecutiveFailures >= repository.AutoPauseFailures {
		// Paused by the failure breaker: the failure that tripped it is the
		// latest one the breaker counts (rate-limited and infra_unavailable
		// slices are not).
		last, err := crawls.LastCountedFailure(ctx, src.ID, []string{CodeRateLimited, CodeInfraUnavailable})
		if err != nil {
			return "", err
		}
		switch {
		case last == nil:
			return "", nil
		case last.ErrorCode == CauseRobotsUnreachable:
			return CauseRobotsUnreachable, nil
		case last.ErrorCode == "iterator_failed" && resolverFailure.MatchString(last.ErrorMessage):
			return CauseDNSResolverFailure, nil
		}
		return "", nil
	}
	// A missing engine pauses the source on its first crawl request, before
	// any crawl run or job is opened, and that request counts one failure.
	// Types that need a recipe stop earlier (recipe_required), never here.
	if src.ConsecutiveFailures < 1 || domain.RequiresRecipe(src.Type) ||
		a.EngineRegistered == nil || !a.EngineRegistered(src.Type) {
		return "", nil
	}
	seen, err := crawls.HasCrawlHistory(ctx, src.ID)
	if err != nil {
		return "", err
	}
	if seen {
		return "", nil
	}
	return CauseConnectorNotRegistered, nil
}

// operatorHeld reports whether the latest operator change of source id in
// the audit log left it paused.
func operatorHeld(ctx context.Context, audit *adminaudit.Repository, id string) (bool, error) {
	entries, err := audit.List(ctx, adminaudit.Filter{ResourceType: "source", ResourceID: id, Limit: 200})
	if err != nil {
		return false, err
	}
	for _, e := range entries { // newest first
		// An intent row carries a planned change, not one that happened.
		if e.ActorID == AutoPauseRecoveryActor || e.Phase == adminaudit.PhaseIntent || len(e.After) == 0 {
			continue
		}
		var after adminaudit.SourceView
		if err := json.Unmarshal(e.After, &after); err != nil || after.Status == "" {
			continue
		}
		return after.Status == domain.SourcePaused, nil
	}
	return false, nil
}

// resume resumes one source and records the audit row in one transaction.
func (a *AutoPauseRecovery) resume(
	ctx context.Context, db func(context.Context, bool) *gorm.DB,
	sources *repository.SourceRepository, c recoveryCandidate, next time.Time,
) (bool, error) {
	resumed := false
	err := db(ctx, false).Transaction(func(tx *gorm.DB) error {
		tctx := repository.WithTx(ctx, tx)
		ok, err := sources.ResumeAutoPaused(tctx, c.src.ID, c.src.UpdatedAt, next)
		if err != nil || !ok {
			return err
		}
		after, err := sources.GetByID(tctx, c.src.ID)
		if err != nil {
			return fmt.Errorf("reload resumed source %s: %w", c.src.ID, err)
		}
		entry, err := adminaudit.NewEntry(adminaudit.Change{
			ActorID:      AutoPauseRecoveryActor,
			Action:       "source.resume",
			ResourceType: "source",
			ResourceID:   c.src.ID,
			Before:       adminaudit.SourceSnapshot(c.src),
			After:        adminaudit.SourceSnapshot(after),
			Reason:       recoveryReason(c, next),
		})
		if err != nil {
			return err
		}
		if err := adminaudit.RecordTx(tx, entry); err != nil {
			return err
		}
		resumed = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("auto-pause recovery of %s: %w", c.src.ID, err)
	}
	return resumed, nil
}

func recoveryReason(c recoveryCandidate, next time.Time) string {
	var why string
	switch c.cause {
	case CauseRobotsUnreachable:
		why = "paused by the failure breaker on robots.txt unreachable; robots.txt no longer gates crawling (v8.3.25)"
	case CauseConnectorNotRegistered:
		why = fmt.Sprintf("paused because the %s engine was not registered; it is registered again (v8.3.26)", c.src.Type)
	case CauseDNSResolverFailure:
		why = "paused by the failure breaker while the cluster DNS resolver failed (server misbehaving), not the source"
	}
	return fmt.Sprintf("automatic recovery of a crawler auto-pause (%s): %s; next crawl due from %s",
		c.cause, why, next.Format(time.RFC3339))
}

// loadOptOuts reads the crawl opt-out list.
func loadOptOuts(ctx context.Context, db func(context.Context, bool) *gorm.DB) (crawlpolicy.OptOutList, error) {
	entries, err := optout.NewRepository(db).List(ctx)
	if err != nil {
		return crawlpolicy.OptOutList{}, fmt.Errorf("auto-pause recovery: opt-out list: %w", err)
	}
	rules := make([]crawlpolicy.OptOutRule, 0, len(entries))
	for _, e := range entries {
		rules = append(rules, e.Rule())
	}
	return crawlpolicy.NewOptOutList(rules), nil
}

// interleaveByHost orders the sources round-robin over their hosts, so two
// sources of one host are as far apart as the list allows.
func interleaveByHost(in []recoveryCandidate) []recoveryCandidate {
	var hosts []string
	byHost := map[string][]recoveryCandidate{}
	for _, c := range in {
		h := sourceHost(c.src.BaseURL)
		if _, ok := byHost[h]; !ok {
			hosts = append(hosts, h)
		}
		byHost[h] = append(byHost[h], c)
	}
	out := make([]recoveryCandidate, 0, len(in))
	for round := 0; len(out) < len(in); round++ {
		for _, h := range hosts {
			if round < len(byHost[h]) {
				out = append(out, byHost[h][round])
			}
		}
	}
	return out
}

func sourceHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return strings.ToLower(raw)
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}
