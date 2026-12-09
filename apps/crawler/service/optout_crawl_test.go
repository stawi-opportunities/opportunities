package service

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/oracleorc"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// countingDoer answers nothing and counts the requests it was asked for.
type countingDoer struct{ n atomic.Int32 }

func (d *countingDoer) Do(*http.Request) (*http.Response, error) {
	d.n.Add(1)
	return nil, http.ErrServerClosed
}

// A source on a site that is on the opt-out list (by domain, or by URL
// prefix on a host shared with other employers) never reaches the network:
// the shared client refuses every URL and the run ends in the opted_out
// wait, with no reconcile.
func TestCrawlRequest_OptedOutSiteNeverFetched(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-opted-out"), frametests.WithNoopDriver())
	defer svc.Stop(ctx)

	for _, base := range []string{
		"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1001",                // by URL prefix, shared pod
		"https://fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1001", // by domain
	} {
		optOuts := crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
			{Kind: crawlpolicy.OptOutURLPrefix, Value: "https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1001"},
			{Kind: crawlpolicy.OptOutURLPrefix, Value: "https://estm.fa.em2.oraclecloud.com/hcmRestApi"},
			{Kind: crawlpolicy.OptOutDomain, Value: "fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com"},
		}))
		doer := &countingDoer{}
		reg := connectors.NewRegistry()
		reg.Register(oracleorc.New(httpx.NewClientFromDoer(doer, "opportunities-bot/2.0 (+https://stawicv.com)").HonourCrawlDelay().WithOptOuts(optOuts)))
		src := &domain.Source{Type: domain.SourceOracleORC, Status: domain.SourceActive, BaseURL: base, Kinds: []string{"job"}}
		src.ID = "src-orc-opted-out"
		runs := &recordingRuns{}
		rec := &recordingReconciler{}
		h := NewCrawlRequestHandler(CrawlRequestDeps{
			Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
			Registry: reg, RunRepo: runs, Reconciler: rec,
		})
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
			RequestID: "req-orc-opted-out", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
		}))
		require.NoError(t, err)
		msg := json.RawMessage(body)
		require.NoError(t, h.Execute(ctx, &msg))

		require.Zero(t, doer.n.Load(), "%s: no request", base)
		require.Equal(t, 1, runs.completes, base)
		require.Equal(t, CodeOptedOut, runs.truncated, base)
		require.Empty(t, rec.calls, base)
	}
}
