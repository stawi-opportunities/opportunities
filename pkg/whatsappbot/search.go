package whatsappbot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// SearchAPI runs the public job search (apps/api GET /api/search): the
// same query parsing, English/Swahili role synonyms and ranking as the
// site's search box. The town is the search's location text (l).
type SearchAPI struct {
	// BaseURL is the api service origin (in-cluster).
	BaseURL string
	// HTTP carries the client-level timeout.
	HTTP *http.Client
}

type searchResponse struct {
	Results []struct {
		Slug         string `json:"slug"`
		Title        string `json:"title"`
		Company      string `json:"company"`
		LocationText string `json:"location_text"`
		Country      string `json:"country"`
	} `json:"results"`
	CursorNext string `json:"cursor_next"`
	HasMore    bool   `json:"has_more"`
}

// Search returns one page of open jobs for query in town ("" anywhere).
func (a SearchAPI) Search(ctx context.Context, query, town, cursor string, limit int) (SearchPage, error) {
	qs := url.Values{}
	qs.Set("q", query)
	if town != "" {
		qs.Set("l", town)
	}
	qs.Set("limit", strconv.Itoa(limit))
	qs.Set("kind", "job")
	if cursor != "" {
		qs.Set("cursor", cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(a.BaseURL, "/")+"/api/search?"+qs.Encode(), nil)
	if err != nil {
		return SearchPage{}, fmt.Errorf("whatsappbot: search request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return SearchPage{}, fmt.Errorf("whatsappbot: search: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return SearchPage{}, fmt.Errorf("whatsappbot: search: status %d", resp.StatusCode)
	}
	var body searchResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return SearchPage{}, fmt.Errorf("whatsappbot: search: decode: %w", err)
	}
	page := SearchPage{Jobs: make([]Job, 0, len(body.Results))}
	for _, r := range body.Results {
		page.Jobs = append(page.Jobs, Job{Title: r.Title, Company: r.Company, Place: r.LocationText, Slug: r.Slug})
	}
	if body.HasMore {
		page.Next = body.CursorNext
	}
	return page, nil
}
