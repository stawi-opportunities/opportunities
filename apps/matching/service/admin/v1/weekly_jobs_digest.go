package v1

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// UnpaidCandidate is the projection of a CandidateProfile that the
// weekly jobs digest cares about. Kept narrow so test fakes don't
// have to construct full domain rows.
type UnpaidCandidate struct {
	ID string
	// MatchKey is the key the candidate's matches and match feedback are
	// stored under (the platform profile id; "" falls back to ID).
	MatchKey string
	Country  string
	Locale   string
	// Kinds is the set of opportunity-kind IDs the candidate opted
	// into (e.g. ["job", "scholarship"]). When empty, the handler
	// falls back to []string{"job"} so the digest still has
	// something to show.
	Kinds []string
	// Digest prefs (email_digest / weekly_summary / comm_email).
	EmailDigest   string
	WeeklySummary bool
	CommEmail     bool
	// LastDigestAt is candidate_profiles.last_digest_at (nil: never sent).
	LastDigestAt *time.Time
}

// UnpaidCandidateLister enumerates the candidates targeted by the
// weekly digest. Production impl wraps CandidateRepository.ListUnpaidWithProfile.
type UnpaidCandidateLister interface {
	ListUnpaid(ctx context.Context) ([]UnpaidCandidate, error)
}

// NewJobsLister returns the freshest jobs (across the past N days)
// matching a candidate's filters. Production reads PostgreSQL.
type NewJobsLister interface {
	ListNewJobs(ctx context.Context, since time.Time, country string, kinds []string, limit int) ([]eventsv1.DigestJob, error)
}

// WeeklyStatsLister computes the global headline analytics block
// (total + top-3 countries / kinds) for the past N days. Computed
// once per digest run and embedded into every envelope; per-country
// narrowing happens client-side in the email template.
type WeeklyStatsLister interface {
	GlobalStats(ctx context.Context, since time.Time) (eventsv1.DigestStats, error)
}

// WeeklyJobsDigestDeps bundles collaborators.
type WeeklyJobsDigestDeps struct {
	Svc    *frame.Service
	Lister UnpaidCandidateLister
	Jobs   NewJobsLister
	Stats  WeeklyStatsLister
	// PlansURL is the pricing page linked from the digest. Empty derives
	// <PublicSiteURL>/pricing/ (see ResolvePlansURL).
	PlansURL string
	// Window is the look-back for "new jobs this week". Defaults to
	// 7 * 24h.
	Window time.Duration
	// JobLimit caps the per-candidate job list. Defaults to 10.
	JobLimit int
	// DefaultCadence: auto | daily | weekly. Empty → auto.
	DefaultCadence string
	// WeeklyWeekday for auto mode (default Monday).
	WeeklyWeekday time.Weekday
	// Location for weekday evaluation. Default UTC.
	Location *time.Location
	Now      func() time.Time
	// NotificationCli is the platform notification service client.
	NotificationCli notificationv1connect.NotificationServiceClient
	Templates       notify.Templates
	ProfileID       func(ctx context.Context, candidateID string) string
	PublicSiteURL   string
	// Claimer stamps last_digest_at before each send, the same gate as the
	// matches digest, so a retried or interrupted run never sends twice.
	Claimer DigestClaimer
	// Hidden lists the listings each candidate marked "not for me"; they
	// are left out of the digest. Nil hides nothing.
	Hidden HiddenListingLister
	// Enabled turns the digest on (WEEKLY_JOBS_DIGEST_ENABLED). Off by
	// default since the 2026-12-09 owner decision: a free seeker's only
	// automatic email is the single delayed match teaser, so a run answers
	// ok and sends nothing.
	Enabled bool
}

// HiddenListingLister returns the listings a candidate marked "not for me"
// (matching.FeedbackStore).
type HiddenListingLister interface {
	HiddenOpportunityIDs(ctx context.Context, candidateID string) (map[string]struct{}, error)
}

// withoutHidden drops the listings the candidate marked "not for me" and
// keeps at most limit jobs.
func withoutHidden(jobs []eventsv1.DigestJob, hidden map[string]struct{}, limit int) []eventsv1.DigestJob {
	out := jobs[:0:0]
	for _, j := range jobs {
		if _, h := hidden[j.CanonicalID]; h {
			continue
		}
		out = append(out, j)
		if len(out) == limit {
			break
		}
	}
	return out
}

type weeklyJobsDigestResponse struct {
	OK       bool   `json:"ok"`
	Disabled bool   `json:"disabled,omitempty"`
	Cadence  string `json:"cadence"`
	Emitted  int    `json:"emitted"`
	Skipped  int    `json:"skipped"`
	Failed   int    `json:"failed"`
	Audience int    `json:"audience"`
}

// WeeklyJobsDigestHandler is invoked by Trustage on a configurable cron.
// Algorithm:
//
//  1. List unpaid candidates with completed onboarding.
//  2. Filter by each user's digest cadence preference.
//  3. Compute global stats once; per candidate emit jobs digests.
//
// Body: optional {"cadence":"auto"|"daily"|"weekly"}.
func WeeklyJobsDigestHandler(deps WeeklyJobsDigestDeps) http.HandlerFunc {
	window := deps.Window
	if window <= 0 {
		window = 7 * 24 * time.Hour
	}
	jobLimit := deps.JobLimit
	if jobLimit <= 0 {
		jobLimit = 10
	}
	plansURL := ResolvePlansURL(deps.PlansURL, deps.PublicSiteURL)
	loc := deps.Location
	if loc == nil {
		loc = time.UTC
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	defaultCadence := strings.ToLower(strings.TrimSpace(deps.DefaultCadence))
	if defaultCadence == "" {
		defaultCadence = "auto"
	}

	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		if !deps.Enabled {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(weeklyJobsDigestResponse{OK: true, Disabled: true})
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

		now := nowFn().UTC()
		since := now.Add(-window)

		candidates, err := deps.Lister.ListUnpaid(ctx)
		if err != nil {
			log.WithError(err).Error("weekly-jobs-digest: ListUnpaid failed")
			http.Error(w, `{"error":"list unpaid failed"}`, http.StatusInternalServerError)
			return
		}

		// Compute global stats up front. On failure we still emit
		// digests with an empty stats block — the email template
		// renders the jobs block without the analytics section
		// rather than rendering nothing.
		stats, statsErr := deps.Stats.GlobalStats(ctx, since)
		if statsErr != nil {
			log.WithError(statsErr).Warn("weekly-jobs-digest: GlobalStats failed; emitting without analytics")
			stats = eventsv1.DigestStats{}
		}

		resp := weeklyJobsDigestResponse{OK: true, Cadence: cadence, Audience: len(candidates)}
		for _, c := range candidates {
			prefs := matching.DigestPrefs{
				EmailDigest:   c.EmailDigest,
				WeeklySummary: c.WeeklySummary,
				CommEmail:     c.CommEmail,
				LastSentAt:    c.LastDigestAt,
			}
			// Unset WeeklySummary on zero-value older rows: default true via GORM.
			// For rows where WeeklySummary is false zero because not selected,
			// production always loads full profile. Fakes should set true.
			if !matching.ShouldSendDigest(prefs, cadence, now, loc, deps.WeeklyWeekday) {
				resp.Skipped++
				continue
			}
			kinds := c.Kinds
			if len(kinds) == 0 {
				kinds = []string{"job"}
			}
			var hidden map[string]struct{}
			if deps.Hidden != nil {
				key := c.MatchKey
				if key == "" {
					key = c.ID
				}
				h, hErr := deps.Hidden.HiddenOpportunityIDs(ctx, key)
				if hErr != nil {
					telemetry.RecordFeedbackLookupFailed(telemetry.FeedbackPathWeeklyJobsDigest)
					log.WithError(hErr).WithField("candidate_id", c.ID).Warn("weekly-jobs-digest: hidden listings lookup failed")
					resp.Failed++
					continue
				}
				hidden = h
			}
			// Ask for enough extra rows to fill the list after the hidden
			// ones are dropped (bounded).
			fetch := jobLimit + min(len(hidden), 2*jobLimit)
			jobs, jobErr := deps.Jobs.ListNewJobs(ctx, since, c.Country, kinds, fetch)
			if jobErr != nil {
				log.WithError(jobErr).WithField("candidate_id", c.ID).Warn("weekly-jobs-digest: ListNewJobs failed")
				resp.Failed++
				continue
			}
			jobs = withoutHidden(jobs, hidden, jobLimit)
			if len(jobs) == 0 {
				// No new jobs to surface — skip rather than send an
				// empty digest the user will read as spam.
				resp.Skipped++
				continue
			}
			payload := eventsv1.WeeklyJobsDigestV1{
				CandidateID: c.ID,
				Country:     c.Country,
				Locale:      c.Locale,
				Jobs:        jobs,
				Stats:       stats,
				PlansURL:    plansURL,
			}
			if deps.NotificationCli == nil {
				log.WithField("candidate_id", c.ID).
					Warn("weekly-jobs-digest: notification client nil — not queued")
			} else if !sendWeeklyJobs(ctx, deps, c, jobs, plansURL, now, &resp) {
				continue
			}
			// Domain event for bus/analytics.
			if deps.Svc != nil {
				env := eventsv1.NewEnvelope(eventsv1.TopicCandidateWeeklyJobsDigest, payload)
				if err := deps.Svc.EventsManager().Emit(ctx, eventsv1.TopicCandidateWeeklyJobsDigest, env); err != nil {
					log.WithError(err).WithField("candidate_id", c.ID).
						Debug("weekly-jobs-digest: domain event emit failed")
				}
			}
			resp.Emitted++
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// sendWeeklyJobs claims the digest gate, sends the email and releases the
// claim when the send fails. It reports whether the digest went out; when
// not, it has counted the candidate as skipped or failed.
func sendWeeklyJobs(ctx context.Context, deps WeeklyJobsDigestDeps, c UnpaidCandidate, jobs []eventsv1.DigestJob,
	plansURL string, now time.Time, resp *weeklyJobsDigestResponse) bool {
	log := util.Log(ctx)
	ok, release, cErr := claimDigest(ctx, deps.Claimer, c.ID, c.EmailDigest, now)
	if cErr != nil {
		log.WithError(cErr).WithField("candidate_id", c.ID).Warn("weekly-jobs-digest: claim failed")
		resp.Failed++
		return false
	}
	if !ok {
		resp.Skipped++ // sent or claimed by another run within the gap
		return false
	}
	profileID := c.ID
	if deps.ProfileID != nil {
		profileID = deps.ProfileID(ctx, c.ID)
	}
	jobVars := make([]any, 0, len(jobs))
	for _, j := range jobs {
		jobVars = append(jobVars, map[string]any{
			"canonical_id": j.CanonicalID,
			"title":        j.Title,
			"company":      j.Company,
			"apply_url":    j.ApplyURL,
			"slug":         j.Slug,
		})
	}
	site := strings.TrimRight(deps.PublicSiteURL, "/")
	plans := plansURL
	if plans == "" && site != "" {
		plans = site + "/pricing/"
	}
	if sendErr := notify.Send(ctx, deps.NotificationCli, notify.Message{
		Template:  deps.Templates.WeeklyJobs(),
		ProfileID: profileID,
		Language:  c.Locale,
		Variables: map[string]any{
			"candidate_id":      c.ID,
			"country":           c.Country,
			"jobs":              jobVars,
			"plans_url":         plans,
			"count":             float64(len(jobVars)),
			notify.WAKeyCount:   strconv.Itoa(len(jobVars)),
			notify.WAKeyCountry: notify.WAText(digestCountryName(c.Country), notify.WAFallbackCountry),
		},
	}); sendErr != nil {
		log.WithError(sendErr).WithField("candidate_id", c.ID).
			Warn("weekly-jobs-digest: notify send failed")
		release()
		resp.Failed++
		return false
	}
	return true
}

// ── Production adapters ─────────────────────────────────────────────

// UnpaidProfileRepo is the subset of repository.CandidateRepository
// the unpaid lister needs.
type UnpaidProfileRepo interface {
	ListUnpaidWithProfile(ctx context.Context, limit int) ([]*domain.CandidateProfile, error)
}

// RepoUnpaidCandidateLister adapts the repository into UnpaidCandidateLister.
// Falls back to "job" when the candidate has no recorded opt-in kinds
// (we don't yet store an explicit opt-in set; we infer from the
// presence of TargetJobTitle, which onboarding mandates for the job
// flow).
type RepoUnpaidCandidateLister struct {
	repo  UnpaidProfileRepo
	limit int
}

// NewRepoUnpaidCandidateLister wires the adapter. `limit` caps the
// per-sweep audience size so a runaway query can't OOM the matching
// pod.
func NewRepoUnpaidCandidateLister(repo UnpaidProfileRepo, limit int) *RepoUnpaidCandidateLister {
	if limit <= 0 {
		limit = 5000
	}
	return &RepoUnpaidCandidateLister{repo: repo, limit: limit}
}

func (l *RepoUnpaidCandidateLister) ListUnpaid(ctx context.Context) ([]UnpaidCandidate, error) {
	rows, err := l.repo.ListUnpaidWithProfile(ctx, l.limit)
	if err != nil {
		return nil, err
	}
	out := make([]UnpaidCandidate, 0, len(rows))
	for _, r := range rows {
		country := primaryCountry(r)
		// Empty email_digest ⇒ pre-preference row: product defaults.
		digest := matching.NormalizeDigestCadence(r.EmailDigest)
		ws, ce := r.WeeklySummary, r.CommEmail
		if strings.TrimSpace(r.EmailDigest) == "" {
			ws, ce = true, true
		}
		out = append(out, UnpaidCandidate{
			ID:            r.ID,
			MatchKey:      r.MatchKey(),
			Country:       country,
			Locale:        deriveLocale(r),
			Kinds:         inferKinds(r),
			EmailDigest:   digest,
			WeeklySummary: ws,
			CommEmail:     ce,
			LastDigestAt:  r.LastDigestAt,
		})
	}
	return out, nil
}

// digestCountryName is the country a digest names: the display name of an
// ISO code, or the stored value when it is already a name.
func digestCountryName(country string) string {
	country = strings.TrimSpace(country)
	if name := matching.CountryName(country); name != "" {
		return name
	}
	if len(country) > 3 {
		return country
	}
	return ""
}

// primaryCountry picks the first comma-separated entry from
// PreferredCountries; the candidate explicitly chose this during
// onboarding. Empty means "global" — the jobs lister applies no
// country filter.
func primaryCountry(r *domain.CandidateProfile) string {
	// SplitList reads both the comma-separated form and the JSON arrays
	// older onboarding submits stored.
	if parts := domain.SplitList(r.PreferredCountries); len(parts) > 0 {
		return parts[0]
	}
	return ""
}

// deriveLocale falls back to "en" when the profile carries no
// language signal. service_notification uses this to pick the
// template variant.
func deriveLocale(r *domain.CandidateProfile) string {
	if parts := domain.SplitList(r.Languages); len(parts) > 0 {
		return parts[0]
	}
	return "en"
}

// inferKinds derives the candidate's opted-in opportunity kinds from
// existing profile signals. We don't yet store an explicit opt-in
// set on CandidateProfile, so this is a heuristic:
//
//   - If TargetJobTitle is set → "job"
//   - Always include "scholarship" + "tender" + "deal" + "funding"
//     until preferences gain per-kind opt-ins.
//
// Returns nil to signal "use the handler's default fallback" rather
// than an empty slice so the handler can distinguish "no opinion"
// from "explicitly empty".
func inferKinds(r *domain.CandidateProfile) []string {
	kinds := []string{}
	if r.TargetJobTitle != "" {
		kinds = append(kinds, "job")
	}
	// TODO: read explicit per-kind opt-ins once they exist on the
	// candidate row. Until then the digest spans every kind the
	// platform indexes — broader than the matching pipeline but
	// fine for a non-personalised re-engagement email.
	kinds = append(kinds, "scholarship", "tender", "deal", "funding")
	if len(kinds) == 0 {
		return nil
	}
	return kinds
}

// ResolvePlansURL returns plansURL when set, else <publicSiteURL>/pricing/.
// The site host has one source, PUBLIC_SITE_URL (config.go), so there is no
// host fallback here: with neither set the link is empty.
func ResolvePlansURL(plansURL, publicSiteURL string) string {
	if p := strings.TrimSpace(plansURL); p != "" {
		return p
	}
	if site := strings.TrimRight(strings.TrimSpace(publicSiteURL), "/"); site != "" {
		return site + "/pricing/"
	}
	return ""
}
