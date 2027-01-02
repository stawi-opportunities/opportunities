//go:build integration

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/pdfadverts"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// knhSite serves Kenyatta National Hospital's careers page and its recorded
// advert PDF, with the robots.txt the test sets.
type knhSite struct {
	mu        sync.Mutex
	robots    string
	index     []byte
	advert    []byte
	requested []string
}

func (s *knhSite) Do(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requested = append(s.requested, req.URL.Path)
	reply := func(status int, body []byte, ctype string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {ctype}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	switch req.URL.Path {
	case "/robots.txt":
		if s.robots == "" {
			return reply(http.StatusNotFound, nil, "text/plain")
		}
		return reply(http.StatusOK, []byte(s.robots), "text/plain")
	case "/index.php/careers/":
		return reply(http.StatusOK, s.index, "text/html")
	case "/wp-content/uploads/2026/08/READVERTISEMENT-MEDICAL-SPECIALISTS-INDENT-July-2026.pdf":
		return reply(http.StatusOK, s.advert, "application/pdf")
	}
	return reply(http.StatusNotFound, nil, "text/html")
}

// The pdf_adverts engine through the crawl handler: each open post of the
// advert lands in the ingest queue under its lineage key, through robots.txt,
// and the pass is a window (feed_window), never reconciled. A robots.txt
// that closes the site ends the run waiting, with nothing fetched past it.
func TestCrawlRequest_PDFAdvertsPass(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &dataguard.Record{}))
	queue := jobqueue.NewProducer(func(context.Context, bool) *gorm.DB { return g }, 1000)
	kinds, err := opportunity.LoadFromDir("../../../definitions/opportunity-kinds")
	require.NoError(t, err)
	index, err := os.ReadFile("../../../pkg/connectors/pdfadverts/testdata/knh-careers.html")
	require.NoError(t, err)
	advert, err := os.ReadFile("../../../pkg/connectors/pdfadverts/testdata/knh-medical-specialists-2026-08.pdf")
	require.NoError(t, err)

	const base = "https://knh.or.ke/index.php/careers/"
	const doc = "https://knh.or.ke/wp-content/uploads/2026/08/READVERTISEMENT-MEDICAL-SPECIALISTS-INDENT-July-2026.pdf"
	cases := []struct {
		name          string
		robots        string
		wantQueued    int
		wantTruncated string
		wantAdvert    bool
	}{
		{name: "open advert", wantQueued: 8, wantTruncated: pdfadverts.TruncatedFeedWindow, wantAdvert: true},
		{name: "robots.txt disallowing the site does not gate it", robots: "User-agent: *\nDisallow: /\n", wantQueued: 8, wantTruncated: pdfadverts.TruncatedFeedWindow, wantAdvert: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, g.Exec(`TRUNCATE job_ingest_queue, job_ingest_events`).Error)
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			cctx, svc := frame.NewServiceWithContext(cctx, frame.WithName("crawl-pdf-adverts-test"), frametests.WithNoopDriver())
			defer svc.Stop(cctx)

			site := &knhSite{robots: tc.robots, index: index, advert: advert}
			client := httpx.NewClientFromDoer(site, "opportunities-bot/2.0 (+https://stawicv.com)").HonourCrawlDelay()
			// Before the advert's closing date (7 September 2026).
			conn, err := pdfadverts.New(client, pdfadverts.WithClock(func() time.Time { return time.Date(2026, 8, 20, 6, 0, 0, 0, time.UTC) }))
			require.NoError(t, err)
			reg := connectors.NewRegistry()
			reg.Register(conn)

			src := &domain.Source{Type: domain.SourcePDFAdverts, Status: domain.SourceActive, BaseURL: base,
				Name: "Kenyatta National Hospital", Country: "KE", Kinds: []string{"job"}}
			src.ID = "src-knh"
			runs := &recordingRuns{}
			reconciler := &recordingReconciler{}
			h := NewCrawlRequestHandler(CrawlRequestDeps{
				Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry: reg, RunRepo: runs, Reconciler: reconciler, Kinds: kinds,
				IngestQueue: queue, Unobserved: &recordingUnobserved{},
			})
			body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID: "req-knh", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
			}))
			require.NoError(t, err)
			msg := json.RawMessage(body)
			require.NoError(t, h.Execute(cctx, &msg))

			var payloads []string
			require.NoError(t, g.Raw(`SELECT payload::text FROM job_ingest_queue`).Scan(&payloads).Error)
			require.Len(t, payloads, tc.wantQueued)
			var ids []string
			for _, p := range payloads {
				var env eventsv1.Envelope[eventsv1.VariantIngestedV1]
				require.NoError(t, json.Unmarshal([]byte(p), &env))
				ids = append(ids, env.Payload.ExternalID)
				require.True(t, strings.HasPrefix(env.Payload.ApplyURL, doc+"#page="), env.Payload.ApplyURL)
				require.Equal(t, "Kenyatta National Hospital", env.Payload.IssuingEntity)
				require.Equal(t, "KE", env.Payload.AnchorCountry)
				require.Equal(t, "2026-09-07T20:59:00Z", env.Payload.Attributes["deadline"])
				require.Contains(t, env.Payload.Attributes["categories"], "healthcare")
				require.NotEmpty(t, env.Payload.HowToApply)
			}
			sort.Strings(ids)
			if tc.wantQueued > 0 {
				require.Equal(t, "knh:CHIEF-MEDICAL-SPECIALIST-18-August-2026:1", ids[0])
			}

			require.Equal(t, 1, runs.completes)
			require.Equal(t, tc.wantTruncated, runs.truncated)
			require.Empty(t, reconciler.calls, "a window pass never takes listings down")
			site.mu.Lock()
			require.Contains(t, site.requested, "/robots.txt", "robots.txt is consulted")
			require.Equal(t, tc.wantAdvert, contains(site.requested, "/wp-content/uploads/2026/08/READVERTISEMENT-MEDICAL-SPECIALISTS-INDENT-July-2026.pdf"))
			site.mu.Unlock()
		})
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
