package reminders

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// PendingRecommendationReleaser clears the candidate's pending discovery
// recommendation for a job that closed (*matching.Store implements it).
type PendingRecommendationReleaser interface {
	ReleasePendingForOpportunity(ctx context.Context, candidateID, opportunityID, status, reason string) error
}

// ClosureSweep finds tracked active applications whose linked opportunity
// closed, expired or was withdrawn. In a bounded transaction, each row is
// claimed by the conditional application update (job_closed_at still empty),
// which updates tracker metadata, emits one job_closed timeline event, cancels
// pending reminders, suppresses their queued deliveries and enqueues one
// closure notification. Terminal stages and opportunities that are not
// linked/live stay quiet.
type ClosureSweep struct {
	DB       *sql.DB
	Outbox   *applications.OutboxStore
	Outcomes *applications.OutcomeStore
	Release  PendingRecommendationReleaser
	Batch    int
	Interval time.Duration
	Now      func() time.Time
}

// ClosureSummary is one sweep pass's outcome.
type ClosureSummary struct {
	Closed             int
	RemindersCancelled int
	Suppressed         int
	Notifications      int
}

func (s *ClosureSweep) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *ClosureSweep) batch() int {
	if s != nil && s.Batch > 0 && s.Batch <= 1000 {
		return s.Batch
	}
	return 100
}

func (s *ClosureSweep) interval() time.Duration {
	if s != nil && s.Interval > 0 {
		return s.Interval
	}
	return 5 * time.Minute
}

// Loop runs the closure sweep periodically. Register through background.Option.
func (s *ClosureSweep) Loop() background.Loop {
	return background.Loop{Name: "job-closure-sweep", Run: func(ctx context.Context) error {
		if s == nil || s.DB == nil {
			<-ctx.Done()
			return nil
		}
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-timer.C:
				passCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				sum, err := s.RunOnce(passCtx)
				if err != nil && passCtx.Err() == nil {
					util.Log(ctx).WithError(err).Error("job-closure-sweep: pass failed")
				} else if sum.Closed > 0 {
					util.Log(ctx).WithField("closed", sum.Closed).
						WithField("reminders_cancelled", sum.RemindersCancelled).
						WithField("suppressed_deliveries", sum.Suppressed).
						WithField("notifications_queued", sum.Notifications).
						Info("job-closure-sweep: pass complete")
				}
				cancel()
				timer.Reset(s.interval())
			}
		}
	}}
}

type closureCandidate struct {
	ApplicationID string
	CandidateID   string
	OpportunityID string
	Status        string
	Title         string
	Employer      string
	Source        string
	Reason        string
}

// RunOnce sweeps one bounded batch atomically per batch and releases pending
// recommendations after commit through the existing matching hook.
func (s *ClosureSweep) RunOnce(ctx context.Context) (ClosureSummary, error) {
	var sum ClosureSummary
	if s == nil || s.DB == nil {
		return sum, nil
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return sum, fmt.Errorf("job-closure-sweep: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	closedReasonSQL := `CASE
		WHEN COALESCE(o.status, 'active') <> 'active' THEN 'opportunity_' || COALESCE(NULLIF(o.status, ''), 'closed')
		WHEN COALESCE(o.hidden, false) AND ` + domain.EndedHiddenSQL("o") + ` THEN 'listing_ended'
		WHEN NOT (` + domain.DeadlineOpenSQL("o.deadline") + `) THEN 'deadline_passed'
		ELSE '' END`
	closedWhereSQL := `(COALESCE(o.status, 'active') <> 'active'
		OR (COALESCE(o.hidden, false) AND ` + domain.EndedHiddenSQL("o") + `)
		OR NOT (` + domain.DeadlineOpenSQL("o.deadline") + `))`
	query := `
SELECT a.application_id, a.candidate_id, a.opportunity_id, a.status,
       COALESCE(a.job_title, ''), COALESCE(a.employer_name, ''), COALESCE(a.source, 'external'),
       ` + closedReasonSQL + `
FROM applications a
JOIN LATERAL (
  SELECT o.canonical_id, o.status, o.hidden, o.deadline, o.hidden_reason
  FROM opportunities o
  WHERE o.canonical_id = a.opportunity_id
     OR (a.source = 'stawi_hire' AND a.opportunity_id = 'stawi_hire:' || o.canonical_id)
  ORDER BY CASE WHEN o.canonical_id = a.opportunity_id THEN 0 ELSE 1 END
  LIMIT 1
) o ON true
WHERE a.status NOT IN ('dismissed', 'accepted', 'rejected', 'withdrawn')
  AND COALESCE(a.seeker_stage, '') NOT IN ('hired', 'rejected', 'not_selected', 'withdrawn')
  AND (a.source = 'stawi_hire' OR a.submission_confirmed_at IS NOT NULL OR a.submitted_at IS NOT NULL)
  AND COALESCE(a.metadata->>'job_closed_at', '') = ''
  AND ` + closedWhereSQL + `
ORDER BY a.updated_at ASC, a.application_id ASC
LIMIT $1`
	rows, err := tx.QueryContext(ctx, query, s.batch())
	if err != nil {
		return sum, fmt.Errorf("job-closure-sweep: select: %w", err)
	}
	var candidates []closureCandidate
	for rows.Next() {
		var c closureCandidate
		if scanErr := rows.Scan(&c.ApplicationID, &c.CandidateID, &c.OpportunityID, &c.Status,
			&c.Title, &c.Employer, &c.Source, &c.Reason); scanErr != nil {
			_ = rows.Close()
			return sum, fmt.Errorf("job-closure-sweep: scan: %w", scanErr)
		}
		if c.Reason == "" {
			c.Reason = "job_closed"
		}
		candidates = append(candidates, c)
	}
	if err := rows.Close(); err != nil {
		return sum, err
	}
	if err := rows.Err(); err != nil {
		return sum, err
	}
	var closed []closureCandidate
	outbox := s.Outbox
	if outbox == nil {
		outbox = applications.NewOutboxStore(s.DB)
	}
	for i := range candidates {
		c := candidates[i]
		res, uErr := tx.ExecContext(ctx, `
UPDATE applications
   SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object(
         'job_closed', true, 'job_closed_at', $2::timestamptz,
         'job_closed_reason', $3::text, 'next_step', 'job_closed'),
       updated_at = $2::timestamptz
 WHERE application_id = $1 AND COALESCE(metadata->>'job_closed_at', '') = ''`,
			c.ApplicationID, now, c.Reason)
		if uErr != nil {
			return sum, fmt.Errorf("job-closure-sweep: update application: %w", uErr)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		sum.Closed++
		closed = append(closed, c)

		remRes, rErr := tx.ExecContext(ctx, `
UPDATE application_reminders
   SET status = 'cancelled', stop_reason = 'job_closed', updated_at = $2
 WHERE application_id = $1 AND status = 'pending' AND deleted_at IS NULL`, c.ApplicationID, now)
		if rErr != nil {
			return sum, fmt.Errorf("job-closure-sweep: cancel reminders: %w", rErr)
		}
		if n, _ := remRes.RowsAffected(); n > 0 {
			sum.RemindersCancelled += int(n)
		}

		supRes, sErr := tx.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'suppressed', outcome = 'job_closed', claim_token = '', lease_until = NULL,
       next_attempt_at = NULL, modified_at = now(), version = version + 1
 WHERE application_id = $1 AND status = 'pending' AND deleted_at IS NULL
   AND kind IN ('`+applications.OutboxKindReminderDue+`', '`+applications.OutboxKindInterviewReminder+`', '`+applications.OutboxKindInterviewInvite+`', '`+applications.OutboxKindDeadlineReminder+`', '`+applications.OutboxKindHearBackPrompt+`')`,
			c.ApplicationID)
		if sErr != nil {
			return sum, fmt.Errorf("job-closure-sweep: suppress reminders: %w", sErr)
		}
		if n, _ := supRes.RowsAffected(); n > 0 {
			sum.Suppressed += int(n)
		}

		eventData, _ := json.Marshal(map[string]any{
			"reason": c.Reason, "opportunity_id": c.OpportunityID, "source": c.Source,
			"job_closed_at": now, "next_step": "job_closed",
		})
		if _, eErr := tx.ExecContext(ctx, `
INSERT INTO application_events
  (event_id, occurred_at, application_id, candidate_id, kind, from_status, to_status, actor, data)
VALUES ($1, $2, $3, $4, $5, NULLIF($6,''), NULLIF($7,''), $8, $9::jsonb)
ON CONFLICT (event_id, occurred_at) DO NOTHING`,
			"job_closed:"+c.ApplicationID, now, c.ApplicationID, c.CandidateID,
			string(applications.EventKindJobClosed), c.Status, c.Status,
			string(applications.ActorSystem), string(eventData)); eErr != nil {
			return sum, fmt.Errorf("job-closure-sweep: write event: %w", eErr)
		}

		payload, _ := json.Marshal(map[string]any{
			"application_id": c.ApplicationID, "opportunity_id": c.OpportunityID, "reason": c.Reason,
		})
		inserted, enqErr := outbox.EnqueueTx(ctx, tx, applications.OutboxItem{
			ApplicationID: c.ApplicationID,
			Kind:          applications.OutboxKindJobClosed,
			DedupeKey:     "job_closed:" + c.ApplicationID,
			Payload:       payload,
			Status:        applications.OutboxStatusPending,
			NextAttemptAt: &now,
		})
		if enqErr != nil {
			return sum, fmt.Errorf("job-closure-sweep: enqueue notification: %w", enqErr)
		}
		if inserted {
			sum.Notifications++
		}
	}
	if err := tx.Commit(); err != nil {
		return sum, fmt.Errorf("job-closure-sweep: commit: %w", err)
	}
	if s.Outcomes != nil {
		for i := range closed {
			c := closed[i]
			if _, oErr := s.Outcomes.Record(ctx, applications.OutcomeEventInput{
				CandidateID: c.CandidateID, ApplicationID: c.ApplicationID,
				EventType: applications.OutcomeEventJobClosed, Outcome: applications.OutcomeJobClosed,
				Source: applications.Source(c.Source), Actor: applications.ActorSystem,
				OccurredAt: now, DedupeKey: "job_closed:" + c.ApplicationID,
				Data: map[string]any{"reason": c.Reason, "opportunity_id": c.OpportunityID},
			}); oErr != nil {
				util.Log(ctx).WithError(oErr).WithField("application_id", c.ApplicationID).
					Warn("job-closure-sweep: record outcome failed")
			}
		}
	}
	if s.Release != nil {
		for i := range candidates {
			c := candidates[i]
			if relErr := s.Release.ReleasePendingForOpportunity(ctx, c.CandidateID, c.OpportunityID,
				matching.RecommendationExpired, "job_closed"); relErr != nil {
				util.Log(ctx).WithError(relErr).WithField("candidate_id", c.CandidateID).
					WithField("opportunity_id", c.OpportunityID).Warn("job-closure-sweep: release pending recommendation failed")
			}
		}
	}
	return sum, nil
}
