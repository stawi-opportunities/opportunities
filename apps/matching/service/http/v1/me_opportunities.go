package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// OpportunityFeedStore is the read surface the handler depends on —
// defined here instead of importing matching.Store directly so tests
// can pass an in-memory fake without spinning a real DB.
type OpportunityFeedStore interface {
	ListOpportunitiesForCandidate(ctx context.Context, p matching.ListOpportunitiesParams) (matching.ListOpportunitiesPage, error)
}

type OpportunitiesDeps struct {
	Store OpportunityFeedStore
	// FreeTier limits what an unpaid candidate sees (nil fails closed:
	// everyone gets the free tier).
	FreeTier *freetier.Gate
}

type feedItemDTO struct {
	// MatchID is present when this row is (or joins) a candidate_matches row.
	// Clients use it for dismiss; omit when empty.
	MatchID       string  `json:"match_id,omitempty"`
	OpportunityID string  `json:"opportunity_id"`
	ApplyURL      string  `json:"apply_url,omitempty"`
	Score         float64 `json:"score,omitempty"`
	// Reason is the one-line "why this matches" for a scored match.
	Reason string `json:"reason,omitempty"`
	// FitExplanation is the structured qualification explanation for a
	// matched opportunity (requirements met with evidence, hard/soft gaps,
	// why-now reason and summary). Backwards-compatible addition; omitted
	// when no explanation was persisted for the match.
	FitExplanation *matching.FitExplanation `json:"fit_explanation,omitempty"`
	Starred        bool                     `json:"starred"`
	Application    *applicationSummaryDTO   `json:"application,omitempty"`
	CreatedAt      time.Time                `json:"created_at"`
	// Card enrichment from opportunities join (avoids public slug lookup by id).
	Slug          string     `json:"slug,omitempty"`
	Title         string     `json:"title,omitempty"`
	Kind          string     `json:"kind,omitempty"`
	Company       string     `json:"company,omitempty"`
	Country       string     `json:"country,omitempty"`
	Region        string     `json:"region,omitempty"`
	City          string     `json:"city,omitempty"`
	Remote        bool       `json:"remote,omitempty"`
	PostedAt      *time.Time `json:"posted_at,omitempty"`
	Deadline      *time.Time `json:"deadline,omitempty"`
	SalaryMin     *float64   `json:"salary_min,omitempty"`
	SalaryMax     *float64   `json:"salary_max,omitempty"`
	Currency      string     `json:"currency,omitempty"`
	HasHowToApply bool       `json:"has_how_to_apply,omitempty"`
	// Ended: a saved or applied job that has closed. It carries no match,
	// score or way to apply.
	Ended bool `json:"ended,omitempty"`
}

type applicationSummaryDTO struct {
	Status      string    `json:"status"`
	AppliedAt   time.Time `json:"applied_at"`
	LastEventAt time.Time `json:"last_event_at"`
	Method      string    `json:"method"`
	// Stage is where it stands: the seeker's own stage, else what the
	// platform status says, else applied.
	Stage string `json:"stage"`
	// Channel is how they applied: online, phone or in_person.
	Channel string `json:"channel,omitempty"`
}

type feedPageDTO struct {
	Items      []feedItemDTO `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
	// LockedCount is set for an unpaid candidate on the matches and all
	// feeds: how many further matches exist, never which.
	LockedCount *int `json:"locked_count,omitempty"`
}

// OpportunitiesHandler serves GET /me/opportunities — the dashboard's
// unified feed.
func OpportunitiesHandler(deps OpportunitiesDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		candidateID := httpmw.CandidateFromContext(ctx)

		filter := parseFilter(r.URL.Query().Get("filter"))
		// Matches shortlist: smaller pages, always ranked by fit score.
		limit := 20
		if filter == matching.FilterMatches {
			limit = 15
		}
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		// Quality floor for scored matches only (ignored for other filters).
		// Clients may raise min_score to tighten the shortlist; never below 0.70.
		var minScore float64
		if filter == matching.FilterMatches {
			minScore = 0.70
			if raw := r.URL.Query().Get("min_score"); raw != "" {
				if v, err := strconv.ParseFloat(raw, 64); err == nil {
					minScore = v
				}
			}
			if minScore < 0.70 {
				minScore = 0.70
			}
			if minScore > 1 {
				minScore = 1
			}
		}

		out, err := LoadFeed(ctx, deps, FeedRequest{
			ProfileID: candidateID, Filter: filter, Cursor: r.URL.Query().Get("cursor"), Limit: limit, MinScore: minScore,
		})
		switch {
		case errors.Is(err, errTierLookup):
			log.WithError(err).WithField("candidate_id", candidateID).Error("me/opportunities: free tier lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "tier_lookup_failed", "could not load your plan")
			return
		case err != nil:
			log.WithError(err).WithField("candidate_id", candidateID).WithField("filter", string(filter)).
				Error("me/opportunities: list failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "feed_lookup_failed", "could not load opportunities feed")
			return
		}

		if filter == matching.FilterMatches {
			// Denominator of the match feedback rate.
			telemetry.RecordShortlistItemsServed(len(out.Items))
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// errTierLookup marks a failed free-tier lookup (the plan, not the feed).
var errTierLookup = errors.New("free tier lookup failed")

// FeedRequest is one page of a candidate's feed.
type FeedRequest struct {
	// ProfileID is the platform profile id (the feed's candidate key).
	ProfileID string
	Filter    matching.FeedFilter
	Cursor    string
	Limit     int
	// MinScore is the scored-match floor (matches filter only).
	MinScore float64
}

// FeedPage is one page of the feed as the dashboard receives it.
type FeedPage = feedPageDTO

// FeedItem is one row of a FeedPage.
type FeedItem = feedItemDTO

// LoadFeed builds one feed page with the candidate's free-tier view
// applied: the dashboard (GET /me/opportunities) and the WhatsApp
// assistant both read matches through it, so neither can show more than
// the plan allows.
func LoadFeed(ctx context.Context, deps OpportunitiesDeps, req FeedRequest) (FeedPage, error) {
	view, err := deps.FreeTier.View(ctx, req.ProfileID, req.ProfileID)
	if err != nil {
		return FeedPage{}, fmt.Errorf("%w: %w", errTierLookup, err)
	}

	params := matching.ListOpportunitiesParams{
		CandidateID: req.ProfileID,
		Filter:      req.Filter,
		Cursor:      req.Cursor,
		Limit:       req.Limit,
		MinScore:    req.MinScore,
	}
	if !view.Paid {
		// Locked matches never reach this handler, and cursors carry no
		// score; the unlocked shortlist is one page.
		params.Free, params.Unlocked = true, view.Unlocked()
		if req.Filter == matching.FilterMatches {
			// The shortlist floor (MATCHING_MIN_SCORE) decided what is
			// unlocked; a higher feed floor would hide unlocked rows.
			params.MinScore = view.MinScore
			params.Cursor = ""
			if params.Limit < view.Limits.VisibleMatches {
				params.Limit = view.Limits.VisibleMatches
			}
		}
	}
	page, err := deps.Store.ListOpportunitiesForCandidate(ctx, params)
	if err != nil {
		return FeedPage{}, fmt.Errorf("feed: list: %w", err)
	}

	out := feedPageDTO{
		Items:      make([]feedItemDTO, 0, len(page.Items)),
		NextCursor: page.NextCursor,
	}
	for _, it := range page.Items {
		if !freeFeedKeep(&it, view, req.Filter) {
			continue
		}
		dto := feedItemDTO{
			MatchID:        it.MatchID,
			OpportunityID:  it.OpportunityID,
			ApplyURL:       it.ApplyURL,
			Score:          it.Score,
			Reason:         it.Reason,
			FitExplanation: it.FitExplanation,
			Starred:        it.Starred,
			CreatedAt:      it.CreatedAt,
			Slug:           it.Slug,
			Title:          it.Title,
			Kind:           it.Kind,
			Company:        it.IssuingEntity,
			Country:        it.Country,
			Region:         it.Region,
			City:           it.City,
			Remote:         it.Remote,
			PostedAt:       it.PostedAt,
			Deadline:       it.Deadline,
			SalaryMin:      it.AmountMin,
			SalaryMax:      it.AmountMax,
			Currency:       it.Currency,
			HasHowToApply:  it.HasHowToApply,
		}
		if it.Application != nil {
			dto.Application = &applicationSummaryDTO{
				Status:      it.Application.Status,
				AppliedAt:   it.Application.AppliedAt,
				LastEventAt: it.Application.LastEventAt,
				Method:      it.Application.Method,
				Stage:       string(applications.DisplayStage(it.Application.Stage, applications.Status(it.Application.Status))),
				Channel:     it.Application.Channel,
			}
		}
		if it.Ended {
			dto.Ended = true
			dto.MatchID, dto.Reason, dto.Score = "", "", 0
			dto.FitExplanation = nil
			dto.ApplyURL, dto.HasHowToApply = "", false
		} else if it.MatchID != "" {
			// Every visible match shows why it fits; locked saved/applied
			// rows had their match link (and reason) cleared above.
			dto.Reason = matching.MatchReason(dto.Reason, dto.FitExplanation)
		}
		if !view.ShowFitScore() {
			dto.Score = 0
		}
		if !view.ShowDirectApply() {
			dto.ApplyURL = ""
		}
		out.Items = append(out.Items, dto)
	}
	if !view.Paid && (req.Filter == matching.FilterMatches || req.Filter == matching.FilterAll) {
		locked := view.LockedCount
		out.LockedCount = &locked
		if req.Filter == matching.FilterMatches {
			// Every unlocked match ranks on the first page; later pages
			// would hold only locked ones.
			out.NextCursor = ""
		}
	}

	return out, nil
}

// freeFeedKeep applies the free shortlist to one feed row. On the matches
// feed only unlocked matches stay. Elsewhere a row that is there only for a
// locked match is dropped, and a saved or applied row stays but loses its
// link to a locked match.
func freeFeedKeep(it *matching.OpportunityFeedItem, view freetier.View, filter matching.FeedFilter) bool {
	if view.Allows(it.OpportunityID) {
		return true
	}
	if filter == matching.FilterMatches {
		return false
	}
	if it.MatchID == "" {
		return true
	}
	if !it.Starred && it.Application == nil {
		return false
	}
	it.MatchID = ""
	it.Reason = "" // a locked match says nothing about why it matched
	it.FitExplanation = nil
	return true
}

func parseFilter(s string) matching.FeedFilter {
	switch s {
	case string(matching.FilterMatches):
		return matching.FilterMatches
	case string(matching.FilterStarred):
		return matching.FilterStarred
	case string(matching.FilterApplied):
		return matching.FilterApplied
	default: // empty or unknown
		return matching.FilterAll
	}
}
