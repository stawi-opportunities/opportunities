package connectors

import (
	"context"
	"encoding/json"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CheckpointState is the per-page state a connector emits to drive
// resumption. The Cursor is the connector's own serialized state
// (opaque to the crawl handler); PageIdx is informational + drives
// the page counter the operator sees on the trace UI.
type CheckpointState struct {
	Cursor  json.RawMessage `json:"cursor"`
	PageIdx int             `json:"page_idx"`
	LastURL string          `json:"last_url,omitempty"`
}

// CheckpointableIterator is the optional extension a CrawlIterator
// implements to participate in checkpoint persistence. The handler
// type-asserts on this; iterators that don't implement it simply
// don't checkpoint and the source crawls from page 1 on every
// redelivery (current behaviour pre-D1).
type CheckpointableIterator interface {
	Checkpoint() *CheckpointState
}

// ResumableConnector is the optional extension a Connector implements
// to accept a previous checkpoint and resume from it. The handler
// type-asserts on this; connectors that don't implement it ignore
// the checkpoint and start fresh.
//
// The checkpoint may be nil (no prior state) — connectors that DO
// implement this interface should treat a nil cp as "start from
// scratch", identical to the non-resumable Crawl path. The handler
// only invokes CrawlResume when it has a non-stale checkpoint to
// pass in, so connectors don't need to filter stale themselves.
type ResumableConnector interface {
	CrawlResume(ctx context.Context, src domain.Source, cp *CheckpointState) CrawlIterator
}

// ExhaustibleIterator is the optional extension a CrawlIterator implements
// to report, right after Next returned true, that the page it returned was
// the last one. The crawl handler then completes the run when the slice
// budget runs out on that page instead of yielding a continuation, which
// would resume at the final page's checkpoint and fetch it again.
type ExhaustibleIterator interface {
	Exhausted() bool
}

// Exhausted reports whether it knows its last page has been returned.
// Iterators that cannot tell report false (the run yields as before).
func Exhausted(it CrawlIterator) bool {
	e, ok := it.(ExhaustibleIterator)
	return ok && e.Exhausted()
}

// CompletenessReporter is the optional extension a CrawlIterator implements
// to report, once it is exhausted, whether the crawl observed the source's
// whole board: pagination ended naturally and no page, tenant or detail fetch
// was skipped or capped. reason names the truncation when it did not.
// Reconciling a source (deactivating listings it did not observe) is only
// safe after a complete crawl.
type CompletenessReporter interface {
	Completeness() (complete bool, reason string)
}

// NotReported is the reason given for iterators that cannot tell.
const NotReported = "not_reported"

// Incremental is the reason given for a pass that reached the end but
// skipped entries unchanged since the last crawl (sitemap lastmod): it saw
// everything new, so the source's last_seen_at may move, but it did not
// observe the whole board, so it must not drive takedowns.
const Incremental = "incremental"

// Completeness reports whether it observed the whole board. Iterators that do
// not implement CompletenessReporter are never complete (incremental and
// single-page connectors cannot vouch for what they did not fetch).
func Completeness(it CrawlIterator) (bool, string) {
	c, ok := it.(CompletenessReporter)
	if !ok {
		return false, NotReported
	}
	return c.Completeness()
}

// IncrementalReporter is the optional extension a CrawlIterator implements
// to report that the run skipped entries unchanged since the last crawl
// (a sitemap lastmod cutoff), independently of any truncation.
type IncrementalReporter interface {
	Filtered() bool
}

// Filtered reports whether it skipped unchanged entries.
func Filtered(it CrawlIterator) bool {
	r, ok := it.(IncrementalReporter)
	return ok && r.Filtered()
}

// UnusableReporter is the optional extension a CrawlIterator implements to
// name the detail pages of the page just returned that answered but gave
// nothing usable (a challenge or interstitial page, a layout the recipe no
// longer matches). The crawl records them so the reconcile of the pass can
// keep a held listing they match instead of the pass being truncated.
type UnusableReporter interface {
	UnusablePages() []UnusablePage
}

// UnusablePage is a detail page that answered but gave nothing usable.
// NotDetail: the source declares which URLs are job-detail pages
// (recipe list.detail_pattern) and this one is not (a category or
// pagination page the link pattern picked up), so it cannot be a listing.
type UnusablePage struct {
	URL       string
	NotDetail bool
}

// UnusablePages returns the page's unusable detail pages (none when the
// iterator does not report them).
func UnusablePages(it CrawlIterator) []UnusablePage {
	if r, ok := it.(UnusableReporter); ok {
		return r.UnusablePages()
	}
	return nil
}
