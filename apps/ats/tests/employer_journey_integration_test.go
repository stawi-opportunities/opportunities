//go:build integration

package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	workersvc "github.com/stawi-opportunities/opportunities/apps/worker/service"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// EmployerJourneySuite is the Stawi CV employer path end to end on real
// infrastructure: the ATS (Postgres, RLS), a real service_calendar over
// Connect as the ATS service account, the catalog (pgvector Postgres with
// the product schema) fed by the worker's employer-listing consumer, and
// candidate email through a notification server that records the sender
// partition. Only the queue transport between the ATS outbox and the
// worker consumer is in-process (the envelope and handler are production).
type EmployerJourneySuite struct {
	ATSBaseTestSuite
}

func TestEmployerJourneySuite(t *testing.T) {
	suite.Run(t, new(EmployerJourneySuite))
}

const (
	productTenant    = "stawicv-tenant"
	productPartition = "stawicv-partition"
)

// mailbox is service-notification as the ATS sees it: it records each
// notification with the partition headers it arrived under.
type mailbox struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu   sync.Mutex
	sent []sentMail
}

type sentMail struct {
	template, profile, tenant, partition string
	vars                                 map[string]any
}

func (m *mailbox) Send(ctx context.Context, req *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	info, _ := connect.CallInfoForServerContext(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range req.GetData() {
		m.sent = append(m.sent, sentMail{
			template: n.GetTemplate(), profile: n.GetRecipient().GetProfileId(),
			tenant: info.RequestHeader().Get("X-Tenant-Id"), partition: info.RequestHeader().Get("X-Partition-Id"),
			vars: n.GetPayload().AsMap(),
		})
	}
	return nil
}

func (m *mailbox) to(profile, template string) []sentMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sentMail
	for _, s := range m.sent {
		if s.profile == profile && s.template == template {
			out = append(out, s)
		}
	}
	return out
}

func (s *EmployerJourneySuite) startMailbox(t *testing.T) (*mailbox, notificationv1connect.NotificationServiceClient) {
	box := &mailbox{}
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, box)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	raw := notificationv1connect.NewNotificationServiceClient(connect.NewClient(
		connecthttp.NewTransport(srv.Client(), srv.URL), interceptors.NewPartitionInfoInterceptor("ats")))
	cli, err := notify.FromPartition(raw, notify.SenderPartition{TenantID: productTenant, PartitionID: productPartition})
	require.NoError(t, err)
	return box, cli
}

// catalog is the public board's database with the product schema.
type catalog struct {
	db    *gorm.DB
	store *jobqueue.Store
}

func (s *EmployerJourneySuite) startCatalog(t *testing.T) *catalog {
	ctx := t.Context()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{},
		&jobqueue.OpportunitySourceRecord{}, &jobqueue.EmployerListingRecord{}, &postreview.NoticeRecord{}, &dataguard.Record{}))
	require.NoError(t, jobqueue.EnsureHeldAt(g))
	return &catalog{db: g, store: jobqueue.New(func(context.Context, bool) *gorm.DB { return g })}
}

type publicListing struct {
	CanonicalID, Slug, Title, ApplyURL, SourceID string
	IssuingEntity                                *string
	Attributes                                   json.RawMessage
}

// search is the public read: the jobs API's live predicate and its
// full-text query (apps/api activePred + search_tsv).
func (c *catalog) search(t *testing.T, words string) []publicListing {
	var out []publicListing
	require.NoError(t, c.db.Raw(`SELECT canonical_id, slug, title, apply_url, source_id, issuing_entity, attributes
		FROM opportunities
		WHERE hidden = false AND status = 'active' AND (deadline IS NULL OR deadline > now())
		  AND search_tsv @@ websearch_to_tsquery('english', ?)`, words).Scan(&out).Error)
	return out
}

// queueToCatalog delivers listing changes to the worker's consumer with
// the production envelope (the in-process stand-in for the JetStream hop).
type queueToCatalog struct {
	h *workersvc.EmployerListingHandler
}

func (q queueToCatalog) PublishListing(ctx context.Context, body []byte) error {
	var l eventsv1.EmployerListingV1
	if err := json.Unmarshal(body, &l); err != nil {
		return err
	}
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectEmployerListing, l))
	if err != nil {
		return err
	}
	return q.h.Handle(ctx, nil, raw)
}

func (s *EmployerJourneySuite) TestEmployerJourney() {
	t := s.T()
	peer := s.StartCalendarPeer(t)
	box, notifyCli := s.startMailbox(t)
	cat := s.startCatalog(t)

	ctx, deps := s.CreateServiceWith(t, ServiceOptions{Mode: tenancy.ModeHybrid, Calendar: peer.Calendar, Notify: notifyCli})
	// The outbox drain, as cmd/main.go runs it: email to notification,
	// listings to the catalog consumer.
	drainCtx, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	worker := &business.OutboxWorker{
		Outbox: deps.Outbox, Notify: notifyCli, RetryBase: time.Millisecond,
		Listings: queueToCatalog{h: workersvc.NewEmployerListingHandler(cat.store, nil)},
	}
	go runOutboxLoop(drainCtx, worker, 50*time.Millisecond)

	word := "zzjourney" + strings.ToLower(util.IDString())
	// 0. A signed-in Stawi CV user (their token is for the Stawi CV
	// partition) creates the company workspace; employer calls then run in
	// its partition, as the workspace interceptor binds them.
	recruiterID := "recruiter-" + util.IDString()
	ws, created, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, recruiterID), "Acme Ltd")
	require.NoError(t, err)
	require.True(t, created)
	require.NotEqual(t, productPartition, ws.DataPartitionID)
	require.Equal(t, TestRegistry.PartitionID, ws.PartitionID, "the workspace row is in the registry")
	employer := ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, recruiterID)
	seeker := "seeker-" + util.IDString()
	candidate := CandidateContext(ctx, seeker)

	// 1. The employer sets interview availability and creates a job.
	_, err = deps.Svc.SetAvailability(employer, business.SetAvailabilityInput{Timezone: "UTC", Rules: everyDay()})
	require.NoError(t, err)
	job, err := deps.Svc.CreateJob(employer, business.CreateJobInput{
		Title: "Senior Go Engineer " + word, Description: "Build **payments** in Go.", Location: "Nairobi or remote",
		EmployerName: "Acme Ltd",
	})
	require.NoError(t, err)
	require.Empty(t, cat.search(t, word), "a draft is not public")
	// A complete company profile (real name and website) qualifies the
	// workspace for the verified-employer badge when it publishes.
	require.NoError(t, deps.Companies.UpdateProfile(ctx, ws.CompanyProfileID, business.CompanyProfileInput{
		Name: "Acme Ltd", Website: "https://acme.test",
	}))

	// 2. Publish: the job becomes a public, employer-verified listing.
	_, err = deps.Svc.PublishJob(employer, job.ID)
	require.NoError(t, err)
	var listing publicListing
	require.Eventually(t, func() bool {
		hits := cat.search(t, word)
		if len(hits) == 1 {
			listing = hits[0]
		}
		return len(hits) == 1
	}, 10*time.Second, 50*time.Millisecond, "the published job appears in public search")
	require.Equal(t, job.ID, listing.CanonicalID, "the public id is the job id")
	require.Equal(t, jobqueue.EmployerSourceID, listing.SourceID)
	require.Equal(t, "Acme Ltd", *listing.IssuingEntity)
	require.Equal(t, "https://stawicv.test/jobs/"+listing.Slug+"/#apply", listing.ApplyURL)
	var attrs map[string]any
	require.NoError(t, json.Unmarshal(listing.Attributes, &attrs))
	require.Equal(t, true, attrs["employer_verified"])
	require.Equal(t, "stawi_hire", attrs["apply_channel"])

	// 3. A candidate applies from the public page (their own tenancy).
	app, created, err := deps.Svc.ApplyToJob(candidate, business.ApplyInput{JobID: listing.CanonicalID, Consent: true, CoverNote: "Keen"})
	require.NoError(t, err)
	require.True(t, created)
	pipeline, _, err := deps.Svc.ListApplications(employer, job.ID, "", 0, "")
	require.NoError(t, err)
	require.Len(t, pipeline, 1, "the applicant shows in the employer's pipeline")
	require.Equal(t, seeker, pipeline[0].ProfileID)
	mine, _, err := deps.Svc.MyApplications(candidate, 0, "")
	require.NoError(t, err)
	require.Len(t, mine, 1)

	// 4. Suggested candidates: only the consented one, and added with consent.
	deps.Talent.Consent("talent-" + word)
	hits, err := deps.Svc.ListTalent(employer, job.ID, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	talentApp, err := deps.Svc.AddTalent(employer, job.ID, hits[0])
	require.NoError(t, err)

	// 5. Advance and schedule an interview against the calendar.
	for _, st := range []string{models.StageScreen, models.StageInterview} {
		_, err = deps.Svc.Advance(employer, app.ID, st, "")
		require.NoError(t, err)
	}
	iv, err := deps.Svc.ProposeInterview(employer, business.ProposeInterviewInput{
		ApplicationID: app.ID, DurationMin: 45, VideoURL: "https://meet.example.com/acme",
	})
	require.NoError(t, err)
	// The candidate (not a workspace member, their own tenancy) sees the
	// proposal and books it: slots and booking run against the real
	// calendar in the new workspace's own partition.
	myIVs, err := deps.Svc.MyInterviews(candidate, app.ID)
	require.NoError(t, err)
	require.Len(t, myIVs, 1)
	require.Equal(t, "[]", myIVs[0].PanelJSON, "the panel is not shown to the candidate")
	slots, err := deps.Svc.MyInterviewSlots(candidate, app.ID, iv.ID)
	require.NoError(t, err)
	require.NotEmpty(t, slots)
	// Another person cannot see or book it, not even with both ids.
	other := CandidateContext(ctx, "other-"+util.IDString())
	_, err = deps.Svc.MyInterviews(other, app.ID)
	require.ErrorIs(t, err, models.ErrNotFound)
	_, err = deps.Svc.BookMyInterview(other, app.ID, business.BookInterviewInput{InterviewID: iv.ID, Start: slots[0].Start})
	require.ErrorIs(t, err, models.ErrNotFound)
	iv, err = deps.Svc.BookMyInterview(candidate, app.ID, business.BookInterviewInput{InterviewID: iv.ID, Start: slots[0].Start})
	require.NoError(t, err)
	require.Equal(t, models.InterviewScheduled, iv.Status)
	require.Empty(t, iv.CalendarBookingID, "the booking id stays with the employer")
	employerIVs, err := deps.Svc.ListInterviews(employer, app.ID)
	require.NoError(t, err)
	require.Len(t, employerIVs, 1)
	iv = employerIVs[0]
	require.Equal(t, models.InterviewScheduled, iv.Status)
	_, lines, err := peer.Service.GetBooking(ClaimsContext(ctx, job.TenantID, job.PartitionID, "check"), iv.CalendarBookingID)
	require.NoError(t, err, "the booking exists in the employer's calendar")
	require.Len(t, lines, 1)

	// 6. Hire; reject the other candidate.
	_, hire, err := deps.Svc.Hire(employer, app.ID)
	require.NoError(t, err)
	require.NotNil(t, hire)
	_, err = deps.Svc.Advance(employer, talentApp.ID, models.StageRejected, "")
	require.NoError(t, err)

	// 7. Every candidate email went out under the Stawi CV partition
	// (From hello@stawicv.com in production), with working links.
	require.Eventually(t, func() bool {
		return len(box.to(seeker, notify.DefaultTemplateATSApplicationUpdated)) == 2 &&
			len(box.to(seeker, notify.DefaultTemplateATSInterviewScheduled)) == 1 &&
			len(box.to(seeker, notify.DefaultTemplateATSInterviewProposed)) == 1 &&
			len(box.to("talent-"+word, notify.DefaultTemplateATSApplicationUpdated)) == 1
	}, 10*time.Second, 50*time.Millisecond, "received + hired + interview to the applicant, rejected to the talent")
	proposed := box.to(seeker, notify.DefaultTemplateATSInterviewProposed)[0]
	require.Equal(t, "https://stawicv.test/ats/interviews/", proposed.vars["book_url"], "the candidate is asked to pick a time")
	require.Equal(t, "Acme Ltd", proposed.vars["employer_name"])
	interview := box.to(seeker, notify.DefaultTemplateATSInterviewScheduled)[0]
	require.Contains(t, interview.vars["ics"], "BEGIN:VCALENDAR")
	require.Equal(t, "https://stawicv.test/ats/interviews/", interview.vars["book_url"], "the email links to the candidate's booking page")
	require.Equal(t, "https://meet.example.com/acme", interview.vars["video_url"])
	statuses := map[string]bool{}
	for _, m := range append(box.to(seeker, notify.DefaultTemplateATSApplicationUpdated), box.to("talent-"+word, notify.DefaultTemplateATSApplicationUpdated)...) {
		statuses[m.vars["status"].(string)] = true
	}
	require.Equal(t, map[string]bool{"received": true, "hired": true, "rejected": true}, statuses)
	box.mu.Lock()
	for _, m := range box.sent {
		require.Equal(t, productTenant, m.tenant, "mail is sent in the product partition, not the employer's")
		require.Equal(t, productPartition, m.partition)
	}
	box.mu.Unlock()

	// 8. Unlist: the job leaves public search; republish brings it back;
	// close removes it for good and stops applications.
	_, err = deps.Svc.UnpublishJob(employer, job.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(cat.search(t, word)) == 0 }, 10*time.Second, 50*time.Millisecond,
		"an unlisted job is not public")
	_, err = deps.Svc.PublishJob(employer, job.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(cat.search(t, word)) == 1 }, 10*time.Second, 50*time.Millisecond)
	_, err = deps.Svc.CloseJob(employer, job.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(cat.search(t, word)) == 0 }, 10*time.Second, 50*time.Millisecond,
		"a closed job is not public")
	var reason string
	require.NoError(t, cat.db.Raw(`SELECT hidden_reason FROM opportunities WHERE canonical_id = ?`, job.ID).Scan(&reason).Error)
	require.Equal(t, jobqueue.HiddenEmployerClosed, reason)
	_, _, err = deps.Svc.ApplyToJob(CandidateContext(ctx, "late-"+util.IDString()), business.ApplyInput{JobID: job.ID, Consent: true})
	require.ErrorIs(t, err, models.ErrNotFound)
}

// A redelivered or reordered listing message never resurrects an old state.
func (s *EmployerJourneySuite) TestCatalogAppliesOnlyNewerRevisions() {
	t := s.T()
	cat := s.startCatalog(t)
	ctx := t.Context()
	id := util.IDString()
	listed := eventsv1.EmployerListingV1{JobID: id, TenantID: "t", PartitionID: "p", Revision: 1, Listed: true,
		Title: "Order " + id, ApplyURLTemplate: "https://stawicv.test/jobs/{slug}/#apply"}
	unlisted := listed
	unlisted.Revision, unlisted.Listed, unlisted.Reason = 2, false, "unpublished"

	res, err := cat.store.ApplyEmployerListing(ctx, unlisted)
	require.NoError(t, err)
	require.True(t, res.Applied)
	res, err = cat.store.ApplyEmployerListing(ctx, listed)
	require.NoError(t, err)
	require.False(t, res.Applied, "revision 1 after 2 is skipped")
	res, err = cat.store.ApplyEmployerListing(ctx, unlisted)
	require.NoError(t, err)
	require.False(t, res.Applied, "a repeat is skipped")
	require.Empty(t, cat.search(t, id))

	// Another workspace cannot take over the job id.
	hijack := listed
	hijack.Revision, hijack.TenantID = 3, "other"
	_, err = cat.store.ApplyEmployerListing(ctx, hijack)
	require.ErrorIs(t, err, jobqueue.ErrInvalidEmployerListing)

	// The first messages of a new job, delivered concurrently, still end in
	// the newest state (there is no row to lock yet: the advisory lock).
	for range 5 {
		jid := util.IDString()
		first := eventsv1.EmployerListingV1{JobID: jid, TenantID: "t", PartitionID: "p", Revision: 1, Listed: true,
			Title: "Race " + jid, ApplyURLTemplate: "https://stawicv.test/jobs/{slug}/#apply"}
		closed := first
		closed.Revision, closed.Listed, closed.Reason = 2, false, "closed"
		var wg sync.WaitGroup
		for _, m := range []eventsv1.EmployerListingV1{closed, first} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, aerr := cat.store.ApplyEmployerListing(ctx, m)
				require.NoError(t, aerr)
			}()
		}
		wg.Wait()
		require.Empty(t, cat.search(t, jid), "the close (revision 2) wins whatever the order")
	}

	// A moderator's hide survives the employer republishing.
	relisted := listed
	relisted.Revision = 4
	_, err = cat.store.ApplyEmployerListing(ctx, relisted)
	require.NoError(t, err)
	require.NoError(t, cat.db.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'flagged: spam' WHERE canonical_id = ?`, id).Error)
	relisted.Revision = 5
	_, err = cat.store.ApplyEmployerListing(ctx, relisted)
	require.NoError(t, err)
	require.Empty(t, cat.search(t, id), "moderation wins over the employer")
}
