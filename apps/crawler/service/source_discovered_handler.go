package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/lib/pq"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// DiscoveredByCrawlLink marks a source minted from a link on a crawled page.
const DiscoveredByCrawlLink = "crawl_link"

// SourceInserter is the narrow slice of SourceRepository used by the
// source-discovered handler. A re-discovered domain never changes the
// existing source (operator edits, kinds and name survive).
type SourceInserter interface {
	GetByID(ctx context.Context, id string) (*domain.Source, error)
	InsertIfAbsent(ctx context.Context, src *domain.Source) (bool, error)
}

// SourceDiscoveredHandler consumes sources.discovered.v1 and upserts
// the target URL as a `generic-html` source. The blocklist and self-domain
// filter are applied to one URL per event.
type SourceDiscoveredHandler struct {
	repo SourceInserter
	reg  *opportunity.Registry
	// optOuts: a site on the owner-managed opt-out list is not registered.
	optOuts crawlpolicy.OptOuts
}

// NewSourceDiscoveredHandler wires the handler. reg is required so the
// handler can validate the kinds it declares on every newly registered
// source (Phase 4.1 — generic-HTML discoveries default to ["job"], but
// the validator catches a stale registry that no longer recognises that
// kind).
func NewSourceDiscoveredHandler(repo SourceInserter, reg *opportunity.Registry) *SourceDiscoveredHandler {
	return &SourceDiscoveredHandler{repo: repo, reg: reg}
}

// WithOptOuts makes the handler skip discoveries on a site on the opt-out
// list. Returns the receiver for chaining.
func (h *SourceDiscoveredHandler) WithOptOuts(src crawlpolicy.OptOuts) *SourceDiscoveredHandler {
	h.optOuts = src
	return h
}

// Name implements frame.EventI.
func (h *SourceDiscoveredHandler) Name() string { return eventsv1.TopicSourcesDiscovered }

// PayloadType yields a raw message for typed decode inside Execute.
func (h *SourceDiscoveredHandler) PayloadType() any {
	var raw json.RawMessage
	return &raw
}

// Validate ensures we have a parseable envelope.
func (h *SourceDiscoveredHandler) Validate(_ context.Context, payload any) error {
	raw, ok := payload.(*json.RawMessage)
	if !ok || raw == nil || len(*raw) == 0 {
		return errors.New("source-discovered: empty payload")
	}
	return nil
}

// Execute upserts the discovered URL as a new source, unless the URL
// resolves to the same domain as the origin source or is on the
// block list.
func (h *SourceDiscoveredHandler) Execute(ctx context.Context, payload any) error {
	raw, ok := payload.(*json.RawMessage)
	if !ok || raw == nil {
		return errors.New("source-discovered: wrong payload type")
	}
	var env eventsv1.Envelope[eventsv1.SourceDiscoveredV1]
	if err := json.Unmarshal(*raw, &env); err != nil {
		return fmt.Errorf("source-discovered: decode: %w", err)
	}
	p := env.Payload

	log := util.Log(ctx).WithField("origin_id", p.SourceID).WithField("url", p.DiscoveredURL)

	origin, err := h.repo.GetByID(ctx, p.SourceID)
	if err != nil {
		return fmt.Errorf("source-discovered: GetByID: %w", err)
	}
	if origin == nil {
		log.Warn("source-discovered: origin source missing; dropping")
		return nil
	}
	// Only accept discoveries from origins the operator has already
	// approved. Seeded sources (Status=SourceActive at boot) qualify;
	// degraded ones still do because they were once approved and are
	// transiently unhealthy. Everything else — pending, verifying,
	// verified-but-not-approved, paused, blocked, disabled, rejected —
	// is held back: we don't want a half-trusted page to mint more
	// half-trusted sources.
	//
	// In practice the scheduler already gates crawl requests on the
	// same (active|degraded) predicate, so this branch only ever fires
	// if an out-of-band call (manual crawl trigger, replay) routed a
	// page through an unapproved origin. Keeping the check here makes
	// that exfiltration impossible by construction.
	if origin.Status != domain.SourceActive && origin.Status != domain.SourceDegraded {
		log.WithField("origin_status", origin.Status).
			Debug("source-discovered: origin not approved; dropping")
		return nil
	}

	target, err := url.Parse(p.DiscoveredURL)
	if err != nil || target.Host == "" {
		log.Debug("source-discovered: unparseable URL")
		return nil
	}
	host := strings.ToLower(strings.TrimPrefix(target.Hostname(), "www."))

	originHost := ""
	if ou, perr := url.Parse(origin.BaseURL); perr == nil {
		originHost = strings.ToLower(strings.TrimPrefix(ou.Hostname(), "www."))
	}
	if host == originHost {
		return nil
	}

	if isBlockedHost(host) || sourceverify.IsBlockedURL(p.DiscoveredURL) {
		return nil
	}
	// The opt-out list is checked on the full URL: an entry may name one
	// employer's site on a host shared with others (a URL prefix). An
	// unreadable list fails the event, so it is redelivered.
	switch err := crawlpolicy.CheckOptOut(ctx, h.optOuts, p.DiscoveredURL); {
	case errors.Is(err, crawlpolicy.ErrOptedOut):
		return nil
	case err != nil:
		return fmt.Errorf("source-discovered: %w", err)
	}

	// Multi-tenant ATS platforms (Greenhouse, Lever, Ashby) are each owned by a
	// single aggregate source that crawls every board. Drop discoveries of
	// individual boards on these hosts — minting a per-company source here would
	// create a connector-less row that errors "connector not registered" on every
	// dispatch (the connectors were migrated to recipes). The aggregate already
	// covers the platform; its tenant list grows via cmd/ats-tenants.
	if isManagedATSHost(host) {
		log.Debug("source-discovered: managed ATS host owned by an aggregate; dropping individual board")
		return nil
	}

	// Prefer structured types: hosted ATS boards map to their connectors;
	// everything else is schema_org (JSON-LD extract, no AI stubs). generic_html
	// is reserved for operator-curated HTML sources with recipes.
	srcType := domain.SourceSchemaOrg
	baseURL := fmt.Sprintf("%s://%s", target.Scheme, target.Host)
	if t, atsURL, ok := classifyATS(target); ok {
		srcType, baseURL = t, atsURL
	}
	// Discovered sources are generic-HTML pages whose true kind mix is
	// unknown until the classifier runs over their content. We declare
	// "job" as a conservative default — it covers every connector wired
	// today; once kind YAML for tender/scholarship/etc lands and the
	// classifier is wired, ops can widen this on a per-domain basis.
	kinds := []string{"job"}
	if h.reg != nil {
		for _, k := range kinds {
			if _, ok := h.reg.Lookup(k); !ok {
				return fmt.Errorf("source-discovered: declared kind %q is not in registry (known: %v)",
					k, h.reg.Known())
			}
		}
	}

	// Discovered sources land in SourcePending. They become eligible for
	// crawling only after passing source-level verification AND being
	// approved (manually by an operator, or automatically when
	// AutoApprove=true). Direct "discovered → active" promotion is not allowed:
	// every new domain now goes through the same lifecycle as an
	// operator-created source, except AutoApprove defaults to false so
	// a real human reviews the verification report before it starts
	// burning crawl budget.
	newSrc := &domain.Source{
		Type:                     srcType,
		BaseURL:                  baseURL,
		Country:                  p.Country,
		Status:                   domain.SourcePending,
		Priority:                 domain.PriorityNormal,
		CrawlIntervalSec:         7200,
		HealthScore:              1.0,
		Config:                   "{}",
		Kinds:                    pq.StringArray(kinds),
		RequiredAttributesByKind: map[string][]string{},
		AutoApprove:              false,
		DiscoveredBy:             DiscoveredByCrawlLink,
		DiscoveryReview:          domain.DiscoveryReviewPending,
	}
	inserted, err := h.repo.InsertIfAbsent(ctx, newSrc)
	if err != nil {
		return fmt.Errorf("source-discovered: insert %s: %w", baseURL, err)
	}
	if !inserted {
		log.Debug("source-discovered: source already known")
		return nil
	}
	log.Info("source-discovered: registered new source")

	// TODO(source-admin): kick off async verification here once the
	// crawler boot wires a sourceverify.Dispatcher. The synchronous
	// admin POST /admin/sources/{id}/verify on apps/api covers the
	// operator-driven path; auto-verify-on-discovery is purely a UX
	// nicety so the operator's first review of a discovered source
	// already shows a populated VerificationReport.
	return nil
}

// isBlockedHost is a thin wrapper around sourceverify.IsBlockedHost so
// existing call sites keep working unchanged.
func isBlockedHost(host string) bool {
	return sourceverify.IsBlockedHost(host)
}
