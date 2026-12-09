package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// OpportunityFanOutConsumerDeps wires Path A (new opportunity → candidates).
type OpportunityFanOutConsumerDeps struct {
	KNN      *matching.KNN
	Store    *matching.Store
	EventLog *matching.EventLog
	Reranker matching.Reranker
	Weights  matching.Weights
	DailyCap matching.DailyCapQuery
	// Svc emits domain events for bus consumers / analytics.
	Svc *frame.Service
	// DB looks up match_alerts / profile_id.
	DB *sql.DB
	// NotificationCli is the platform notification service client (profile-style).
	NotificationCli notificationv1connect.NotificationServiceClient
	// Templates are MESSAGE_TEMPLATE_* names from config.
	Templates notify.Templates
	// PublicSiteURL for dashboard links in template variables.
	PublicSiteURL string
	// Alerts delivers the match alert (delayed for unpaid candidates). Nil:
	// no alert.
	Alerts *alerts.Dispatcher
	// DefaultMinScore floors when index min_score is unset (unused in FanOut —
	// candidates carry MinScore on the KNN hit). Kept for symmetry/logging.
	DefaultMinScore float64
	// Facts reads the listing's location/language for the seeker fit rules;
	// with Seekers, fan-out applies the same rules as refresh. Optional.
	Facts   opportunityFacts
	Seekers matching.SeekerLookup
	// Titles compares the listing title with seeker titles. Optional.
	Titles matching.TitleSimilarity
	// Feedback reads the seeker's match feedback: no alert goes out for a
	// listing they marked "not for me". Optional.
	Feedback FeedbackLookup
}

// FeedbackLookup reads a candidate's votes on listings (matching.FeedbackStore).
type FeedbackLookup interface {
	Get(ctx context.Context, candidateID string, opportunityIDs []string) (map[string]matching.Feedback, error)
}

type opportunityFacts interface {
	OpportunityFacts(ctx context.Context, opportunityID string) (matching.JobFacts, bool, error)
}

// OpportunityFanOutConsumer drains SubjectOpportunityFanOut and runs FanOut.
type OpportunityFanOutConsumer struct {
	deps OpportunityFanOutConsumerDeps
	// notify delivers per-match alerts; a field so tests observe it.
	notify func(context.Context, matching.FanOutResult, eventsv1.OpportunityFanOutV1)
}

// NewOpportunityFanOutConsumer constructs the queue worker.
func NewOpportunityFanOutConsumer(d OpportunityFanOutConsumerDeps) *OpportunityFanOutConsumer {
	if d.Weights == (matching.Weights{}) {
		d.Weights = matching.DefaultWeights()
	}
	if d.Reranker == nil {
		d.Reranker = matching.NoopReranker{}
	}
	c := &OpportunityFanOutConsumer{deps: d}
	c.notify = c.notifyMatches
	return c
}

// Name is the queue subject.
func (c *OpportunityFanOutConsumer) Name() string { return eventsv1.SubjectOpportunityFanOut }

// Handle implements queue.SubscribeWorker.
func (c *OpportunityFanOutConsumer) Handle(ctx context.Context, _ map[string]string, payload []byte) error {
	if len(payload) == 0 {
		return fmt.Errorf("opportunity_fanout: empty payload")
	}
	var env eventsv1.Envelope[eventsv1.OpportunityFanOutV1]
	if err := json.Unmarshal(payload, &env); err != nil {
		return fmt.Errorf("opportunity_fanout: decode: %w", err)
	}
	job := env.Payload
	if strings.TrimSpace(job.OpportunityID) == "" {
		return fmt.Errorf("opportunity_fanout: opportunity_id required")
	}
	if len(job.Embedding) == 0 {
		util.Log(ctx).WithField("opportunity_id", job.OpportunityID).
			Info("opportunity_fanout: empty embedding; skip")
		return nil
	}

	kind := job.Kind
	if kind == "" {
		kind = "job"
	}
	var salaryMax *int
	if job.AmountMax != nil {
		v := int(*job.AmountMax)
		salaryMax = &v
	}
	firstSeen := time.Now().UTC()
	if job.PostedAt != "" {
		if t, err := time.Parse(time.RFC3339, job.PostedAt); err == nil {
			firstSeen = t
		}
	}
	queryText := strings.TrimSpace(job.Title + " " + job.Description)
	if len(queryText) > 2000 {
		queryText = queryText[:2000]
	}

	var facts *matching.JobFacts
	if c.deps.Facts != nil && c.deps.Seekers != nil {
		f, ok, fErr := c.deps.Facts.OpportunityFacts(ctx, job.OpportunityID)
		switch {
		case fErr != nil:
			util.Log(ctx).WithError(fErr).WithField("opportunity_id", job.OpportunityID).
				Warn("opportunity_fanout: listing facts unavailable; semantic score only")
		case ok:
			facts = &f
		}
	}

	res, err := matching.FanOut(ctx, matching.FanOutInput{
		CanonicalID:   job.OpportunityID,
		OpportunityID: job.OpportunityID,
		Kind:          kind,
		Country:       job.Country,
		SalaryMaxUSD:  salaryMax,
		Embedding:     job.Embedding,
		FirstSeenAt:   firstSeen,
		QueryText:     queryText,
		Job:           facts,
	}, matching.FanOutDeps{
		KNN:              c.deps.KNN,
		Store:            c.deps.Store,
		EventLog:         c.deps.EventLog,
		Reranker:         c.deps.Reranker,
		Weights:          c.deps.Weights,
		DailyCap:         c.deps.DailyCap,
		WeekCount:        c.deps.Store,
		EnforceWeeklyCap: true,
		ReplayOnly:       job.Replay,
		Seekers:          c.deps.Seekers,
		Titles:           c.deps.Titles,
	})
	if err != nil {
		return fmt.Errorf("opportunity_fanout: fanout: %w", err)
	}

	util.Log(ctx).WithField("opportunity_id", job.OpportunityID).
		WithField("scanned", res.CandidatesScanned).
		WithField("written", res.MatchesWritten).
		WithField("new", len(res.NewMatches)).
		Info("opportunity_fanout: path A complete")

	// Collect always; user notify only when match_alerts (digests cover the rest).
	// Delivery is always NotificationService.Send — never product-side email.
	// A replay (operator re-fan-out after a rule change) only refreshes the
	// match rows; it never alerts.
	if job.Replay {
		return nil
	}
	c.notify(ctx, res, job)
	return nil
}

func (c *OpportunityFanOutConsumer) notifyMatches(ctx context.Context, res matching.FanOutResult, job eventsv1.OpportunityFanOutV1) {
	if len(res.NewMatches) == 0 {
		return
	}
	for _, m := range res.NewMatches {
		row := eventsv1.MatchRow{
			CanonicalID: m.OpportunityID,
			Title:       job.Title,
			Company:     job.IssuingEntity,
			ApplyURL:    m.ApplyURL,
			Score:       m.Score,
		}
		// Domain event for analytics / bus bridges.
		if c.deps.Svc != nil {
			env := eventsv1.NewEnvelope(eventsv1.TopicCandidateMatchesReady, eventsv1.MatchesReadyV1{
				CandidateID:  m.CandidateID,
				MatchBatchID: res.RunID,
				Matches:      []eventsv1.MatchRow{row},
			})
			if emitErr := c.deps.Svc.EventsManager().Emit(ctx, eventsv1.TopicCandidateMatchesReady, env); emitErr != nil {
				util.Log(ctx).WithError(emitErr).WithField("candidate_id", m.CandidateID).
					Debug("opportunity_fanout: domain event emit failed")
			}
		}

		// Per-match user notification: an every-match alert for a paid
		// candidate who opted into match_alerts, the first match of one whose
		// shortlist was empty (the empty state promised an email when one
		// fits), or, for a free candidate, the delayed teaser. The dispatcher
		// decides which by tier; only a match strong enough to be alerted
		// goes further.
		if c.deps.DB == nil || !c.deps.Alerts.Qualifies(row.Score) {
			continue
		}
		ok, err := candidateWantsMatchAlerts(ctx, c.deps.DB, m.CandidateID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", m.CandidateID).
				Warn("fanout: match-alert opt-in lookup failed; alert not sent")
			continue
		}
		first := false
		if !ok {
			first, err = c.firstMatch(ctx, m.CandidateID, m.OpportunityID)
			if err != nil {
				util.Log(ctx).WithError(err).WithField("candidate_id", m.CandidateID).
					Warn("fanout: first-match lookup failed; alert not sent")
				continue
			}
			if !first && !c.deps.Alerts.TeaserCandidate(ctx, m.CandidateID) {
				continue
			}
		}
		// Only now, for a candidate who would get an alert, read their vote
		// (most fan-out matches alert no one), and before the first-match
		// claim, so a rejected listing never uses up that promise.
		if c.markedNotForMe(ctx, m.CandidateID, m.OpportunityID) {
			continue
		}
		if first {
			// Once per candidate, even under redelivery or concurrent fan-outs.
			claimed, cErr := candidatestore.ClaimFirstMatchAlert(ctx, c.deps.DB, m.CandidateID)
			if cErr != nil || !claimed {
				if cErr != nil {
					util.Log(ctx).WithError(cErr).WithField("candidate_id", m.CandidateID).
						Warn("fanout: first-match claim failed; alert not sent")
				}
				continue
			}
		}
		if err := c.deps.Alerts.Send(ctx, alerts.Alert{CandidateID: m.CandidateID, BatchID: res.RunID, FirstMatch: first, Matches: []alerts.Match{{
			CanonicalID: row.CanonicalID, Title: row.Title, Company: row.Company, ApplyURL: row.ApplyURL, Score: row.Score,
		}}}); err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", m.CandidateID).
				Warn("opportunity_fanout: match alert failed")
			if first {
				// Not sent and not queued: restore the promise so the next
				// match can keep it.
				if uErr := candidatestore.RestoreFirstMatchAlert(ctx, c.deps.DB, m.CandidateID); uErr != nil {
					util.Log(ctx).WithError(uErr).WithField("candidate_id", m.CandidateID).
						Error("fanout: first-match promise not restored after a failed send")
				}
			}
			continue
		}
		if ok && !first {
			// An every-match alert kept any empty-state promise.
			if uErr := candidatestore.ClearFirstMatchOwed(ctx, c.deps.DB, m.CandidateID); uErr != nil {
				util.Log(ctx).WithError(uErr).WithField("candidate_id", m.CandidateID).
					Warn("fanout: first-match promise not cleared after a match alert")
			}
		}
	}
}

// markedNotForMe reports whether the candidate marked the listing "not for
// me" (seen on its listing page before fan-out matched it). A failed lookup
// counts as marked: no alert now (fail closed: see "Fail behaviour" in pkg/matching/feedback.go).
func (c *OpportunityFanOutConsumer) markedNotForMe(ctx context.Context, candidateID, opportunityID string) bool {
	if c.deps.Feedback == nil {
		return false
	}
	fb, err := c.deps.Feedback.Get(ctx, candidateID, []string{opportunityID})
	if err != nil {
		telemetry.RecordFeedbackLookupFailed(telemetry.FeedbackPathFanout)
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).
			Warn("fanout: match feedback lookup failed; alert not sent (fail closed)")
		return true
	}
	f, ok := fb[opportunityID]
	return ok && f.Vote == matching.VoteNotForMe
}

// candidateWantsMatchAlerts is true only when match_alerts is explicitly true.
// Default is false — digests cover summaries unless the user opts into
// every-match alerts.
func candidateWantsMatchAlerts(ctx context.Context, db *sql.DB, candidateID string) (bool, error) {
	var alerts bool
	err := db.QueryRowContext(ctx,
		`SELECT COALESCE(match_alerts, false) FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick,
		candidateID,
	).Scan(&alerts)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("match alerts opt-in for %s: %w", candidateID, err)
	}
	return alerts, nil
}

// firstMatch reports whether the candidate is owed the empty shortlist's
// promised email for opportunityID: the empty state marked it owed and no
// fan-out has claimed it since, they still
// accept email (digests not off, email channel on), and the match is on the
// shortlist they see at the deployed floor (never a below-floor match).
// Other matches found in the same run do not cancel it. The caller claims it.
func (c *OpportunityFanOutConsumer) firstMatch(ctx context.Context, candidateID, opportunityID string) (bool, error) {
	owed, err := candidatestore.FirstMatchAlertOwed(ctx, c.deps.DB, candidateID)
	if err != nil || !owed || c.deps.Store == nil {
		return false, err
	}
	// The same window the empty state uses (Store.HasShownMatch): the free
	// tier's visible count for an unpaid seeker, the whole shortlist for a
	// paid one (whose rejected higher-ranked matches must not push a new
	// match out of reach).
	window := 3
	var gate *freetier.Gate
	if c.deps.Alerts != nil {
		gate = c.deps.Alerts.FreeTier
	}
	if gate != nil {
		window = max(gate.Lim().VisibleMatches, 1)
		paid, err := gate.Paid(ctx, candidateID)
		if err != nil {
			return false, fmt.Errorf("first match plan for %s: %w", candidateID, err)
		}
		if paid {
			window = 0
		}
	}
	on, err := c.deps.Store.OnShortlist(ctx, candidateID, opportunityID, window, c.deps.DefaultMinScore)
	if err != nil {
		return false, fmt.Errorf("first match shortlist for %s: %w", candidateID, err)
	}
	return on, nil
}
