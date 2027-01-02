package business

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// MatchingClient is the consented talent pool from opportunities-matching
// (GET /_internal/talent, GET /_internal/talent/consent). It calls with this
// service's own token: the HTTP client must be Frame's, which attaches the
// app's OAuth2 token for its requested audiences (they include /matching).
// Matching returns only candidates who opted in to employer discovery.
type MatchingClient struct {
	HTTP    *http.Client
	BaseURL string
}

// maxTalentResponse bounds a matching response body.
const maxTalentResponse = 1 << 20

func (m MatchingClient) get(ctx context.Context, path string, q url.Values, out any) error {
	if m.HTTP == nil || m.BaseURL == "" {
		return fmt.Errorf("%w: matching client not configured", models.ErrUnavailable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(m.BaseURL, "/")+path+"?"+q.Encode(), nil)
	if err != nil {
		return fmt.Errorf("ats: matching request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w: matching: %w", models.ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTalentResponse))
	if err != nil {
		return fmt.Errorf("%w: matching: read: %w", models.ErrUnavailable, err)
	}
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode >= 500:
		return fmt.Errorf("%w: matching answered %d", models.ErrUnavailable, resp.StatusCode)
	default:
		// 401/403: this service is not an allowed talent caller (config).
		return fmt.Errorf("ats: matching %s answered %d", path, resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("ats: matching %s: decode: %w", path, err)
	}
	return nil
}

func (m MatchingClient) ListForJob(ctx context.Context, _, _, _, title, description string, limit int) ([]models.TalentHit, error) {
	var resp struct {
		Talent []struct {
			ProfileID   string  `json:"profile_id"`
			CandidateID string  `json:"candidate_id"`
			Score       float32 `json:"score"`
			Summary     string  `json:"summary"`
		} `json:"talent"`
	}
	q := url.Values{"q": {title + "\n" + trimRunes(description, 4000)}, "limit": {strconv.Itoa(limit)}}
	if err := m.get(ctx, "/_internal/talent", q, &resp); err != nil {
		return nil, err
	}
	out := make([]models.TalentHit, 0, len(resp.Talent))
	for _, t := range resp.Talent {
		if t.ProfileID == "" {
			continue
		}
		out = append(out, models.TalentHit{ProfileID: t.ProfileID, CandidateID: t.CandidateID, Score: t.Score, Summary: t.Summary})
	}
	return out, nil
}

func (m MatchingClient) ConsentedAt(ctx context.Context, profileID string) (*time.Time, error) {
	var resp struct {
		Discoverable bool       `json:"discoverable"`
		Since        *time.Time `json:"since"`
	}
	if err := m.get(ctx, "/_internal/talent/consent", url.Values{"profile_id": {profileID}}, &resp); err != nil {
		return nil, err
	}
	if !resp.Discoverable || resp.Since == nil {
		return nil, nil
	}
	return resp.Since, nil
}

// Portfolio reads a profile's portfolio (GET /_internal/portfolio). Only
// http(s) photo URLs and links pass through, as a second line of defence
// behind matching's own validation.
func (m MatchingClient) Portfolio(ctx context.Context, profileID string) (*models.Portfolio, error) {
	var resp models.Portfolio
	if err := m.get(ctx, "/_internal/portfolio", url.Values{"profile_id": {profileID}}, &resp); err != nil {
		return nil, err
	}
	out := &models.Portfolio{Photos: []models.PortfolioPhoto{}, Work: resp.Work, Links: []models.PortfolioLink{}}
	if out.Work == nil {
		out.Work = []models.PortfolioWork{}
	}
	for _, p := range resp.Photos {
		if isHTTPURL(p.URL) && isHTTPURL(p.ThumbURL) {
			out.Photos = append(out.Photos, p)
		}
	}
	for _, l := range resp.Links {
		if isHTTPURL(l.URL) {
			out.Links = append(out.Links, l)
		}
	}
	return out, nil
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// EmployerStanding reads a workspace's moderation history from matching
// (GET /_internal/employers/standing): confirmed scam flags and removed
// listings among its catalog listings.
func (m MatchingClient) EmployerStanding(ctx context.Context, tenantID, partitionID string) (EmployerStanding, error) {
	var resp struct {
		ConfirmedScamFlags int `json:"confirmed_scam_flags"`
		RemovedListings    int `json:"removed_listings"`
	}
	q := url.Values{"tenant_id": {tenantID}, "partition_id": {partitionID}}
	if err := m.get(ctx, "/_internal/employers/standing", q, &resp); err != nil {
		return EmployerStanding{}, err
	}
	return EmployerStanding{ConfirmedScamFlags: resp.ConfirmedScamFlags, RemovedListings: resp.RemovedListings}, nil
}

// ListingLive asks matching (which reads the catalog) whether the listing
// is on the public board now (GET /_internal/listings/live).
func (m MatchingClient) ListingLive(ctx context.Context, canonicalID string) (bool, error) {
	var resp struct {
		Live bool `json:"live"`
	}
	if err := m.get(ctx, "/_internal/listings/live", url.Values{"id": {canonicalID}}, &resp); err != nil {
		return false, err
	}
	return resp.Live, nil
}
