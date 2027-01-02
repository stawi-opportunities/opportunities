//go:build integration

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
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
	"github.com/stawi-opportunities/opportunities/pkg/connectors/oracleorc"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// orcSite serves an Oracle Recruiting Cloud board: three Kenyan requisitions
// and one in Chad, each detail built from the recorded IOM detail.
type orcSite struct {
	mu        sync.Mutex
	detail    map[string]any
	failID    string
	requested []string
	// kenyan, when set, replaces the four rows with this many Kenyan ones.
	kenyan int
}

var orcFinderID = regexp.MustCompile(`Id="([^"]+)"`)

func (s *orcSite) Do(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := func(status int, v any) (*http.Response, error) {
		b, _ := json.Marshal(v)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	finder, _ := url.QueryUnescape(req.URL.RawQuery)
	s.requested = append(s.requested, req.URL.Path)
	switch {
	case strings.HasSuffix(req.URL.Path, "/recruitingCEJobRequisitions"):
		rows := []map[string]any{
			{"Id": "501", "Title": "Finance Officer", "PrimaryLocation": "Nairobi, Kenya", "PrimaryLocationCountry": "KE", "secondaryLocations": []any{}},
			{"Id": "502", "Title": "Shelter Officer", "PrimaryLocation": "N'Djamena, Chad", "PrimaryLocationCountry": "TD", "secondaryLocations": []any{}},
			{"Id": "503", "Title": "Protection Officer", "PrimaryLocation": "Dadaab, Kenya", "PrimaryLocationCountry": "KE", "secondaryLocations": []any{}},
			{"Id": "504", "Title": "Logistics Officer", "PrimaryLocation": "Kakuma, Kenya", "PrimaryLocationCountry": "KE", "secondaryLocations": []any{}},
		}
		if s.kenyan > 0 {
			rows = rows[:0]
			for i := range s.kenyan {
				rows = append(rows, map[string]any{"Id": strconv.Itoa(600 + i), "Title": "Officer", "PrimaryLocation": "Nairobi, Kenya", "PrimaryLocationCountry": "KE", "secondaryLocations": []any{}})
			}
		}
		return reply(200, map[string]any{"items": []any{map[string]any{"TotalJobsCount": len(rows), "requisitionList": rows}}})
	case strings.HasSuffix(req.URL.Path, "/recruitingCEJobRequisitionDetails"):
		id := orcFinderID.FindStringSubmatch(finder)[1]
		if id == s.failID {
			return reply(500, map[string]any{})
		}
		d := map[string]any{}
		for k, v := range s.detail {
			d[k] = v
		}
		d["Id"], d["Title"] = id, "Officer "+id
		return reply(200, map[string]any{"items": []any{d}})
	}
	return reply(404, map[string]any{})
}

// The oracle_orc engine through the crawl handler: every Kenyan requisition
// lands in the ingest queue under its requisition id and career-site apply
// URL, and only a complete pass asks for a reconcile. A failed detail leaves
// the run truncated and the board unreconciled.
func TestCrawlRequest_OracleORCPassAndCompleteness(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &dataguard.Record{}))
	queue := jobqueue.NewProducer(func(context.Context, bool) *gorm.DB { return g }, 1000)
	kinds, err := opportunity.LoadFromDir("../../../definitions/opportunity-kinds")
	require.NoError(t, err)

	raw, err := os.ReadFile("../../../pkg/connectors/oracleorc/testdata/iom-detail.json")
	require.NoError(t, err)
	var rec struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &rec))

	const base = "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_2019"
	cases := []struct {
		name          string
		failID        string
		wantIDs       []string
		wantTruncated string
		wantReconcile bool
	}{
		{name: "complete pass", wantIDs: []string{"501", "503", "504"}, wantReconcile: true},
		{name: "a detail fails", failID: "503", wantIDs: []string{"501", "504"}, wantTruncated: oracleorc.TruncatedDetailFetch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, g.Exec(`TRUNCATE job_ingest_queue, job_ingest_events`).Error)
			cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			cctx, svc := frame.NewServiceWithContext(cctx, frame.WithName("crawl-orc-test"), frametests.WithNoopDriver())
			defer svc.Stop(cctx)

			site := &orcSite{detail: rec.Items[0], failID: tc.failID}
			client := httpx.NewClientFromDoer(site, "opportunities-bot/2.0 (+https://stawicv.com)").HonourCrawlDelay()
			reg := connectors.NewRegistry()
			reg.Register(oracleorc.New(client))

			src := &domain.Source{Type: domain.SourceOracleORC, Status: domain.SourceActive, BaseURL: base,
				Name: "Norwegian Refugee Council", Kinds: []string{"job"}}
			src.ID = "src-orc"
			runs := &recordingRuns{}
			reconciler := &recordingReconciler{}
			h := NewCrawlRequestHandler(CrawlRequestDeps{
				Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry: reg, RunRepo: runs, Reconciler: reconciler, Kinds: kinds,
				IngestQueue: queue, Unobserved: &recordingUnobserved{},
			})
			body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID: "req-orc", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
			}))
			require.NoError(t, err)
			msg := json.RawMessage(body)
			require.NoError(t, h.Execute(cctx, &msg))

			var payloads []string
			require.NoError(t, g.Raw(`SELECT payload::text FROM job_ingest_queue`).Scan(&payloads).Error)
			var ids []string
			for _, p := range payloads {
				var env eventsv1.Envelope[eventsv1.VariantIngestedV1]
				require.NoError(t, json.Unmarshal([]byte(p), &env))
				ids = append(ids, env.Payload.ExternalID)
				require.Equal(t, base+"/job/"+env.Payload.ExternalID, env.Payload.ApplyURL)
				require.Equal(t, src.ID, env.Payload.SourceID)
			}
			sort.Strings(ids)
			require.Equal(t, tc.wantIDs, ids)

			require.Equal(t, 1, runs.completes)
			require.Equal(t, tc.wantTruncated, runs.truncated)
			if tc.wantReconcile {
				require.Len(t, reconciler.calls, 1)
			} else {
				require.Empty(t, reconciler.calls)
			}
			site.mu.Lock()
			require.Contains(t, site.requested, "/robots.txt", "robots.txt is consulted")
			site.mu.Unlock()
		})
	}
}

// slicedRuns resumes each slice from the cursor the previous one persisted,
// as the crawl_runs row does.
type slicedRuns struct{ *recordingRuns }

func (r slicedRuns) Progress(_ context.Context, _, _ string, cursor json.RawMessage, _ int, _ string, _ time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.startCursor = append(json.RawMessage(nil), cursor...)
	return nil
}

// A pass spread over several one-page slices resumes from the persisted
// cursor: every requisition is enqueued once, the list is read once, and
// the run completes, reconciling only when no slice lost a detail.
func TestCrawlRequest_OracleORCPassAcrossSlices(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &dataguard.Record{}))
	queue := jobqueue.NewProducer(func(context.Context, bool) *gorm.DB { return g }, 1000)
	kinds, err := opportunity.LoadFromDir("../../../definitions/opportunity-kinds")
	require.NoError(t, err)
	raw, err := os.ReadFile("../../../pkg/connectors/oracleorc/testdata/iom-detail.json")
	require.NoError(t, err)
	var rec struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &rec))

	const base = "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_2019"
	for _, tc := range []struct {
		name          string
		failID        string
		wantQueued    int
		wantTruncated string
	}{
		{name: "clean", wantQueued: 25},
		{name: "a detail fails in a later slice", failID: "622", wantQueued: 24, wantTruncated: oracleorc.TruncatedDetailFetch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, g.Exec(`TRUNCATE job_ingest_queue, job_ingest_events`).Error)
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			cctx, svc := frame.NewServiceWithContext(cctx, frame.WithName("crawl-orc-slices"), frametests.WithNoopDriver())
			defer svc.Stop(cctx)

			site := &orcSite{detail: rec.Items[0], failID: tc.failID, kenyan: 25}
			reg := connectors.NewRegistry()
			reg.Register(oracleorc.New(httpx.NewClientFromDoer(site, "opportunities-bot/2.0 (+https://stawicv.com)").HonourCrawlDelay()))
			src := &domain.Source{Type: domain.SourceOracleORC, Status: domain.SourceActive, BaseURL: base,
				Name: "Norwegian Refugee Council", Kinds: []string{"job"}}
			src.ID = "src-orc-slices"
			runs := slicedRuns{&recordingRuns{}}
			reconciler := &recordingReconciler{}
			h := NewCrawlRequestHandler(CrawlRequestDeps{
				Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry: reg, RunRepo: runs, Reconciler: reconciler, Kinds: kinds,
				IngestQueue: queue, Unobserved: &recordingUnobserved{}, SliceMaxPages: 1,
			})
			for slice := 0; slice < 10 && runs.completes == 0; slice++ {
				body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
					RequestID: "req-orc-slices", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
				}))
				require.NoError(t, err)
				msg := json.RawMessage(body)
				require.NoError(t, h.Execute(cctx, &msg))
			}
			require.Equal(t, 1, runs.completes)
			require.Equal(t, 2, runs.yields, "25 requisitions: three slices of up to ten")
			require.Equal(t, tc.wantTruncated, runs.truncated)

			var n int64
			require.NoError(t, g.Raw(`SELECT count(*) FROM job_ingest_queue`).Scan(&n).Error)
			require.EqualValues(t, tc.wantQueued, n)
			lists := 0
			site.mu.Lock()
			for _, p := range site.requested {
				if strings.HasSuffix(p, "/recruitingCEJobRequisitions") {
					lists++
				}
			}
			site.mu.Unlock()
			require.Equal(t, 1, lists, "the list is read once per pass")
			if tc.wantTruncated == "" {
				require.Len(t, reconciler.calls, 1)
			} else {
				require.Empty(t, reconciler.calls)
			}
		})
	}
}
