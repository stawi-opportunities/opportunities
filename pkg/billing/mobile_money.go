package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/outbound"
)

// MobileMoneyCapability says where mobile money collects right now.
type MobileMoneyCapability interface {
	Localities(ctx context.Context) []MobileMoneyLocality
}

const (
	// mobileMoneyCapabilityTimeout bounds one capability read; it sits on
	// the checkout path, and a failed read only means card in USD.
	mobileMoneyCapabilityTimeout = 3 * time.Second
	// mobileMoneyCapabilityTTL is how long a read is reused.
	mobileMoneyCapabilityTTL = 5 * time.Minute
	// mobileMoneyCapabilityRetry is how long a failed read is not retried.
	mobileMoneyCapabilityRetry = 30 * time.Second
)

// HTTPMobileMoneyCapability reads the mobile money rail's live collection
// capability: the same in-cluster GET /capability the hosted checkout reads
// to decide where it offers mobile money (service-payment
// pkg/collection.Capability, served by service-payment-pawapay and derived
// from pawaPay's live account configuration). checkout.v1
// ListPaymentMethods would answer the same per partition, but this
// service's account holds no service_checkout grant or /checkout audience.
//
// A read is reused for mobileMoneyCapabilityTTL. When a read fails the last
// good answer is kept; with none, mobile money is unavailable, so payers are
// charged in USD by card (fails closed: never a session without a method).
type HTTPMobileMoneyCapability struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu         sync.Mutex
	localities []MobileMoneyLocality
	next       time.Time
}

// NewHTTPMobileMoneyCapability reads the capability at url; nil when url is
// empty (mobile money then counts as unavailable everywhere).
func NewHTTPMobileMoneyCapability(url string) *HTTPMobileMoneyCapability {
	url = strings.TrimSpace(url)
	if url == "" {
		return nil
	}
	return &HTTPMobileMoneyCapability{
		url:    url,
		client: outbound.NewClient(mobileMoneyCapabilityTimeout),
		now:    time.Now,
	}
}

// Localities is where mobile money collects (cached; see the type).
func (c *HTTPMobileMoneyCapability) Localities(ctx context.Context) []MobileMoneyLocality {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Before(c.next) {
		return c.localities
	}
	got, err := c.fetch(ctx)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("billing: mobile money capability unread; keeping the last answer")
		c.next = now.Add(mobileMoneyCapabilityRetry)
		return c.localities
	}
	c.localities, c.next = got, now.Add(mobileMoneyCapabilityTTL)
	return got
}

func (c *HTTPMobileMoneyCapability) fetch(ctx context.Context) ([]MobileMoneyLocality, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, fmt.Errorf("mobile money capability: %w", err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mobile money capability: %w", err)
	}
	defer util.CloseAndLogOnError(ctx, resp.Body, "mobile money capability body")
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mobile money capability: status %d", resp.StatusCode)
	}
	var body struct {
		Localities []MobileMoneyLocality `json:"localities"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("mobile money capability: decode: %w", err)
	}
	return body.Localities, nil
}

// StaticMobileMoney is a fixed capability (tests, local runs).
type StaticMobileMoney []MobileMoneyLocality

// Localities returns the fixed localities.
func (s StaticMobileMoney) Localities(context.Context) []MobileMoneyLocality { return s }
