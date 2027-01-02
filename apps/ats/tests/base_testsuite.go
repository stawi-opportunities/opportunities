package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/frametests/deps/testpostgres"
	"github.com/pitabwire/frame/v3/frametests/rlstest"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	atsconfig "github.com/stawi-opportunities/opportunities/apps/ats/config"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
)

// ATSBaseTestSuite boots Postgres via testcontainers (golang-patterns / testing-go).
type ATSBaseTestSuite struct {
	frametests.FrameBaseTestSuite
}

func initResources(_ context.Context) []definition.TestResource {
	return []definition.TestResource{
		testpostgres.NewWithOpts("service_ats", definition.WithUserName("test")),
	}
}

// SetupSuite starts shared containers once per suite.
func (s *ATSBaseTestSuite) SetupSuite() {
	s.InitResourceFunc = initResources
	s.FrameBaseTestSuite.SetupSuite()
}

// Deps holds wired business for a test.
type Deps struct {
	Svc         *business.Service
	Frame       *frame.Service
	Outbox      repository.OutboxRepository
	Idempotency repository.IdempotencyRepository
	Talent      *FakeTalent
	Portfolios  *FakePortfolios
	Partitions  *FakePartitions
	Emails      *FakeEmails
	Companies   *FakeCompanies
	Logos       *FakeCompanyLogos
	Catalog     *FakeCatalog
	// Checkout is the hosted checkout paid posts are bought through;
	// Ledger the posting checkout ledger (real, in the test database).
	Checkout *FakeCheckout
	Ledger   *billing.Store
	// cfg is the service config, reused by OwnerDatastore.
	cfg atsconfig.Config
}

// CreateService builds a Frame service against an isolated randomised Postgres DS.
func (s *ATSBaseTestSuite) CreateService(t *testing.T) (context.Context, *Deps) {
	t.Helper()
	return s.CreateServiceWithNotify(t, nil)
}

// CreateServiceWithNotify is CreateService with a notification client wired
// into the interview notifier, as cmd/main.go does in production.
func (s *ATSBaseTestSuite) CreateServiceWithNotify(
	t *testing.T,
	notifyClient notificationv1connect.NotificationServiceClient,
) (context.Context, *Deps) {
	t.Helper()
	return s.CreateServiceInMode(t, notifyClient, tenancy.ModeFailOpen)
}

// CreateServiceInMode is CreateServiceWithNotify under the given tenancy
// security mode.
func (s *ATSBaseTestSuite) CreateServiceInMode(
	t *testing.T,
	notifyClient notificationv1connect.NotificationServiceClient,
	mode tenancy.SecurityMode,
) (context.Context, *Deps) {
	t.Helper()
	return s.CreateServiceWith(t, ServiceOptions{Notify: notifyClient, Mode: mode})
}

// ServiceOptions configures CreateServiceWith.
type ServiceOptions struct {
	Notify notificationv1connect.NotificationServiceClient
	Mode   tenancy.SecurityMode
	// Calendar replaces the in-process fake (a real service_calendar).
	Calendar business.InterviewCalendar
	// NoPayments leaves the posting checkout unwired (CHECKOUT_SERVICE_URI
	// unset): only the free post can be had.
	NoPayments bool
	// PostCheckout replaces the in-process checkout fake, with PostBilling
	// confirming its invoices (paid posts over the wire). MobileMoney is
	// where mobile money collects (nil: in every enabled country).
	PostCheckout billing.Gateway
	PostBilling  billing.CollectionClient
	MobileMoney  billing.MobileMoneyCapability
	// Companies replaces the in-process company-profile fake.
	Companies business.CompanyProfiles
	// Logos replaces the in-process company-logo fake.
	Logos business.CompanyLogos
}

// RandomDatabase is another empty database on the suite's Postgres.
func (s *ATSBaseTestSuite) RandomDatabase(t *testing.T, prefix string) string {
	t.Helper()
	ctx := t.Context()
	depOpts := definition.NewDependancyOption(prefix, prefix+"_", s.Resources())
	res := depOpts.ByIsDatabase(ctx)
	require.NotNil(t, res)
	ds, cleanup, err := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err)
	t.Cleanup(func() { cleanup(ctx) })
	return ds.String()
}

// CreateServiceWith builds the ATS against an isolated database.
func (s *ATSBaseTestSuite) CreateServiceWith(t *testing.T, opts ServiceOptions) (context.Context, *Deps) {
	t.Helper()
	notifyClient, mode := opts.Notify, opts.Mode
	ctx := t.Context()
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	t.Setenv("AUTH_REQUIRE_JWT", "false")

	cfg, err := config.FromEnv[atsconfig.Config]()
	if err != nil {
		cfg = atsconfig.Config{}
	}
	cfg.LogLevel = "error"
	cfg.RunServiceSecurely = false
	cfg.AuthRequireJWT = false
	cfg.ServerPort = ""
	cfg.ServiceName = "service_ats"
	cfg.MigrationPath = "../migrations/0001"

	depOpts := definition.NewDependancyOption("ats", "ats_", s.Resources())
	res := depOpts.ByIsDatabase(ctx)
	require.NotNil(t, res, "postgres test resource required")

	testDS, cleanup, err := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err)
	t.Cleanup(func() { cleanup(ctx) })

	cfg.DatabasePrimaryURL = []string{testDS.String()}
	cfg.DatabaseReplicaURL = []string{testDS.String()}

	// The testcontainer user is a superuser, which bypasses RLS. rlstest
	// switches every application connection to a plain role after the
	// migration, so the fail-closed tenancy policy is enforced in tests.
	require.NoError(t, rlstest.CreateRole(ctx, testDS.String()))
	rls := rlstest.New()

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("ats tests"),
		frame.WithConfig(&cfg),
		frame.WithTenancyProvider(rls),
		frame.WithTenancySecurityMode(mode),
		frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		frame.WithDatastore(),
		frametests.WithNoopDriver(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.MigrationPath))
	require.NoError(t, rlstest.GrantAll(ctx, testDS.String()))
	rls.Enable()

	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NotNil(t, dbPool)
	workMan := svc.WorkManager()

	outbox := repository.NewOutboxRepository(ctx, dbPool, workMan)
	idem := repository.NewIdempotencyRepository(ctx, dbPool, workMan)

	talent := NewFakeTalent()
	portfolios := NewFakePortfolios()
	catalog := &FakeCatalog{}
	partitions := &FakePartitions{TenantID: "stawicv-tenant"}
	emails := &FakeEmails{}
	companies := &FakeCompanies{}
	if opts.Companies != nil {
		// Keep the typed field for assertions only when it is the fake.
		if fake, ok := opts.Companies.(*FakeCompanies); ok {
			companies = fake
		}
	}
	logos := &FakeCompanyLogos{}
	if opts.Logos != nil {
		if fake, ok := opts.Logos.(*FakeCompanyLogos); ok {
			logos = fake
		}
	}
	checkout := &FakeCheckout{}
	sqlDB, err := dbPool.DB(ctx, false).DB()
	require.NoError(t, err)
	ledger := billing.NewStore(sqlDB)
	var postCheckout billing.Gateway = checkout
	if opts.PostCheckout != nil {
		postCheckout = opts.PostCheckout
	}
	if opts.NoPayments {
		postCheckout = nil
	}
	if opts.MobileMoney == nil {
		opts.MobileMoney = billingtest.MobileMoney()
	}
	biz := business.NewService(business.Deps{
		PostCheckout:  postCheckout,
		PostBilling:   opts.PostBilling,
		Markets:       billing.Markets{Rates: billingtest.Rates(), MobileMoney: opts.MobileMoney},
		PostLedger:    ledger,
		Workspaces:    repository.NewWorkspaceRepository(dbPool, TestRegistry),
		Verifications: repository.NewVerificationRepository(dbPool, TestRegistry),
		Standing:      catalog,
		Posts:         repository.NewPostRepository(dbPool, PostRegistry),
		Catalog:       catalog,
		Drafts:        repository.NewPostDraftRepository(dbPool, PostRegistry),
		Partitions:    partitions,
		Emails:        emails,
		Companies:     companyProfilesOr(opts.Companies, companies),
		Logos:         companyLogosOr(opts.Logos, logos),
		Jobs:          repository.NewJobRepository(ctx, dbPool, workMan),
		Applications:  repository.NewApplicationRepository(ctx, dbPool, workMan),
		StageEvents:   repository.NewStageEventRepository(ctx, dbPool, workMan),
		Availability:  repository.NewAvailabilityRepository(ctx, dbPool, workMan),
		Interviews:    repository.NewInterviewRepository(ctx, dbPool, workMan),
		Hires:         repository.NewHireOutcomeRepository(ctx, dbPool, workMan),
		Outbox:        outbox,
		AiRuns:        repository.NewAiRunRepository(ctx, dbPool, workMan),
		Idempotency:   idem,
		Matching:      talent,
		Portfolios:    portfolios,
		Billing:       business.LedgerBillingEmitter{Prefix: "result_hire"},
		Notify: business.NotificationNotifier{
			Outbox: outbox, Notify: notifyClient, RetryBase: time.Millisecond,
			SiteBaseURL: "https://stawicv.test",
		},
		SiteBaseURL: "https://stawicv.test",
		Calendar:    calendarOr(opts.Calendar),
	})

	return ctx, &Deps{
		Svc:         biz,
		Frame:       svc,
		Outbox:      outbox,
		Idempotency: idem,
		Talent:      talent,
		Portfolios:  portfolios,
		Partitions:  partitions,
		Emails:      emails,
		Companies:   companies,
		Logos:       logos,
		Catalog:     catalog,
		Checkout:    checkout,
		Ledger:      ledger,
		cfg:         cfg,
	}
}

// TestRegistry is the workspace registry partition in tests.
var TestRegistry = repository.Registry{TenantID: "stawicv-tenant", PartitionID: "stawicv-registry"}

// PostRegistry is where free job posts live: the Stawi CV partition, the
// one every signed-in user's token names (CandidateContext).
var PostRegistry = repository.Registry{TenantID: "stawicv-tenant", PartitionID: "stawicv-partition"}

// calendarOr is cal, or the in-process fake of service_calendar's port.
func calendarOr(cal business.InterviewCalendar) business.InterviewCalendar {
	if cal != nil {
		return cal
	}
	return NewFakeInterviewCalendar()
}

// OwnerDatastore is a datastore manager on the test database as its owner
// (the service pool runs as a plain role under RLS and cannot run DDL).
func (s *ATSBaseTestSuite) OwnerDatastore(t *testing.T, deps *Deps) datastore.Manager {
	t.Helper()
	cfg := deps.cfg
	ctx, svc := frame.NewServiceWithContext(t.Context(),
		frame.WithName("ats owner"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		frame.WithDatastore(),
		frametests.WithNoopDriver(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	return svc.DatastoreManager()
}

// CandidateContext is a signed-in job seeker: their own (non-employer)
// tenancy, no role in any employer workspace.
func CandidateContext(ctx context.Context, profile string) context.Context {
	return ClaimsContext(ctx, "stawicv-tenant", "stawicv-partition", profile)
}

// ClaimsContext returns a context with tenancy claims for a recruiter.
func ClaimsContext(ctx context.Context, tenant, partition, profile string) context.Context {
	c := &security.AuthenticationClaims{
		TenantID:    tenant,
		PartitionID: partition,
		ProfileID:   profile,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject: profile,
		},
	}
	return c.ClaimsToContext(ctx)
}

// Ensure suite embedding works with testify.
var _ suite.SetupAllSuite = (*ATSBaseTestSuite)(nil)

// FakePartitions stands in for tenancy CreatePartition (an external
// platform service): each call returns a fresh child partition id and is
// recorded.
type FakePartitions struct {
	TenantID string
	mu       sync.Mutex
	Created  []string
	Live     []string
	Removed  []string
	Fail     error
	// OnCreate runs after the partition is created, before it is returned.
	OnCreate func()
}

func (f *FakePartitions) CreateWorkspacePartition(_ context.Context, _, name, _ string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return "", "", f.Fail
	}
	id := util.IDString()
	f.Created = append(f.Created, name)
	f.Live = append(f.Live, id)
	if f.OnCreate != nil {
		f.OnCreate()
	}
	return f.TenantID, id, nil
}

// RemoveWorkspacePartition records an orphan removal.
func (f *FakePartitions) RemoveWorkspacePartition(_ context.Context, partitionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Removed = append(f.Removed, partitionID)
	return nil
}

// FakeEmails is the verified emails of each profile (service-profile).
type FakeEmails struct {
	mu     sync.Mutex
	emails map[string][]string
	phones map[string][]string
}

// Verify records email as a verified address of profileID.
func (f *FakeEmails) Verify(profileID, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.emails == nil {
		f.emails = map[string][]string{}
	}
	f.emails[profileID] = append(f.emails[profileID], email)
}

// Unverified makes profileID one with no verified email.
func (f *FakeEmails) Unverified(profileID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.emails == nil {
		f.emails = map[string][]string{}
	}
	f.emails[profileID] = []string{}
}

// VerifiedContacts is what Verify/VerifyPhone/Unverified set; a profile
// never mentioned has one verified email of its own (<profile>@verified.test).
func (f *FakeEmails) VerifiedContacts(_ context.Context, profileID string) (business.VerifiedContacts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	got, ok := f.emails[profileID]
	phones := append([]string(nil), f.phones[profileID]...)
	if !ok && len(phones) == 0 {
		return business.VerifiedContacts{Emails: []string{profileID + "@verified.test"}}, nil
	}
	return business.VerifiedContacts{Emails: append([]string(nil), got...), Phones: phones}, nil
}

// VerifyPhone records phone as a verified phone (and no email) of profileID.
func (f *FakeEmails) VerifyPhone(profileID, phone string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.emails == nil {
		f.emails = map[string][]string{}
	}
	if f.phones == nil {
		f.phones = map[string][]string{}
	}
	if _, ok := f.emails[profileID]; !ok {
		f.emails[profileID] = []string{}
	}
	f.phones[profileID] = append(f.phones[profileID], phone)
}

// FakeCompanies is service-profile's institution profiles for a company
// workspace, in memory: CreateProfile is idempotent by external reference and
// UpdateProfile replaces the editable details.
type FakeCompanies struct {
	mu       sync.Mutex
	next     int
	refs     map[string]string
	profiles map[string]business.CompanyProfile
	// Fail makes every call return this error.
	Fail error
}

func (f *FakeCompanies) CreateProfile(
	_ context.Context, externalRef string, in business.CompanyProfileInput,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return "", f.Fail
	}
	if f.refs == nil {
		f.refs = map[string]string{}
	}
	if f.profiles == nil {
		f.profiles = map[string]business.CompanyProfile{}
	}
	if id := f.refs[externalRef]; id != "" {
		return id, nil
	}
	f.next++
	id := fmt.Sprintf("company-profile-%d", f.next)
	f.refs[externalRef] = id
	f.profiles[id] = business.CompanyProfile{ProfileID: id, CompanyProfileInput: in}
	return id, nil
}

func (f *FakeCompanies) GetProfile(_ context.Context, profileID string) (business.CompanyProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return business.CompanyProfile{}, f.Fail
	}
	p, ok := f.profiles[profileID]
	if !ok {
		return business.CompanyProfile{}, errors.New("company profile not found")
	}
	return p, nil
}

func (f *FakeCompanies) UpdateProfile(
	_ context.Context, profileID string, in business.CompanyProfileInput,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	if f.profiles == nil {
		return errors.New("company profile not found")
	}
	if _, ok := f.profiles[profileID]; !ok {
		return errors.New("company profile not found")
	}
	f.profiles[profileID] = business.CompanyProfile{ProfileID: profileID, CompanyProfileInput: in}
	return nil
}

func companyProfilesOr(chosen business.CompanyProfiles, fallback *FakeCompanies) business.CompanyProfiles {
	if chosen != nil {
		return chosen
	}
	return fallback
}

// FakeCompanyLogos stands in for public files media and remote logo fetching.
type FakeCompanyLogos struct {
	mu        sync.Mutex
	next      int
	Stored    []FakeStoredLogo
	Fetched   []string
	FetchData map[string][]byte
	FetchType map[string]string
	FailFetch error
	FailStore error
}

type FakeStoredLogo struct {
	Filename, ContentType string
	Data                  []byte
	URL                   string
}

func (f *FakeCompanyLogos) Store(
	_ context.Context, filename, contentType string, data []byte,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailStore != nil {
		return "", f.FailStore
	}
	f.next++
	u := fmt.Sprintf("https://files.test/files/v1/public/media/service_file/logo-%d", f.next)
	f.Stored = append(f.Stored, FakeStoredLogo{Filename: filename, ContentType: contentType, Data: append([]byte(nil), data...), URL: u})
	return u, nil
}

func (f *FakeCompanyLogos) Fetch(_ context.Context, rawURL string) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Fetched = append(f.Fetched, rawURL)
	if f.FailFetch != nil {
		return nil, "", f.FailFetch
	}
	data, ok := f.FetchData[rawURL]
	if !ok {
		data = fakeLogoPNG()
	}
	ct := f.FetchType[rawURL]
	if ct == "" {
		ct = "image/png"
	}
	return append([]byte(nil), data...), ct, nil
}

func (f *FakeCompanyLogos) StoredURL(rawURL string) bool {
	return strings.HasPrefix(strings.TrimSpace(rawURL), "https://files.test/files/v1/public/media/")
}

// fakeLogoPNG is a valid 32x32 PNG used as the default fetched/uploaded logo.
func fakeLogoPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func companyLogosOr(chosen business.CompanyLogos, fallback *FakeCompanyLogos) business.CompanyLogos {
	if chosen != nil {
		return chosen
	}
	return fallback
}
