// Package smartrecruiters implements a Connector for SmartRecruiters job boards.
package smartrecruiters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	connectors "github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// The Posting API (GET /v1/companies/{id}/postings) pages by offset and limit
// and reports totalFound. It serves at most 100 postings per page: a larger
// limit is clamped to 100, and an absent one defaults to 100.
const (
	pageSize = 100
	// maxPages is a safety cap of 20,000 postings per pass.
	maxPages = 200
)

// Connector crawls SmartRecruiters-hosted job boards.
type Connector struct {
	client  *httpx.Client
	limiter *httpx.HostLimiter
}

// Option configures a Connector.
type Option func(*Connector)

// WithHostLimiter paces page requests through the crawler's shared per-host
// limiter (every company board is on the same API host).
func WithHostLimiter(l *httpx.HostLimiter) Option {
	return func(c *Connector) { c.limiter = l }
}

var _ connectors.ResumableConnector = (*Connector)(nil)

// New creates a SmartRecruiters Connector using the provided HTTP client.
func New(client *httpx.Client, opts ...Option) *Connector {
	c := &Connector{client: client}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Type returns the SourceType this connector handles.
func (c *Connector) Type() domain.SourceType { return domain.SourceSmartRecruitersAPI }

// Crawl pages through every posting of the source's company.
func (c *Connector) Crawl(_ context.Context, src domain.Source) connectors.CrawlIterator {
	return &iterator{client: c.client, limiter: c.limiter, src: src}
}

// CrawlResume continues a crawl from a checkpoint produced by the iterator.
func (c *Connector) CrawlResume(_ context.Context, src domain.Source, cp *connectors.CheckpointState) connectors.CrawlIterator {
	it := &iterator{client: c.client, limiter: c.limiter, src: src}
	if cp != nil && len(cp.Cursor) > 0 {
		var cur cursor
		if err := json.Unmarshal(cp.Cursor, &cur); err == nil && cur.Offset > 0 {
			it.offset, it.pages = cur.Offset, cur.Offset/pageSize
		}
	}
	return it
}

type cursor struct {
	Offset int `json:"offset"`
}

type postingsPage struct {
	Offset     int `json:"offset"`
	Limit      int `json:"limit"`
	TotalFound int `json:"totalFound"`
	Content    []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Location struct {
			City    string `json:"city"`
			Country string `json:"country"`
		} `json:"location"`
		Department struct {
			Label string `json:"label"`
		} `json:"department"`
	} `json:"content"`
}

// iterator yields one API page (up to 100 postings) per Next.
type iterator struct {
	client  *httpx.Client
	limiter *httpx.HostLimiter
	src     domain.Source

	offset int // offset of the next page to fetch
	pages  int
	done   bool

	items  []domain.ExternalOpportunity
	raw    []byte
	status int
	err    error
}

var (
	_ connectors.CheckpointableIterator = (*iterator)(nil)
	_ connectors.ExhaustibleIterator    = (*iterator)(nil)
)

func (it *iterator) Next(ctx context.Context) bool {
	if it.done || it.err != nil {
		return false
	}
	q := url.Values{}
	q.Set("limit", strconv.Itoa(pageSize))
	q.Set("offset", strconv.Itoa(it.offset))
	u := strings.TrimSuffix(it.src.BaseURL, "/") + "/postings?" + q.Encode()

	if err := it.limiter.Wait(ctx, u, 0); err != nil {
		it.err = err
		return false
	}
	body, status, err := it.client.Get(httpx.WithHostLimit(ctx, it.limiter, 0), u, nil)
	it.raw, it.status, it.items = body, status, nil
	if err != nil {
		it.err = err
		return false
	}
	if status < 200 || status >= 300 {
		it.err = fmt.Errorf("smartrecruiters postings %s returned status %d", u, status)
		return false
	}
	var page postingsPage
	if err := json.Unmarshal(body, &page); err != nil {
		it.err = fmt.Errorf("decode smartrecruiters payload: %w", err)
		return false
	}
	it.items = make([]domain.ExternalOpportunity, 0, len(page.Content))
	for _, job := range page.Content {
		anchor := &domain.Location{City: job.Location.City, Country: job.Location.Country}
		if anchor.IsZero() {
			anchor = nil
		}
		it.items = append(it.items, domain.ExternalOpportunity{
			Kind:           "job",
			ExternalID:     job.ID,
			SourceURL:      it.src.BaseURL,
			ApplyURL:       it.src.BaseURL + "/" + job.ID,
			Title:          job.Name,
			IssuingEntity:  job.Department.Label,
			LocationText:   strings.TrimSpace(job.Location.City + ", " + job.Location.Country),
			AnchorLocation: anchor,
		})
	}
	it.offset += len(page.Content)
	it.pages++
	if len(page.Content) == 0 || it.offset >= page.TotalFound || it.pages >= maxPages {
		it.done = true
	}
	return true
}

// Checkpoint is the offset of the next page.
func (it *iterator) Checkpoint() *connectors.CheckpointState {
	b, err := json.Marshal(cursor{Offset: it.offset})
	if err != nil {
		return nil
	}
	return &connectors.CheckpointState{Cursor: b, PageIdx: it.pages}
}

// Exhausted reports that the last page was returned.
func (it *iterator) Exhausted() bool { return it.done && it.err == nil }

func (it *iterator) Items() []domain.ExternalOpportunity { return it.items }
func (it *iterator) RawPayload() []byte                  { return it.raw }
func (it *iterator) HTTPStatus() int                     { return it.status }
func (it *iterator) Err() error                          { return it.err }
func (it *iterator) Cursor() json.RawMessage             { return nil }
func (it *iterator) Content() *content.Extracted         { return nil }
