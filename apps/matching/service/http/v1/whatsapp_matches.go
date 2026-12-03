package v1

import (
	"context"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/whatsappbot"
)

// WhatsAppMatches gives the WhatsApp assistant a seeker's matches through
// LoadFeed, the dashboard's own code: the same free-tier cut, locked count
// and paging, so WhatsApp never shows more than the site.
type WhatsAppMatches struct {
	Deps OpportunitiesDeps
}

// Page implements whatsappbot.Matches.
func (m WhatsAppMatches) Page(ctx context.Context, profileID, cursor string, limit int) (whatsappbot.MatchPage, error) {
	page, err := LoadFeed(ctx, m.Deps, FeedRequest{
		ProfileID: profileID, Filter: matching.FilterMatches, Cursor: cursor, Limit: limit, MinScore: 0.70,
	})
	if err != nil {
		return whatsappbot.MatchPage{}, err
	}
	out := whatsappbot.MatchPage{Next: page.NextCursor, Jobs: make([]whatsappbot.Job, 0, len(page.Items))}
	for i, it := range page.Items {
		if i >= limit {
			// An unpaid shortlist is one page (at least the visible
			// matches); WhatsApp shows the first few, the rest are on the
			// dashboard.
			break
		}
		place := strings.Join(nonEmpty(it.City, it.Region, it.Country), ", ")
		if it.Remote && place == "" {
			place = "Remote"
		}
		out.Jobs = append(out.Jobs, whatsappbot.Job{Title: it.Title, Company: it.Company, Place: place, Slug: it.Slug})
	}
	if page.LockedCount != nil {
		out.Locked = *page.LockedCount
	}
	return out, nil
}

func nonEmpty(vals ...string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
