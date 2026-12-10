package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// StaleCandidate is one candidate whose most recent CV upload is older
// than the stale threshold.
type StaleCandidate struct {
	CandidateID  string
	LastUploadAt time.Time
}

// StaleLister enumerates candidates whose CV is older than asOf and who
// were not nudged within CVNudgeGap of now.
type StaleLister interface {
	ListStale(ctx context.Context, asOf, now time.Time) ([]StaleCandidate, error)
}

// CVNudgeGap is the least time between two CV nudges to one seeker.
const CVNudgeGap = 30 * 24 * time.Hour

// CVNudgeClaimer claims a seeker's CV nudge just before it is sent, at most
// once per gap, and releases a claim whose nudge was not sent.
type CVNudgeClaimer interface {
	ClaimCVNudge(ctx context.Context, candidateID string, at time.Time, gap time.Duration) (prev *time.Time, claimed bool, err error)
	ReleaseCVNudge(ctx context.Context, candidateID string, at time.Time, prev *time.Time) error
}

// CVStaleNudgeDeps bundles collaborators.
type CVStaleNudgeDeps struct {
	Svc    *frame.Service
	Lister StaleLister
	// Claimer caps the nudges at one per seeker every CVNudgeGap. Required
	// to send: without it no nudge is sent.
	Claimer    CVNudgeClaimer
	StaleAfter time.Duration // default 60 days
	// NotificationCli is the platform notification service client.
	NotificationCli notificationv1connect.NotificationServiceClient
	Templates       notify.Templates
	ProfileID       func(ctx context.Context, candidateID string) string
	PublicSiteURL   string
}

type cvStaleNudgeResponse struct {
	OK      bool `json:"ok"`
	Emitted int  `json:"emitted"`
	Skipped int  `json:"skipped"`
}

// cvStaleNudgePayload is the body of the TopicCandidateCVStaleNudge event.
type cvStaleNudgePayload struct {
	CandidateID     string    `json:"candidate_id"`
	LastUploadAt    time.Time `json:"last_upload_at"`
	DaysSinceUpload int       `json:"days_since_upload"`
}

// CVStaleNudgeHandler returns an http.HandlerFunc fired by Trustage
// daily. It queues one CV-stale-nudge notification per candidate whose
// most recent upload is older than StaleAfter (via NotificationService.Send),
// at most one per candidate every CVNudgeGap: each nudge is claimed before
// it is sent, and a failed send releases the claim for the next run.
func CVStaleNudgeHandler(deps CVStaleNudgeDeps) http.HandlerFunc {
	staleAfter := deps.StaleAfter
	if staleAfter <= 0 {
		staleAfter = 60 * 24 * time.Hour
	}
	site := strings.TrimRight(deps.PublicSiteURL, "/")
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)

		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}

		now := time.Now().UTC()
		candidates, err := deps.Lister.ListStale(ctx, now.Add(-staleAfter), now)
		if err != nil {
			log.WithError(err).Error("stale-nudge: ListStale failed")
			http.Error(w, `{"error":"list stale failed"}`, http.StatusInternalServerError)
			return
		}

		resp := cvStaleNudgeResponse{OK: true}
		for _, c := range candidates {
			days := int(now.Sub(c.LastUploadAt).Hours() / 24)
			payload := cvStaleNudgePayload{
				CandidateID:     c.CandidateID,
				LastUploadAt:    c.LastUploadAt,
				DaysSinceUpload: days,
			}
			if !sendCVNudge(ctx, deps, site, c, days, now) {
				resp.Skipped++
				continue
			}
			if deps.Svc != nil {
				env := eventsv1.NewEnvelope(eventsv1.TopicCandidateCVStaleNudge, payload)
				if err := deps.Svc.EventsManager().Emit(ctx, eventsv1.TopicCandidateCVStaleNudge, env); err != nil {
					log.WithError(err).WithField("candidate_id", c.CandidateID).
						Debug("stale-nudge: domain event emit failed")
				}
			}
			resp.Emitted++
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// sendCVNudge claims and sends one candidate's nudge and reports whether it
// was sent; a failed send releases the claim.
func sendCVNudge(ctx context.Context, deps CVStaleNudgeDeps, site string, c StaleCandidate, days int, now time.Time) bool {
	log := util.Log(ctx).WithField("candidate_id", c.CandidateID)
	if deps.NotificationCli == nil || deps.Claimer == nil {
		log.Warn("stale-nudge: notification client or nudge claimer nil — not queued")
		return false
	}
	prev, claimed, err := deps.Claimer.ClaimCVNudge(ctx, c.CandidateID, now, CVNudgeGap)
	if err != nil {
		log.WithError(err).Warn("stale-nudge: claim failed")
		return false
	}
	if !claimed {
		log.Debug("stale-nudge: nudged within the last 30 days, skipped")
		return false
	}
	profileID := c.CandidateID
	if deps.ProfileID != nil {
		profileID = deps.ProfileID(ctx, c.CandidateID)
	}
	err = notify.Send(ctx, deps.NotificationCli, notify.Message{
		Template:  deps.Templates.CVStale(),
		ProfileID: profileID,
		Variables: map[string]any{
			"candidate_id":      c.CandidateID,
			"days_since_upload": float64(days),
			"last_upload_at":    c.LastUploadAt.Format(time.RFC3339),
			"dashboard_url":     site + "/dashboard/#preferences",
			notify.WAKeyDays:    strconv.Itoa(days),
		},
	})
	if err != nil {
		log.WithError(err).Warn("stale-nudge: send failed; will retry next run")
		if relErr := deps.Claimer.ReleaseCVNudge(ctx, c.CandidateID, now, prev); relErr != nil {
			log.WithError(relErr).Error("stale-nudge: release claim failed; this nudge is skipped for 30 days")
		}
		return false
	}
	return true
}
