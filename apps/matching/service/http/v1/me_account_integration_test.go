//go:build integration

package v1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
	"github.com/stawi-opportunities/opportunities/pkg/seekerdata"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// AccountSuite runs DELETE /me and POST /me/export-data against real
// PostgreSQL. The service uses a role subject to row-level security, as in
// production; fixtures and checks use the owner.
type AccountSuite struct {
	suite.Suite
	ctx     context.Context
	gdb     *gorm.DB // owner: fixtures and checks (bypasses RLS)
	app     *gorm.DB // runtime role, subject to RLS
	objects *archive.FakeObjects
	cvFiles *recordingFiles
	onSite  *fakeOnSite
	blobs   *recordingBlobs
	srv     *httptest.Server
}

// fakeOnSite stands in for the ATS (its own suite covers the anonymising
// against Postgres): it records whose applications were deleted.
type fakeOnSite struct {
	apps    map[string][]account.OnSiteApplication
	deleted []string
}

func (f *fakeOnSite) List(_ context.Context, profileID string) ([]account.OnSiteApplication, bool, error) {
	return f.apps[profileID], false, nil
}

func (f *fakeOnSite) Delete(_ context.Context, profileID string) (int64, error) {
	f.deleted = append(f.deleted, profileID)
	n := int64(len(f.apps[profileID]))
	delete(f.apps, profileID)
	return n, nil
}

// recordingBlobs stands in for the application attachments store.
type recordingBlobs struct{ deleted []string }

func (b *recordingBlobs) Delete(_ context.Context, key string) error {
	b.deleted = append(b.deleted, key)
	return nil
}

func TestAccountSuite(t *testing.T) { suite.Run(t, new(AccountSuite)) }

// recordingFiles stands in for the platform files service.
type recordingFiles struct{ deleted []string }

func (f *recordingFiles) DeleteObject(_ context.Context, ref string) error {
	f.deleted = append(f.deleted, ref)
	return nil
}

func (s *AccountSuite) SetupSuite() {
	t := s.T()
	s.ctx = context.Background()
	owner, app := testhelpers.PostgresWithAppRole(t, s.ctx)
	var err error
	s.gdb, err = gorm.Open(postgres.New(postgres.Config{Conn: owner}), &gorm.Config{})
	s.Require().NoError(err)
	s.app, err = gorm.Open(postgres.New(postgres.Config{Conn: app}), &gorm.Config{})
	s.Require().NoError(err)
	s.srv = httptest.NewServer(http.NotFoundHandler())
}

func (s *AccountSuite) TearDownSuite() { s.srv.Close() }

// ownedTables are every table the delete must empty for a seeker, with the
// column holding the seeker's key.
var ownedTables = []struct {
	table, column string
	productKey    bool // keyed by candidate_profiles.id, not the profile id
}{
	{"candidate_profiles", "profile_id", false},
	{"candidate_match_indexes", "candidate_id", false},
	{"candidate_preferences", "candidate_id", false},
	{"match_rules", "candidate_id", false},
	{"candidate_matches", "candidate_id", false},
	{"candidate_placement_profiles", "candidate_id", false},
	{"match_notification_receipts", "candidate_id", false},
	{"match_alert_outbox", "candidate_id", false},
	{"candidate_recommendations", "candidate_id", false},
	{"placement_reembed_outbox", "candidate_id", false},
	{"candidate_match_feedback", "candidate_id", false},
	{"candidate_saved_jobs", "candidate_id", false},
	{"applications", "candidate_id", false},
	{"managed_app_records", "candidate_id", false},
	{"application_outcome_events", "candidate_id", false},
	{"application_outcome_states", "candidate_id", false},
	{"application_outcome_milestones", "candidate_id", false},
	{"application_outcome_evidence", "candidate_id", false},
	{"application_submit_preferences", "candidate_id", false},
	{"application_submission_attempts", "candidate_id", false},
	{"application_submission_events", "candidate_id", false},
	{"application_notification_outbox", "candidate_id", false},
	{"candidate_reminder_settings", "candidate_id", false},
	{"idempotency_keys", "candidate_id", false},
	{"candidate_applications", "candidate_id", true},
	{"cv_structure_jobs", "candidate_id", false},
	{"cv_upload_attempts", "candidate_id", false},
	{"candidate_cv_fixes", "candidate_id", false},
	{"candidate_portfolio_items", "profile_id", false},
	{"hire_story_consents", "candidate_id", false},
	{"hire_stories", "candidate_id", false},
}

func (s *AccountSuite) SetupTest() {
	for _, tb := range ownedTables {
		s.Require().NoError(s.gdb.Exec(`TRUNCATE ` + tb.table + ` CASCADE`).Error)
	}
	for _, tb := range []string{"application_notes", "application_reminders", "application_attachments",
		"application_drafts", "application_interviews", "interview_preps", "application_offers",
		"application_notification_outbox",
		"candidate_checkouts", "billing_lifecycle_receipts"} {
		s.Require().NoError(s.gdb.Exec(`TRUNCATE ` + tb).Error)
	}
	s.objects = archive.NewFakeObjects()
	s.cvFiles = &recordingFiles{}
	s.onSite = &fakeOnSite{apps: map[string][]account.OnSiteApplication{
		amina.profileID:  {{ID: "ats_amina", JobTitle: "Head cook", Employer: "Serena", Stage: "applied", Status: "active", CoverNote: "I cook for 40"}},
		baraka.profileID: {{ID: "ats_baraka", JobTitle: "Watchman", Employer: "Gate Co", Stage: "applied", Status: "active"}},
	}}
	s.blobs = &recordingBlobs{}

	dbFn := func(ctx context.Context, _ bool) *gorm.DB { return s.app.WithContext(ctx) }
	sqlApp, err := s.app.DB()
	s.Require().NoError(err)
	signer, err := portfolio.NewSigner(testSigningKey, "https://cv.example", 15*time.Minute, nil)
	s.Require().NoError(err)
	svc := &account.Service{
		Store:       seekerdata.NewStore(dbFn),
		Payments:    billing.NewStore(sqlApp),
		Portfolio:   portfolio.NewService(portfolio.NewGormRepository(dbFn), s.objects, signer, portfolio.DefaultLimits),
		CVFiles:     s.cvFiles,
		OnSite:      s.onSite,
		Attachments: s.blobs,
		Now:         time.Now,
	}
	s.srv.Close()
	mux := http.NewServeMux()
	AccountRoutes{Seeker: httpmw.NewCandidateAuthAllowHeader()}.Register(mux, svc)
	s.srv = httptest.NewServer(mux)
}

// --- fixtures ---

type seekerFixture struct {
	profileID   string
	candidateID string
	oppID       string // the listing every row refers to
}

// seed writes one row in every table a seeker owns, plus a paid checkout
// and its billing receipt.
func (s *AccountSuite) seed(f seekerFixture, mutate func(*domain.CandidateProfile)) {
	db := s.gdb
	now := time.Now().UTC()
	cand := &domain.CandidateProfile{
		BaseModel: domain.BaseModel{ID: f.candidateID}, ProfileID: f.profileID,
		Name: "Seeker " + f.profileID, CurrentTitle: "Cook", Bio: "I cook for " + f.profileID,
		CVStorageURI: "media_" + f.profileID, CVUrl: "https://files.example/" + f.profileID,
		EmailDigest: "weekly", Subscription: domain.SubscriptionFree,
		OnboardingDraft: `{"step":2}`,
		ActiveJobLimit:  2,
	}
	if mutate != nil {
		mutate(cand)
	}
	s.Require().NoError(db.Create(cand).Error)
	key := f.profileID
	must := func(v any) { s.Require().NoError(db.Create(v).Error) }
	// The embedding column is not written by gorm (pgvector).
	s.Require().NoError(db.Exec(`INSERT INTO candidate_match_indexes (candidate_id, countries, embedding)
		VALUES (?, '{KE}', array_fill(0.1, ARRAY[1024])::vector)`, key).Error)
	must(&matching.CandidatePreferenceRecord{CandidateID: key, OptIns: json.RawMessage(`{"job":true}`)})
	must(&matching.MatchRuleRecord{CandidateID: key, Document: json.RawMessage(`{"min":1}`)})
	must(&matching.CandidateMatchRecord{MatchID: "m_" + key, CandidateID: key, OpportunityID: f.oppID, Status: "new", Score: 0.8, Metadata: json.RawMessage(`{}`)})
	must(&matching.CandidatePlacementProfileRecord{CandidateID: key, SummaryText: "summary of " + key, QualificationsText: "cooking"})
	must(&matching.MatchNotificationReceiptRecord{CandidateID: key, MatchID: "m_" + key, Channel: "email", OpportunityID: f.oppID})
	must(&matching.MatchAlertOutboxRecord{ID: "ao_" + f.candidateID, CandidateID: key, DedupeKey: "d_" + key, Payload: json.RawMessage(`{}`)})
	must(&matching.CandidateRecommendationRecord{ID: "rec_" + f.candidateID, CandidateID: key, OpportunityID: f.oppID, MatchID: "m_" + key, Status: matching.RecommendationReleased, ReleaseReason: "saved"})
	must(&matching.PlacementReembedOutboxRecord{ID: "ro_" + f.candidateID, CandidateID: key, DedupeKey: "r_" + key})
	must(&matching.MatchFeedbackRecord{CandidateID: key, OpportunityID: f.oppID, Vote: "good"})
	must(&savedjobs.Record{CandidateID: key, OpportunityID: f.oppID})
	seekerStage, channel := "interview", "in_person"
	confirmedAt := now
	must(&applications.ApplicationRecord{ApplicationID: "app_" + key, CandidateID: key, OpportunityID: f.oppID, MatchID: "m_" + key, Status: "applied",
		SeekerStage: &seekerStage, Channel: &channel, Source: "external", SourceRef: "ref_" + key,
		JobTitle: "Cook", EmployerName: "Kitchen " + key, JobURL: "https://jobs.example/" + key, JobSource: "LinkedIn",
		SubmissionConfirmedAt: &confirmedAt, Metadata: json.RawMessage(`{}`)})
	must(&applications.ManagedApplicationRecord{FulfilmentID: "mf_" + key, ApplicationID: "app_" + key,
		CandidateID: key, OpportunityID: f.oppID, IdempotencyKey: "mfk_" + key,
		ActorType: string(applications.ActorStaff), ActorID: "staff_" + key, RecordedAt: now})
	must(&applications.NoteRecord{NoteID: "note_" + key, ApplicationID: "app_" + key, Body: "called back"})
	must(&applications.ReminderRecord{ReminderID: "rem_" + key, ApplicationID: "app_" + key, DueAt: now, Status: "pending"})
	must(&applications.NotificationOutboxRecord{
		ID: "ob_" + key, CandidateID: key, ApplicationID: "app_" + key, ReminderID: "rem_" + key,
		Kind: applications.OutboxKindReminderDue, DedupeKey: "ob:" + key,
		Payload: json.RawMessage(`{"reminder_id":"rem_` + key + `"}`), Status: applications.OutboxStatusPending,
		NextAttemptAt: &now,
	})
	must(&applications.AttachmentRecord{AttachmentID: "att_" + key, ApplicationID: "app_" + key, R2Key: "att/" + key, ContentType: "application/pdf", Bytes: 10})
	must(&applications.ReminderSettingsRecord{CandidateID: key, FollowupOptIn: true, InterviewOptIn: true, FollowupDelayDays: 7})
	must(&applications.DraftRecord{DraftID: "draft_" + key, ApplicationID: "app_" + key, Kind: "followup",
		Subject: "Follow up on Cook", Body: "Hello Kitchen " + key, Facts: json.RawMessage(`["Role: Cook"]`), Missing: json.RawMessage(`[]`), Provenance: "deterministic"})
	must(&applications.InterviewRecord{InterviewID: "iv_" + key, ApplicationID: "app_" + key, StageType: "technical",
		ScheduledAt: &now, Timezone: "Africa/Nairobi", Location: "Nairobi office", MeetingLink: "https://meet.example/" + key, Status: "scheduled"})
	must(&applications.InterviewPrepRecord{PrepID: "prep_" + key, ApplicationID: "app_" + key, InterviewID: "iv_" + key,
		Content: json.RawMessage(`{"role_summary":"Cook at Kitchen ` + key + `"}`)})
	must(&applications.OfferRecord{OfferID: "offer_" + key, ApplicationID: "app_" + key, BaseSalary: "180000",
		Currency: "KES", StartDate: "1 March 2027", Guidance: json.RawMessage(`{}`)})
	must(&applications.EventRecord{EventID: "evt_" + key + "_" + fmt.Sprint(now.UnixNano()), OccurredAt: now,
		ApplicationID: "app_" + key, CandidateID: key, Kind: "state_changed", Actor: "user", Data: json.RawMessage(`{}`)})
	must(&applications.OutcomeEventRecord{EventID: "oe_" + key, DedupeKey: "oe:" + key, CandidateID: key,
		ApplicationID: "app_" + key, EventType: "applied", Outcome: "applied", Verification: "candidate_reported",
		Source: "external", Actor: "user", OccurredAt: now, RecordedAt: now, Data: json.RawMessage(`{}`)})
	must(&applications.OutcomeStateRecord{ApplicationID: "app_" + key, CandidateID: key, Source: "external",
		CurrentOutcome: "applied", Verification: "candidate_reported", AppliedAt: &now, LastEventID: "oe_" + key,
		LastEventAt: now, CreatedAt: now, UpdatedAt: now})
	must(&applications.OutcomeMilestoneRecord{MilestoneID: "om_" + key, CandidateID: key,
		ApplicationID: "app_" + key, Outcome: "interview", FusedVerification: "corroborated",
		Status: applications.MilestoneStatusActive, Counted: true, FirstOccurredAt: now,
		LatestOccurredAt: now, CreatedAt: now, UpdatedAt: now})
	must(&applications.OutcomeEvidenceRecord{EvidenceID: "oev_" + key, EvidenceKey: "evidence:" + key,
		CandidateID: key, ApplicationID: "app_" + key, Outcome: "interview", Verification: "ats_reported",
		SourceKind: applications.EvidenceKindATS, Source: "stawi_hire", Provider: "stawi_hire",
		ConnectionID: "conn_" + key, ExternalEventID: "evt_" + key, Status: applications.EvidenceStatusActive,
		OccurredAt: now, RecordedAt: now, UpdatedAt: now})
	must(&applyengine.SubmitPreferenceRecord{CandidateID: key, Enabled: true, ConsentVersion: applyengine.ConsentVersion, ConsentAt: &now})
	must(&applyengine.SubmissionAttemptRecord{AttemptID: "att_" + key, CandidateID: key,
		IdempotencyKey: "idem_" + key, OpportunityID: f.oppID, JobTitle: "Cook", Employer: "Kitchen " + key,
		AdapterKey: "external", Mode: "external_deeplink", Status: "external_deeplink", Source: "external",
		ConsentVersion: applyengine.ConsentVersion, ConsentAt: &now, Request: json.RawMessage(`{}`), Result: json.RawMessage(`{}`)})
	must(&applyengine.SubmissionEventRecord{EventID: "se_" + key, AttemptID: "att_" + key, CandidateID: key,
		Status: "external_deeplink", Detail: "prepared"})
	must(&applications.IdempotencyRecord{CandidateID: key, Key: "k1", RouteGroup: "apply", StatusCode: 200, ResponseBody: json.RawMessage(`{}`), ExpiresAt: now.Add(time.Hour)})
	must(&domain.CandidateApplication{CandidateID: f.candidateID, CanonicalJobID: "job1", Status: "pending"})
	must(&candidatestore.CVStructureJobRecord{CandidateID: key, Status: "done"})
	must(&candidatestore.CVUploadAttemptRecord{CandidateID: key})
	must(&candidatestore.CVFixesRecord{CandidateID: key, CVVersion: 1, FixCount: 1,
		Fixes: []candidatestore.CVFix{{ID: "add-summary", Title: "Add a summary"}}})
	full, thumb := portfolio.ObjectKeys(f.profileID, "ph_"+f.candidateID)
	_, _ = s.objects.PutObject(s.ctx, full, f.profileID, "image/jpeg", []byte("jpg"))
	_, _ = s.objects.PutObject(s.ctx, thumb, f.profileID, "image/jpeg", []byte("jpg"))
	must(&portfolio.Item{BaseModel: domain.BaseModel{ID: "ph_" + f.candidateID}, ProfileID: f.profileID, Kind: portfolio.KindPhoto, ObjectKey: full, ThumbKey: thumb, Caption: "my kitchen"})
	must(&portfolio.Item{ProfileID: f.profileID, Kind: portfolio.KindWork, Title: "Cook", Place: "Hotel " + f.profileID})
	paid := now.Add(-48 * time.Hour)
	must(&billing.CheckoutRecord{PromptID: "chk_" + f.candidateID, CandidateID: f.candidateID, PlanID: "starter", Status: "paid",
		AmountCents: 50000, Currency: "KES", Country: "KE", PaidAt: &paid, ActivatedAt: &paid, CreatedAt: paid})
	must(&billing.LifecycleReceipt{Key: "rcpt_" + f.candidateID, Event: "activated", CandidateID: f.candidateID})
	consentID := "consent_" + f.profileID
	must(&hirestories.ConsentRecord{
		BaseModel: domain.BaseModel{ID: consentID, CreatedAt: now, UpdatedAt: now},
		ProfileID: f.profileID, CandidateID: f.profileID, ApplicationID: "app_" + f.profileID,
		Version: 1, Outcome: "hired", ConsentVersion: hirestories.ConsentVersion,
		ConsentText: hirestories.ConsentText, ConsentAt: now,
		DisplayMode: hirestories.DisplayAnonymous, AllowedFields: []string{"job_title"}, Actor: f.profileID,
	})
	must(&hirestories.StoryRecord{
		BaseModel: domain.BaseModel{ID: "story_" + f.profileID, CreatedAt: now, UpdatedAt: now},
		ConsentID: consentID, ProfileID: f.profileID, CandidateID: f.profileID,
		ApplicationID: "app_" + f.profileID, Outcome: "hired",
		DisplayName: "A Stawi CV seeker", DisplayMode: hirestories.DisplayAnonymous,
		AllowedFields: []string{"job_title"}, JobTitle: "Cook", PublishedAt: now, PublishedBy: "admin",
	})
}

var (
	amina  = seekerFixture{profileID: "prof_amina", candidateID: "cand_amina0001", oppID: "opp_amina"}
	baraka = seekerFixture{profileID: "prof_baraka", candidateID: "cand_baraka001", oppID: "opp_baraka"}
)

func (s *AccountSuite) count(table, column, key string) int64 {
	var n int64
	s.Require().NoError(s.gdb.Table(table).Where(column+" = ?", key).Count(&n).Error)
	return n
}

func (s *AccountSuite) do(method, path, profile string) *http.Response {
	req, err := http.NewRequestWithContext(s.ctx, method, s.srv.URL+path, nil)
	s.Require().NoError(err)
	if profile != "" {
		req.Header.Set("X-Profile-ID", profile)
	}
	resp, err := http.DefaultClient.Do(req)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// --- delete ---

func (s *AccountSuite) TestDelete_RemovesEveryOwnedRowAndLeavesOtherSeekers() {
	s.seed(amina, nil)
	s.seed(baraka, nil)
	before := map[string]int64{}
	for _, tb := range ownedTables {
		before[tb.table] = s.count(tb.table, tb.column, baraka.key(tb.productKey))
		s.Positive(before[tb.table], "fixture missing for %s", tb.table)
	}

	resp := s.do(http.MethodDelete, "/me", amina.profileID)
	body := readAll(resp)
	s.Require().Equal(http.StatusOK, resp.StatusCode, body)
	s.Contains(body, `"deleted":true`)

	for _, tb := range ownedTables {
		s.Zero(s.count(tb.table, tb.column, amina.key(tb.productKey)), "%s still holds the deleted seeker", tb.table)
		s.Equal(before[tb.table], s.count(tb.table, tb.column, baraka.key(tb.productKey)), "%s lost the other seeker's rows", tb.table)
	}
	s.Zero(s.count("candidate_profiles", "id", amina.candidateID))
	// Hard deletes: nothing left behind as a soft-deleted row.
	var soft int64
	s.Require().NoError(s.gdb.Unscoped().Model(&domain.CandidateProfile{}).Where("id = ?", amina.candidateID).Count(&soft).Error)
	s.Zero(soft)
	for _, tb := range []string{"application_notes", "application_reminders", "application_attachments",
		"application_drafts", "application_interviews", "interview_preps", "application_offers"} {
		s.Zero(s.count(tb, "application_id", "app_"+amina.profileID), tb)
		s.Equal(int64(1), s.count(tb, "application_id", "app_"+baraka.profileID), tb)
	}

	// Payment records are kept for the accounts, no longer linked to the seeker.
	s.Zero(s.count("candidate_checkouts", "candidate_id", amina.candidateID))
	s.Equal(int64(1), s.count("candidate_checkouts", "prompt_id", "chk_"+amina.candidateID))
	s.Equal(int64(1), s.count("candidate_checkouts", "candidate_id", seekerdata.ErasedKey))
	s.Equal(int64(1), s.count("candidate_checkouts", "candidate_id", baraka.candidateID))
	s.Zero(s.count("billing_lifecycle_receipts", "candidate_id", amina.candidateID))
	s.Equal(int64(1), s.count("billing_lifecycle_receipts", "key", "rcpt_"+amina.candidateID))

	// Applications to employers: anonymised at the ATS, the other seeker's kept.
	s.Equal([]string{amina.profileID}, s.onSite.deleted)
	s.Contains(body, `"employer_applications_anonymised":1`)
	s.Contains(body, "Applicant deleted their account")

	// Stored files: the CV in the files service, the files attached to
	// tracked applications, and the portfolio photos.
	s.Equal([]string{"files:media_" + amina.profileID}, s.cvFiles.deleted)
	s.Equal([]string{"att/" + amina.profileID}, s.blobs.deleted, "only the deleted seeker's attachment files")
	for _, k := range s.objects.Keys() {
		s.NotContains(k, "ph_"+amina.candidateID, "portfolio photo object left behind")
	}
	s.Len(s.objects.Keys(), 2, "the other seeker's photo objects are kept")
}

func (f seekerFixture) key(product bool) string {
	if product {
		return f.candidateID
	}
	return f.profileID
}

func (s *AccountSuite) TestDelete_SecondCallIsANoOp() {
	s.seed(amina, nil)
	first := s.do(http.MethodDelete, "/me", amina.profileID)
	s.Require().Equal(http.StatusOK, first.StatusCode, readAll(first))

	again := s.do(http.MethodDelete, "/me", amina.profileID)
	body := readAll(again)
	s.Require().Equal(http.StatusOK, again.StatusCode, body)
	s.Contains(body, `"deleted":true`)
	s.Zero(s.count("candidate_profiles", "profile_id", amina.profileID))
	s.Len(s.cvFiles.deleted, 1, "the CV file is deleted once")
}

func (s *AccountSuite) TestDelete_RefusesWhileAPlanStillRenews() {
	s.seed(amina, func(c *domain.CandidateProfile) {
		c.Subscription = domain.SubscriptionPaid
		c.BillingSubscriptionID = "sub_amina"
		c.PlanID = "starter"
	})
	resp := s.do(http.MethodDelete, "/me", amina.profileID)
	body := readAll(resp)
	s.Equal(http.StatusConflict, resp.StatusCode, body)
	s.Contains(body, "plan_renews")
	s.Equal(int64(1), s.count("candidate_profiles", "profile_id", amina.profileID), "nothing deleted")
	s.Equal(int64(1), s.count("candidate_matches", "candidate_id", amina.profileID))
	s.Empty(s.cvFiles.deleted)
}

func (s *AccountSuite) TestDelete_AllowsACancelledPlan() {
	s.seed(amina, func(c *domain.CandidateProfile) {
		c.Subscription = domain.SubscriptionPaid
		c.BillingSubscriptionID = "sub_amina"
		c.CancelAtPeriodEnd = true
	})
	resp := s.do(http.MethodDelete, "/me", amina.profileID)
	s.Equal(http.StatusOK, resp.StatusCode, readAll(resp))
	s.Zero(s.count("candidate_profiles", "profile_id", amina.profileID))
}

func (s *AccountSuite) TestDelete_RefusesWhileAPaymentIsInProgress() {
	s.seed(amina, nil)
	s.Require().NoError(s.gdb.Create(&billing.CheckoutRecord{PromptID: "chk_open", CandidateID: amina.candidateID,
		PlanID: "starter", Status: "pending", CreatedAt: time.Now().UTC()}).Error)
	resp := s.do(http.MethodDelete, "/me", amina.profileID)
	body := readAll(resp)
	s.Equal(http.StatusConflict, resp.StatusCode, body)
	s.Contains(body, "payment_pending")
	s.Equal(int64(1), s.count("candidate_profiles", "profile_id", amina.profileID))
}

func (s *AccountSuite) TestDelete_AbandonedOldCheckoutDoesNotBlock() {
	s.seed(amina, nil)
	old := time.Now().UTC().Add(-72 * time.Hour)
	s.Require().NoError(s.gdb.Create(&billing.CheckoutRecord{PromptID: "chk_old", CandidateID: amina.candidateID,
		PlanID: "starter", Status: "pending", CreatedAt: old}).Error)
	resp := s.do(http.MethodDelete, "/me", amina.profileID)
	s.Equal(http.StatusOK, resp.StatusCode, readAll(resp))
}

func (s *AccountSuite) TestRoutes_RequireSignIn() {
	s.seed(amina, nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodDelete, "/me"},
		{http.MethodPost, "/me/export-data"},
	} {
		resp := s.do(tc.method, tc.path, "")
		s.Equal(http.StatusUnauthorized, resp.StatusCode, tc.path)
	}
	s.Equal(int64(1), s.count("candidate_profiles", "profile_id", amina.profileID))
}

// --- export ---

func (s *AccountSuite) TestExport_ReturnsOnlyTheSeekersOwnData() {
	s.seed(amina, nil)
	s.seed(baraka, nil)

	resp := s.do(http.MethodPost, "/me/export-data", amina.profileID)
	body := readAll(resp)
	s.Require().Equal(http.StatusOK, resp.StatusCode, body)
	s.Contains(resp.Header.Get("Content-Type"), "application/json")
	s.Contains(resp.Header.Get("Content-Disposition"), "attachment")
	s.Contains(resp.Header.Get("Content-Disposition"), ".json")
	s.Equal("no-store", resp.Header.Get("Cache-Control"))

	var bundle map[string]json.RawMessage
	s.Require().NoError(json.Unmarshal([]byte(body), &bundle))
	for _, section := range []string{"exported_at", "profile", "preferences", "cv", "saved_jobs", "applications",
		"matches", "match_feedback", "portfolio", "notifications", "subscription", "onsite_applications",
		"reminder_settings", "application_drafts", "application_interviews", "interview_preps",
		"application_offers", "application_events", "application_outcome_events",
		"application_outcome_states", "application_outcome_milestones",
		"application_outcome_evidence", "application_submit_preferences",
		"application_submission_attempts", "application_submission_events",
		"application_notification_outbox", "hire_story_consents", "hire_stories"} {
		s.Contains(bundle, section)
	}
	for _, want := range []string{"I cook for prof_amina", "opp_amina", "summary of prof_amina", "my kitchen",
		"Hotel prof_amina", "called back", "chk_cand_amina0001", "https://cv.example/", `"active_job_limit": 2`,
		`"my_stage": "interview"`, `"how_applied": "in_person"`, `"source": "external"`, `"source_ref": "ref_prof_amina"`,
		`"job_title": "Cook"`, `"employer": "Kitchen prof_amina"`, `"job_source": "LinkedIn"`, "Head cook", "Serena", "I cook for 40",
		`"followup_opt_in": true`, `"draft_prof_amina"`, `"interview_id": "iv_prof_amina"`,
		`"location": "Nairobi office"`, `"meeting_link": "https://meet.example/prof_amina"`,
		`"role_summary": "Cook at Kitchen prof_amina"`, `"base_salary": "180000"`,
		`"start_date": "1 March 2027"`, `"application_events"`, `"application_notification_outbox"`, `"ob_prof_amina"`, `"provenance": "deterministic"`,
		`"application_outcome_events"`, `"application_outcome_states"`, `"oe_prof_amina"`,
		`"application_outcome_milestones"`, `"application_outcome_evidence"`, `"om_prof_amina"`, `"oev_prof_amina"`,
		`"application_submit_preferences"`, `"application_submission_attempts"`, `"application_submission_events"`,
		`"att_prof_amina"`, `"se_prof_amina"`, `"hire_story_consents"`, `"hire_stories"`,
		`"consent_prof_amina"`, `"display_mode": "anonymous"`, `"A Stawi CV seeker"`,
		`"consent_text": "I agree that Stawi CV may publish a short, factual hire story`, `Privacy \u0026 data`} {
		s.Contains(body, want)
	}
	s.NotContains(body, "baraka", "another seeker's data leaked into the export")
	// The export changes nothing.
	s.Equal(int64(1), s.count("candidate_profiles", "profile_id", amina.profileID))
}

func (s *AccountSuite) TestExport_UnknownSeekerGetsAnEmptyBundle() {
	resp := s.do(http.MethodPost, "/me/export-data", "prof_nobody")
	body := readAll(resp)
	s.Require().Equal(http.StatusOK, resp.StatusCode, body)
	var bundle map[string]json.RawMessage
	s.Require().NoError(json.Unmarshal([]byte(body), &bundle))
	s.JSONEq(`null`, string(bundle["profile"]))
	s.JSONEq(`[]`, string(bundle["matches"]))
	s.JSONEq(`[]`, string(bundle["hire_story_consents"]))
	s.JSONEq(`[]`, string(bundle["hire_stories"]))
}

func (s *AccountSuite) TestDelete_RemovesALegacyRowKeyedByTheProfileID() {
	// Rows created before id and profile_id were separated carry the
	// profile id in id and an empty profile_id.
	legacy := seekerFixture{profileID: "prof_legacy", candidateID: "prof_legacy", oppID: "opp_legacy"}
	s.seed(legacy, func(c *domain.CandidateProfile) { c.ProfileID = "" })
	resp := s.do(http.MethodDelete, "/me", legacy.profileID)
	s.Require().Equal(http.StatusOK, resp.StatusCode, readAll(resp))
	s.Zero(s.count("candidate_profiles", "id", legacy.profileID))
	s.Zero(s.count("candidate_matches", "candidate_id", legacy.profileID))
	s.Zero(s.count("candidate_applications", "candidate_id", legacy.profileID))
}
