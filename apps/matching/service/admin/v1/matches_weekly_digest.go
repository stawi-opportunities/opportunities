package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// DigestAudienceMember is one entitled subscriber considered for a match digest.
type DigestAudienceMember struct {
	// ID is the product candidate id (page cursor, last_digest_at, profile
	// lookup); MatchKey keys the match index, matches and receipts.
	ID            string
	MatchKey      string
	EmailDigest   string
	WeeklySummary bool
	CommEmail     bool
	LastDigestAt  *time.Time
}

// ActiveCandidateLister pages through the entitled subscribers (and digest
// prefs) the match-digest sweep considers, in ascending ID order: each call
// returns up to limit members with ID > afterID; an empty page ends the
// scan. Production wraps CandidateRepository.ListPaidActiveAfter.
type ActiveCandidateLister interface {
	ListActivePage(ctx context.Context, afterID string, limit int) ([]DigestAudienceMember, error)
}

// digestPageSize is the audience page the sweep reads at a time.
const digestPageSize = 200

// CandidateIndexReader loads a candidate's match index (embedding +
// per-kind / geo / salary prefs). *matching.IndexStore satisfies this.
type CandidateIndexReader interface {
	Get(ctx context.Context, candidateID string) (*matching.CandidateIndex, error)
}

// DigestClaimer is the send gate both digests share: ClaimDigest stamps
// last_digest_at before the email goes out, only when the previous digest
// is at least minGap old, so an interrupted, retried or overlapping run
// never sends twice. ReleaseDigest undoes a claim whose send failed.
// *repository.CandidateRepository implements it.
type DigestClaimer interface {
	ClaimDigest(ctx context.Context, candidateID string, at time.Time, minGap time.Duration) (prev *time.Time, claimed bool, err error)
	ReleaseDigest(ctx context.Context, candidateID string, at time.Time, prev *time.Time) error
}

// claimDigest takes the send gate for id; with no claimer every send is
// allowed (tests and degraded wiring). release undoes the claim.
func claimDigest(ctx context.Context, c DigestClaimer, id, emailDigest string, at time.Time) (ok bool, release func(), err error) {
	if c == nil {
		return true, func() {}, nil
	}
	prev, claimed, err := c.ClaimDigest(ctx, id, at, matching.MinDigestGap(emailDigest))
	if err != nil || !claimed {
		return false, func() {}, err
	}
	return true, func() {
		if rErr := c.ReleaseDigest(ctx, id, at, prev); rErr != nil {
			util.Log(ctx).WithError(rErr).WithField("candidate_id", id).
				Error("digest: release claim failed; this digest is skipped until the gap passes")
		}
	}, nil
}

// DigestMatchSource lists the best unalerted strong matches and claims
// them for the digest (an alert receipt written before the send, so a
// match alerted elsewhere meanwhile is not named twice). *matching.Store
// implements this. Unit tests inject fakes.
type DigestMatchSource interface {
	ListTopUnseenMatchesForDigest(ctx context.Context, candidateID, channel string, minScore float64, limit int) ([]matching.DigestMatch, error)
	ClaimAlertMatches(ctx context.Context, candidateID string, opportunityIDs []string, minScore float64, limit int) ([]matching.DigestMatch, error)
	ReleaseAlertMatches(ctx context.Context, candidateID string, opportunityIDs []string) error
}

// recordFeedbackLookupFailed counts a failed vote lookup (a variable so
// tests can observe it without the global meter provider).
var recordFeedbackLookupFailed = telemetry.RecordFeedbackLookupFailed

// MatchesWeeklyDigestDeps bundles the collaborators for the match-digest
// sweep. KNN / Store / EventLog / Reranker / Weights are the same
// pkg/matching machinery Path C uses so digests produce identical matches.
type MatchesWeeklyDigestDeps struct {
	Svc    *frame.Service
	Active ActiveCandidateLister
	Index  CandidateIndexReader
	KNN    *matching.KNN
	Store  *matching.Store
	// Unseen optional override for list/receipts; when nil uses Store.
	Unseen   DigestMatchSource
	EventLog *matching.EventLog
	Reranker matching.Reranker
	Weights  matching.Weights
	// Since bounds the gap-fill look-back window. Defaults to 30 days.
	Since time.Duration
	// DefaultMinScore floors gap-fill when the index has no per-candidate
	// threshold (MATCHING_MIN_SCORE). 0 → 0.70.
	DefaultMinScore float64
	// AlertMinScore is the floor a match must reach to be in the digest
	// (MATCHING_ALERT_MIN_SCORE; see matching.AlertFloor).
	AlertMinScore float64
	// Semantic-first reverse-KNN knobs (MATCHING_SEMANTIC_* / MATCHING_HARD_GEO).
	SemanticRecall int
	MaxDistance    float64
	HardCountries  bool
	// DefaultCadence is used when the request body omits cadence.
	// "auto" (default) honours each user's email_digest + WeeklyWeekday.
	DefaultCadence string
	// WeeklyWeekday is the local weekday for weekly digests under auto mode.
	// Default Monday.
	WeeklyWeekday time.Weekday
	// Location is the timezone for weekly weekday evaluation. Default UTC.
	Location *time.Location
	// Claimer stamps last_digest_at before each send (see DigestClaimer);
	// ShouldSendDigest also reads it back to skip early.
	Claimer DigestClaimer
	// NotificationCli is the platform notification service client.
	NotificationCli notificationv1connect.NotificationServiceClient
	Templates       notify.Templates
	ProfileID       func(ctx context.Context, candidateID string) string
	PublicSiteURL   string
	// Now injectable for tests.
	Now func() time.Time
	// Seekers optional: profile DB + embedder so digests rank with the seeker
	// fit rules like a refresh (candidatestore.SeekerForMatch). Nil DB keeps
	// semantic matching on the stored vector.
	SeekerDB       *sql.DB
	SeekerEmbedder candidatestore.Embedder
	Titles         matching.TitleSimilarity
}

func digestMinScore(indexScore, defaultScore float64) float64 {
	if indexScore > 0 && indexScore <= 1 {
		return indexScore
	}
	if defaultScore > 0 && defaultScore <= 1 {
		return defaultScore
	}
	return 0.70
}

type digestRunRequest struct {
	// Cadence: auto | daily | weekly | twice_daily. Empty → DefaultCadence or auto.
	Cadence string `json:"cadence"`
}

type matchesWeeklyDigestResponse struct {
	OK       bool   `json:"ok"`
	Cadence  string `json:"cadence"`
	Audience int    `json:"audience"`
	Matched  int    `json:"matched"`
	Skipped  int    `json:"skipped"`
	Failed   int    `json:"failed"`
}

// MatchesWeeklyDigestHandler serves POST /_admin/matches/weekly_digest —
// Trustage (or ops) invokes this on a configurable cron. For each entitled
// subscriber whose notification prefs accept the run cadence it MatchInvokes
// (reason=digest, no row caps / no invoke budget), then sends at most the
// best matching.PaidAlertMaxMatches unalerted matches at or above the alert
// floor, and nothing when none qualify.
//
// Request body (optional):
//
//	{"cadence":"auto"|"daily"|"twice_daily"|"weekly"}
//
// auto (default) sends daily users once a day, twice_daily users in local
// windows, and weekly users only on WeeklyWeekday in Location; in every
// mode last_digest_at bounds how often one user is emailed, so the hourly
// cron and Trustage retries never resend. The audience is read in keyset
// pages, so a run's memory does not grow with the subscriber count.
func MatchesWeeklyDigestHandler(deps MatchesWeeklyDigestDeps) http.HandlerFunc {
	since := deps.Since
	if since <= 0 {
		since = 30 * 24 * time.Hour
	}
	weights := deps.Weights
	if weights == (matching.Weights{}) {
		weights = matching.DefaultWeights()
	}
	reranker := deps.Reranker
	if reranker == nil {
		reranker = matching.NoopReranker{}
	}
	loc := deps.Location
	if loc == nil {
		loc = time.UTC
	}
	weeklyDOW := deps.WeeklyWeekday
	// zero value is Sunday; treat unset as Monday when never configured.
	// Callers should set explicitly; main always does.
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	defaultCadence := strings.ToLower(strings.TrimSpace(deps.DefaultCadence))
	if defaultCadence == "" {
		defaultCadence = "auto"
	}
	unseen := deps.Unseen
	if unseen == nil {
		unseen = deps.Store
	}

	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}

		cadence := defaultCadence
		if r.Body != nil {
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if len(raw) > 0 {
				var req digestRunRequest
				if err := json.Unmarshal(raw, &req); err == nil && strings.TrimSpace(req.Cadence) != "" {
					cadence = strings.ToLower(strings.TrimSpace(req.Cadence))
				}
			}
		}

		// Quality floor only — no DailyCap / WeekCount row caps on digest invokes.
		gapDeps := matching.GapFillDeps{
			KNN:      deps.KNN,
			Store:    deps.Store,
			EventLog: deps.EventLog,
			Reranker: reranker,
			Weights:  weights,
			Titles:   deps.Titles,
		}
		now := nowFn().UTC()
		cutoff := now.Add(-since)

		resp := matchesWeeklyDigestResponse{OK: true, Cadence: cadence}
		after := ""
		for {
			if ctx.Err() != nil {
				log.WithError(ctx.Err()).WithField("after", after).
					Warn("matches-digest: run cancelled; the next run resumes (sent users are gated by last_digest_at)")
				break
			}
			members, err := deps.Active.ListActivePage(ctx, after, digestPageSize)
			if err != nil {
				log.WithError(err).WithField("after", after).Error("matches-digest: list audience page failed")
				http.Error(w, `{"error":"list active failed"}`, http.StatusInternalServerError)
				return
			}
			if len(members) == 0 {
				break
			}
			after = members[len(members)-1].ID
			resp.Audience += len(members)
			for _, m := range members {
				deps.sendOne(ctx, m, cadence, now, cutoff, loc, weeklyDOW, gapDeps, unseen, &resp)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// sendOne runs the digest for one audience member and tallies the outcome.
func (deps MatchesWeeklyDigestDeps) sendOne(
	ctx context.Context,
	m DigestAudienceMember,
	cadence string,
	now, cutoff time.Time,
	loc *time.Location,
	weeklyDOW time.Weekday,
	gapDeps matching.GapFillDeps,
	unseen DigestMatchSource,
	resp *matchesWeeklyDigestResponse,
) {
	log := util.Log(ctx)
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	key := m.MatchKey
	if key == "" {
		key = m.ID
	}
	prefs := matching.DigestPrefs{
		EmailDigest:   m.EmailDigest,
		WeeklySummary: m.WeeklySummary,
		CommEmail:     m.CommEmail,
		LastSentAt:    m.LastDigestAt,
	}
	// Empty CommEmail column default: treat missing as true when zero-value from older rows.
	// GORM default is true; zero-value false only when explicitly set.
	if !matching.ShouldSendDigest(prefs, cadence, now, loc, weeklyDOW) {
		resp.Skipped++
		return
	}

	idx, idxErr := deps.Index.Get(ctx, key)
	if errors.Is(idxErr, matching.ErrNotFound) || (idxErr == nil && (idx == nil || len(idx.Embedding) == 0)) {
		resp.Skipped++
		return
	}
	if idxErr != nil {
		log.WithError(idxErr).WithField("candidate_id", m.ID).
			Warn("matches-digest: index lookup failed")
		resp.Failed++
		return
	}

	// A match digest is an automated job recommendation: obey the same
	// single-pending/active-job-limit policy as every other discovery alert.
	// Unit tests with no Store skip the policy wiring.
	gate := deps.Store
	var recID string
	if gate != nil {
		id, ok, err := gate.ReserveRecommendation(ctx, key, "", "", "")
		if err != nil {
			log.WithError(err).WithField("candidate_id", m.ID).Warn("matches-digest: reserve recommendation failed")
			resp.Failed++
			return
		}
		if !ok {
			resp.Skipped++
			return
		}
		recID = id
	}
	releaseRecommendation := func(reason string) {
		if gate == nil || recID == "" {
			return
		}
		if rErr := gate.ReleaseRecommendation(ctx, recID, matching.RecommendationReleased, reason); rErr != nil {
			log.WithError(rErr).WithField("candidate_id", m.ID).Warn("matches-digest: release recommendation failed")
		}
		recID = ""
	}

	var res matching.GapFillResult
	// KNN/Store may be nil in unit tests that only exercise prefs/index skips
	// or inject Unseen fakes for the send path.
	if deps.KNN != nil && deps.Store != nil {
		var runErr error
		seeker, embedding := candidatestore.SeekerForMatch(ctx, deps.SeekerDB, deps.SeekerEmbedder, idx.Embedding, key, m.ID)
		res, runErr = matching.MatchInvoke(ctx, matching.InvokeInput{
			CandidateID:    key,
			Embedding:      embedding,
			Seeker:         seeker,
			Countries:      idx.Countries,
			Kinds:          idx.Kinds,
			SalaryFloorUSD: idx.SalaryFloorUSD,
			Since:          cutoff,
			MinScore:       digestMinScore(idx.MinScore, deps.DefaultMinScore),
			Reason:         matching.InvokeDigest,
			InvokeLimit:    0,
			SemanticRecall: deps.SemanticRecall,
			MaxDistance:    deps.MaxDistance,
			HardCountries:  deps.HardCountries,
		}, matching.InvokeDeps{
			GapFill: gapDeps,
			Now:     nowFn,
		})
		if runErr != nil {
			log.WithError(runErr).WithField("candidate_id", m.ID).
				Warn("matches-digest: match invoke failed")
			releaseRecommendation("match_invoke_failed")
			resp.Failed++
			return
		}
	}

	var top []matching.DigestMatch
	if unseen != nil {
		var lErr error
		top, lErr = unseen.ListTopUnseenMatchesForDigest(ctx, key, matching.AlertReceiptChannel, deps.AlertMinScore, matching.PaidAlertMaxMatches)
		if lErr != nil {
			// Any failure holds the digest back; only a failed vote lookup
			// (fail closed) is counted with the other feedback lookups.
			if errors.Is(lErr, matching.ErrFeedbackLookup) {
				recordFeedbackLookupFailed(telemetry.FeedbackPathMatchesDigest)
			}
			log.WithError(lErr).WithField("candidate_id", m.ID).
				Warn("matches-digest: list unseen matches failed")
			releaseRecommendation("list_failed")
			resp.Failed++
			return
		}
	}
	if len(top) == 0 {
		releaseRecommendation("no_match")
		resp.Skipped++
		return
	}

	// Claim the send before it happens: a run cut short after the send
	// cannot leave the gate open for the next hourly fire.
	ok, release, cErr := claimDigest(ctx, deps.Claimer, m.ID, m.EmailDigest, now)
	if cErr != nil {
		log.WithError(cErr).WithField("candidate_id", m.ID).Warn("matches-digest: claim failed")
		releaseRecommendation("digest_claim_failed")
		resp.Failed++
		return
	}
	if !ok {
		releaseRecommendation("digest_claimed_elsewhere")
		resp.Skipped++ // another run sent or claimed it within the gap
		return
	}
	// Then the matches: one alerted meanwhile (an every-match alert) is not
	// named again.
	var claimedIDs []string
	if unseen != nil {
		ids := make([]string, 0, len(top))
		for _, t := range top {
			ids = append(ids, t.OpportunityID)
		}
		claimed, clErr := unseen.ClaimAlertMatches(ctx, key, ids, deps.AlertMinScore, matching.PaidAlertMaxMatches)
		if clErr != nil {
			log.WithError(clErr).WithField("candidate_id", m.ID).Warn("matches-digest: claim matches failed")
			release()
			releaseRecommendation("claim_failed")
			resp.Failed++
			return
		}
		top = claimed
		for _, t := range top {
			claimedIDs = append(claimedIDs, t.OpportunityID)
		}
		if len(top) == 0 {
			release()
			releaseRecommendation("no_match")
			resp.Skipped++
			return
		}
	}
	releaseMatches := func() {
		if unseen == nil || len(claimedIDs) == 0 {
			return
		}
		if rErr := unseen.ReleaseAlertMatches(ctx, key, claimedIDs); rErr != nil {
			log.WithError(rErr).WithField("candidate_id", m.ID).
				Error("matches-digest: release matches failed; they will not be alerted")
		}
	}
	if gate != nil && recID != "" {
		confirmed, cErr := gate.ConfirmRecommendation(ctx, recID, key, top[0].OpportunityID, top[0].MatchID)
		if cErr != nil {
			log.WithError(cErr).WithField("candidate_id", m.ID).Warn("matches-digest: confirm recommendation failed")
			releaseMatches()
			release()
			releaseRecommendation("confirm_failed")
			resp.Failed++
			return
		}
		if !confirmed {
			releaseMatches()
			release()
			releaseRecommendation("not_eligible")
			resp.Skipped++
			return
		}
	}

	rows := make([]eventsv1.MatchRow, 0, len(top))
	for _, t := range top {
		rows = append(rows, eventsv1.MatchRow{
			CanonicalID: t.OpportunityID,
			ApplyURL:    t.ApplyURL,
			Score:       t.Score,
			Title:       t.Title,
			Company:     t.Company,
			Slug:        t.Slug,
		})
	}

	// Primary delivery: NotificationService.Send (profile-style).
	if deps.NotificationCli != nil {
		profileID := m.ID
		if deps.ProfileID != nil {
			profileID = deps.ProfileID(ctx, m.ID)
		}
		site := strings.TrimRight(deps.PublicSiteURL, "/")
		matchVars := make([]any, 0, len(rows))
		for _, r := range rows {
			job := site + "/jobs/"
			if r.Slug != "" {
				job += url.PathEscape(r.Slug) + "/"
			}
			matchVars = append(matchVars, map[string]any{
				"canonical_id": r.CanonicalID,
				"title":        r.Title,
				"company":      r.Company,
				"apply_url":    r.ApplyURL,
				"slug":         r.Slug,
				"job_url":      job,
				"score":        r.Score,
				"fit_pct":      math.Round(r.Score * 100),
			})
		}
		sendErr := notify.Send(ctx, deps.NotificationCli, notify.Message{
			Template:  deps.Templates.Digest(),
			ProfileID: profileID,
			Variables: map[string]any{
				"candidate_id":   key,
				"match_batch_id": res.RunID,
				"count":          float64(len(matchVars)),
				"several":        len(matchVars) > 1,
				"dashboard_url":  site + "/dashboard/#matches",
				"matches":        matchVars,
			},
		})
		if sendErr != nil {
			log.WithError(sendErr).WithField("candidate_id", m.ID).
				Warn("matches-digest: notify send failed")
			releaseMatches()
			release()
			releaseRecommendation("send_failed")
			resp.Failed++
			return
		}
		// The digest went out: when their shortlist has a match, it kept
		// any empty-state promise and no first-match email is owed. Only
		// after a successful send, so a failed digest leaves the promise.
		if deps.SeekerDB != nil && deps.Store != nil {
			if sErr := candidatestore.SettleFirstMatchPromise(ctx, deps.SeekerDB, deps.Store, key,
				0, matching.ShortlistFloor(deps.DefaultMinScore)); sErr != nil {
				log.WithError(sErr).WithField("candidate_id", m.ID).
					Warn("matches-digest: could not settle the first-match promise")
			}
		}
	} else {
		log.WithField("candidate_id", m.ID).
			Warn("matches-digest: notification client nil — digest not queued")
		releaseRecommendation("not_queued")
	}

	// Domain event for bus consumers / analytics (even if notify client nil).
	if deps.Svc != nil {
		env := eventsv1.NewEnvelope(
			eventsv1.TopicCandidateMatchesReady,
			eventsv1.MatchesReadyV1{
				CandidateID:  key,
				MatchBatchID: res.RunID,
				Matches:      rows,
			},
		)
		if emitErr := deps.Svc.EventsManager().Emit(ctx, eventsv1.TopicCandidateMatchesReady, env); emitErr != nil {
			log.WithError(emitErr).WithField("candidate_id", m.ID).
				Debug("matches-digest: domain event emit failed")
		}
	}
	resp.Matched++
}

// ── Production adapter ──────────────────────────────────────────────

// PaidActivePager is the subset of repository.CandidateRepository the
// audience lister needs.
type PaidActivePager interface {
	ListPaidActiveAfter(ctx context.Context, afterID string, limit int) ([]*domain.CandidateProfile, error)
}

// RepoActiveCandidateLister adapts the repository's keyset pages of
// entitled candidates into DigestAudienceMembers.
type RepoActiveCandidateLister struct {
	repo PaidActivePager
}

// NewRepoActiveCandidateLister wires the adapter.
func NewRepoActiveCandidateLister(repo PaidActivePager) *RepoActiveCandidateLister {
	return &RepoActiveCandidateLister{repo: repo}
}

// ListActivePage implements ActiveCandidateLister.
func (l *RepoActiveCandidateLister) ListActivePage(ctx context.Context, afterID string, limit int) ([]DigestAudienceMember, error) {
	rows, err := l.repo.ListPaidActiveAfter(ctx, afterID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]DigestAudienceMember, 0, len(rows))
	for _, c := range rows {
		ws, ce := c.WeeklySummary, c.CommEmail
		if strings.TrimSpace(c.EmailDigest) == "" {
			// Pre-preference row: product defaults.
			ws, ce = true, true
		}
		out = append(out, DigestAudienceMember{
			ID:            c.ID,
			MatchKey:      c.MatchKey(),
			EmailDigest:   matching.NormalizeDigestCadence(c.EmailDigest),
			WeeklySummary: ws,
			CommEmail:     ce,
			LastDigestAt:  c.LastDigestAt,
		})
	}
	return out, nil
}
