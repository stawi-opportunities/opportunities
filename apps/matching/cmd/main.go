package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	// Embed the IANA tz database: the chainguard/static runtime image ships no
	// zoneinfo, and DIGEST_TIMEZONE would otherwise silently fall back to UTC.
	_ "time/tzdata"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/servicecatalog"
	mailboxv1connect "github.com/antinvestor/service-mailbox/apps/default/gen/mailbox/v1/mailboxv1connect"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/cache"
	framevalkey "github.com/pitabwire/frame/v3/cache/valkey"
	"github.com/pitabwire/frame/v3/client"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/setup"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	adminv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/admin/v1"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvfixes"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvreport"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	eventv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/events/v1"
	meV1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	matchersreg "github.com/stawi-opportunities/opportunities/apps/matching/service/matchers"
	dealm "github.com/stawi-opportunities/opportunities/apps/matching/service/matchers/deal"
	fundingm "github.com/stawi-opportunities/opportunities/apps/matching/service/matchers/funding"
	jobm "github.com/stawi-opportunities/opportunities/apps/matching/service/matchers/job"
	scholarshipm "github.com/stawi-opportunities/opportunities/apps/matching/service/matchers/scholarship"
	tenderm "github.com/stawi-opportunities/opportunities/apps/matching/service/matchers/tender"
	matchingv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/matching/v1"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/migrate"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/pkg/catalogquality"
	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/chatfix"
	"github.com/stawi-opportunities/opportunities/pkg/cv"
	"github.com/stawi-opportunities/opportunities/pkg/definitions"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/fairness"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
	"github.com/stawi-opportunities/opportunities/pkg/preferences"
	"github.com/stawi-opportunities/opportunities/pkg/profilecontacts"
	"github.com/stawi-opportunities/opportunities/pkg/queueurl"
	"github.com/stawi-opportunities/opportunities/pkg/redact"
	"github.com/stawi-opportunities/opportunities/pkg/reminders"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
	"github.com/stawi-opportunities/opportunities/pkg/scamguarantee"
	"github.com/stawi-opportunities/opportunities/pkg/seekerdata"
	"github.com/stawi-opportunities/opportunities/pkg/services"
	"github.com/stawi-opportunities/opportunities/pkg/setupmode"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
	"github.com/stawi-opportunities/opportunities/pkg/transparency"
)

// runCatalogFixture repairs catalog rows older ingest code left uncleaned
// (entity and shouted titles, placeholder countries, board-default deadlines,
// missing categories, ad and tracking script text in descriptions). It is
// an idempotent data fixture of the setup Job: a failure is logged and does
// not hold back the release; the next setup Job retries it.
func runCatalogFixture(ctx context.Context, dbFn func(context.Context, bool) *gorm.DB) {
	fixCtx := migrate.SystemScope(ctx, "catalog data fixture")
	rep, err := catalogfix.Run(fixCtx, dbFn(fixCtx, false))
	if err != nil {
		util.Log(ctx).WithError(err).Error("catalog data fixture failed")
		return
	}
	util.Log(ctx).WithField("titles", rep.Titles).WithField("locations", rep.Locations).
		WithField("deadlines", rep.Deadlines).WithField("categories", rep.Categories).WithField("countries", rep.Countries).
		WithField("title_employers", rep.TitleEmployers).
		WithField("regions", rep.Regions).
		WithField("procurement_notices", rep.ProcurementNotices).
		WithField("mojibake", rep.Mojibake).WithField("ad_scripts", rep.AdScripts).WithField("duplicates", rep.Duplicates).
		WithField("duplicate_references", rep.DuplicateReferences).
		Info("catalog data fixture complete")
}

// runCatalogQualityBackfill repairs, audited (admin_audit_log rows with the
// before and after values), the catalog rows stored before ingest cleaned
// them: see catalogquality. Like the catalog fixture, a failure is logged
// and does not hold back the release; the next setup Job retries it, and a
// repaired row is never changed twice. CATALOG_QUALITY_BACKFILL_ENABLED=false
// skips it.
func runCatalogQualityBackfill(ctx context.Context, cfg *candidatesconfig.CandidatesConfig, dbFn func(context.Context, bool) *gorm.DB) {
	log := util.Log(ctx)
	if !cfg.CatalogQualityBackfillEnabled {
		log.Info("catalog quality backfill: disabled")
		return
	}
	fixCtx := migrate.SystemScope(ctx, "catalog quality backfill")
	fix := &catalogquality.Backfill{DB: dbFn(fixCtx, false)}
	rep, err := fix.Run(fixCtx)
	if err != nil {
		log.WithError(err).WithField("changed_before_failure", rep.Total()).Error("catalog quality backfill failed")
		return
	}
	entry := log.WithField("posted_at", rep.PostedAt).WithField("employment_type", rep.EmploymentType).
		WithField("remote", rep.Remote).WithField("country", rep.Country).WithField("failed", rep.Failed).
		WithField("skipped", rep.Skipped)
	if rep.Failed > 0 {
		entry.Warn("catalog quality backfill complete with rows not repaired; the next setup run retries them")
		return
	}
	entry.Info("catalog quality backfill complete")
}

// runRetentionFixture expires, once and audited (catalog_repairs), the
// live listings the age retention rule expires (LISTING_RETENTION_*): no
// deadline, posted (else first seen) over the maximum age ago and not
// re-confirmed by a crawl lately, or over the ceiling. The worker keeps the
// rule current afterwards. Idempotent; a failure is logged and the next
// setup Job retries it.
func runRetentionFixture(ctx context.Context, dbFn func(context.Context, bool) *gorm.DB, p jobqueue.RetentionPolicy) {
	fixCtx := migrate.SystemScope(ctx, "listing retention fixture")
	n, err := catalogfix.ExpireStaleListings(dbFn(fixCtx, false).WithContext(fixCtx), p, time.Now())
	if err != nil {
		util.Log(ctx).WithError(err).WithField("expired", n).Error("listing retention fixture failed")
		return
	}
	util.Log(ctx).WithField("expired", n).WithField("max_age", p.MaxAge.String()).
		WithField("reconfirm_window", p.ReconfirmWindow.String()).WithField("ceiling", p.Ceiling.String()).
		Info("listing retention fixture complete")
}

// runChatFixture removes what older job side-chat left in candidate data:
// a listing folded into the CV (draft and placement profile) and the
// "You're viewing" turns added on every listing view. Idempotent; a failure
// is logged and the next setup Job retries it.
func runChatFixture(ctx context.Context, dbFn func(context.Context, bool) *gorm.DB) {
	chatCtx := migrate.SystemScope(ctx, "chat data fixture")
	rep, err := chatfix.Run(chatCtx, dbFn(chatCtx, false))
	if err != nil {
		util.Log(ctx).WithError(err).Error("chat data fixture failed")
		return
	}
	util.Log(ctx).WithField("drafts", rep.Drafts).WithField("placements", rep.Placements).
		Info("chat data fixture complete")
}

func main() {
	ctx := context.Background()

	cfg, err := oidcboot.Load[candidatesconfig.CandidatesConfig](ctx)
	if err != nil {
		util.Log(ctx).WithError(err).Fatal("candidates: config or OIDC discovery load failed")
	}
	if err := httpmw.ValidateSharedSecret("ADMIN_SHARED_SECRET", cfg.AdminSharedSecret); err != nil {
		util.Log(ctx).WithError(err).Fatal("candidates: invalid admin shared secret")
	}

	// Frame opens its migration pool only for flags it knows; fold the
	// legacy DO_DATABASE_MIGRATE in first (see setupmode.PromoteLegacyMigrate).
	setupmode.PromoteLegacyMigrate(&cfg.ConfigurationDefault)

	opts := []frame.Option{
		frame.WithConfig(&cfg),
		// The migrate step creates the vector extension under a match-all
		// system principal (migrate.SystemScope).
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	}
	ctx, svc := frame.NewServiceWithContext(ctx, opts...)
	log := util.Log(ctx)

	// Load the opportunity-kinds registry. Prefer the R2-backed
	// definitions loader (admin can edit kind YAMLs in the cluster);
	// fall back to the on-disk ConfigMap when R2 isn't configured so
	// dev/OSS deploys keep working.
	loader, err := definitions.NewR2LoaderFromEnv(ctx)
	if err != nil {
		log.WithError(err).Fatal("definitions: env config failed")
	}
	var reg *opportunity.Registry
	if loader != nil {
		if err := loader.Start(ctx); err != nil {
			log.WithError(err).Fatal("definitions: loader start failed")
		}
		reg, err = opportunity.LoadFromDefinitions(ctx, loader)
		if err != nil {
			log.WithError(err).Fatal("definitions: registry load failed")
		}
		log.WithField("kinds", reg.Known()).Info("opportunity registry: loaded from R2 definitions")
	} else {
		log.Warn("definitions: R2 not configured; falling back to OpportunityKindsDir")
		reg, err = opportunity.LoadFromDir(cfg.OpportunityKindsDir)
		if err != nil {
			log.WithError(err).Fatal("opportunity registry: load failed")
		}
		log.WithField("kinds", reg.Known()).Info("opportunity registry: loaded from disk")
	}

	// Matcher registry: per-kind preference scorers. Phase 7.5 only
	// constructs + logs; Phase 7.6/7.7 will route the candidates/match
	// pipeline through it.
	matcherReg := matchersreg.NewRegistry()
	matcherReg.Register(jobm.New())
	matcherReg.Register(scholarshipm.New())
	matcherReg.Register(tenderm.New())
	matcherReg.Register(dealm.New())
	matcherReg.Register(fundingm.New())
	log.WithField("matchers", matcherReg.Kinds()).Info("matcher registry: loaded")

	pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	dbFn := pool.DB

	// Setup Job only (argv setup/migrate, DO_SETUP, DO_MIGRATION, or legacy
	// DO_DATABASE_MIGRATE — see pkg/setupmode), then exit. The gorm models own
	// the schema; capability SQL adds triggers. Both steps carry well-known
	// names, so the legacy migrate argv runs them too.
	svc.Setup().RegisterFunc(setup.NameMigrate, func(sctx context.Context) error {
		// Product schema: catalog serving tables + candidate/matching/billing,
		// applied on Frame's migration pool (see migrate.Run).
		return migrate.Run(sctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath())
	})
	svc.Setup().RegisterFunc(setup.NameBootstrap, func(sctx context.Context) error {
		// Before the catalog fixture: it would also clear the reserved
		// country codes, unaudited.
		runCatalogQualityBackfill(sctx, &cfg, dbFn)
		runCatalogFixture(sctx, dbFn)
		runRetentionFixture(sctx, dbFn, cfg.Policy())
		runChatFixture(sctx, dbFn)
		// Ensure service-notification templates exist for this product.
		// Requires NOTIFICATION_SERVICE_URI so TemplateSave can run against
		// the platform.
		ensureNotificationTemplates(sctx, &cfg)
		// Monthly seeker plans → service-billing catalog (when configured).
		// A failure fails the Job: checkout cannot sell a plan billing does
		// not know.
		if err := syncBillingCatalog(sctx, &cfg, dbFn); err != nil {
			return err
		}
		seedRates(sctx, dbFn)
		return nil
	})
	if setupmode.ShouldMigrate(&cfg) {
		if err := svc.RunSetupForProcess(ctx, &cfg); err != nil {
			log.WithError(err).Fatal("matching: setup failed")
		}
		log.Info("matching: setup complete")
		return
	}

	if err := telemetry.Init(); err != nil {
		log.WithError(err).Warn("candidates: telemetry init failed")
	}
	// Held-listing gauges, read from the catalog on each metric collection
	// (an index-only read of the held listings, jobqueue.HeldQueueIndex).
	if _, err := telemetry.RegisterHeldQueueGauges(func(ctx context.Context) ([]telemetry.HeldQueueReading, error) {
		stats, err := jobqueue.HeldQueueStats(ctx, dbFn(ctx, true))
		if err != nil {
			return nil, err
		}
		out := make([]telemetry.HeldQueueReading, 0, len(stats))
		for _, st := range stats {
			out = append(out, telemetry.HeldQueueReading{Queue: st.Queue, Count: st.Count, Oldest: st.Oldest})
		}
		return out, nil
	}, nil, jobqueue.HeldQueuePosts, jobqueue.HeldQueueCrawled); err != nil {
		log.WithError(err).Warn("candidates: held queue gauges not registered")
	}
	// Review notice outbox gauges (pending, failed, oldest pending age),
	// read the same way.
	if _, err := telemetry.RegisterReviewNoticeGauges(func(ctx context.Context) (telemetry.ReviewNoticeReading, error) {
		st, err := postreview.ReadStats(ctx, dbFn(ctx, true))
		if err != nil {
			return telemetry.ReviewNoticeReading{}, err
		}
		return telemetry.ReviewNoticeReading{Pending: st.Pending, Failed: st.Failed, OldestPending: st.OldestPending}, nil
	}, nil); err != nil {
		log.WithError(err).Warn("candidates: review notice gauges not registered")
	}

	// --- Archive (raw CV bytes ΓåÆ R2) ---
	// Same R2 account token used by the rest of the platform; only
	// the bucket name differs.
	arch := archive.NewR2Archive(archive.R2Config{
		AccountID:       cfg.R2AccountID,
		AccessKeyID:     cfg.R2AccessKeyID,
		SecretAccessKey: cfg.R2SecretAccessKey,
		Bucket:          cfg.R2ArchiveBucket,
	})

	sqlDB, err := dbFn(ctx, false).DB()
	if err != nil {
		log.WithError(err).Fatal("candidates: unwrap PostgreSQL pool")
	}
	candStore := candidatestore.NewReader(sqlDB)
	// Match feedback (good / not for me): RLS-scoped per candidate.
	feedbackStore := matching.NewFeedbackStore(sqlDB)

	// --- AI extractor ---
	var extractor *extraction.Extractor
	infKey := firstCSVToken(cfg.InferenceAPIKey)
	infBase, infModel, infKey := extraction.ResolveInference(
		cfg.InferenceProvider, cfg.InferenceBaseURL, cfg.InferenceModel, infKey)
	// A custom provider (the in-cluster AI gateway) needs no key; only
	// hosted providers do. A disabled backend is logged loudly: without it
	// CV extraction, improvement and embedding never run.
	inferenceOK, inferenceWhy := extraction.InferenceReady(cfg.InferenceProvider, infBase, infKey)
	if !inferenceOK {
		log.WithField("reason", inferenceWhy).
			Error("candidates: AI inference disabled - CV extraction, improvement and embedding will not run")
	}
	if inferenceOK {
		embBase, embModel, embKey := extraction.ResolveEmbedding(
			cfg.EmbeddingProvider, cfg.EmbeddingBaseURL, cfg.EmbeddingModel, cfg.EmbeddingAPIKey)
		extractor = extraction.New(extraction.Config{
			BaseURL:             infBase,
			APIKey:              infKey,
			Model:               infModel,
			MaxOutputTokens:     cfg.InferenceMaxOutputTokens,
			ContextWindowTokens: cfg.InferenceContextTokens,
			EmbeddingBaseURL:    embBase,
			EmbeddingAPIKey:     embKey,
			EmbeddingModel:      embModel,
			EmbeddingDimensions: cfg.EmbeddingDimensions,
			EmbeddingInputType:  cfg.EmbeddingInputType,
			RerankBaseURL:       cfg.RerankBaseURL,
			RerankAPIKey:        cfg.RerankAPIKey,
			RerankModel:         cfg.RerankModel,
			RerankDialect:       cfg.RerankDialect,
			Registry:            reg,
			// API-key auth and the extractor's own retries: no service
			// bearer, no Frame retry underneath (outbound.Options). Each peer
			// class gets its timeout at construction: chat generation runs
			// for minutes, embeddings and rerank for seconds.
			HTTPClient: svc.HTTPClientManager().Client(ctx,
				outbound.Options(time.Duration(cfg.InferenceTimeoutSec)*time.Second)...),
			EmbeddingHTTPClient: svc.HTTPClientManager().Client(ctx,
				outbound.Options(time.Duration(cfg.EmbeddingTimeoutSec)*time.Second)...),
			// One process-wide bound on chat calls; user-facing calls run at
			// INFERENCE_PRIORITY, enrichment at extraction.PriorityBackground.
			ChatMaxConcurrency:  cfg.InferenceMaxConcurrency,
			ChatPriority:        cfg.InferencePriority,
			ChatPriorityEnabled: cfg.InferencePriorityEnabled,
		})
		log.WithField("url", redact.URL(infBase)).Info("AI extraction enabled")
	}

	// --- Production adapters (Tasks 13-17) ---
	candidateRepo := repository.NewCandidateRepository(dbFn)
	// Search speaks pgvector + JSONB directly against opportunities.
	search := httpv1.NewPostgresSearch(dbFn)
	matchSvc := httpv1.NewMatchService(candStore, search, 20)
	staleLister := adminv1.NewRepoStaleLister(candidateRepo, 500)
	// Weekly jobs digest collaborators ΓÇö non-personalised email for
	// candidates who completed signup but not checkout. The same
	// pgsearch.Search backs the match service; we reuse its handle
	// rather than redial.
	unpaidLister := adminv1.NewRepoUnpaidCandidateLister(candidateRepo, 5000)
	newJobsLister := adminv1.NewPostgresJobsLister(search.Search())
	weeklyStats := adminv1.NewPostgresWeeklyStatsLister(search.Search())

	// --- Subscription handlers ---
	// CV-pipeline handlers (cv-extract / cv-improve / cv-embed) are
	// durable Frame Queue subscribers, not Frame Events. Each calls
	// an external LLM/embedding endpoint that may take seconds and may
	// fail; the Queue gives us retry-with-backoff + per-subject dead
	// letters per the Frame async decision tree.
	//
	// Skip when extractor is unconfigured so the binary still serves
	// the upload + preferences + match endpoints in a degraded mode
	// (uploads archive but don't enrich).
	// Shared matching.Store for persisting KNN hits into candidate_matches
	// (dashboard feed) and for Path C wiring below.
	var persistStore *matching.Store
	if sqlDB != nil {
		persistStore = matching.NewStore(sqlDB)
	}

	// Platform clients for files + profile contacts (same OAuth machinery).
	// ProfileService is the canonical contact store (email / MSISDN).
	var platClients *services.Clients
	if cfg.FileServiceURI != "" || cfg.ProfileServiceURI != "" {
		var platErr error
		platClients, platErr = services.NewClients(ctx, &cfg, services.ClientConfig{
			FileURI:    cfg.FileServiceURI,
			ProfileURI: cfg.ProfileServiceURI,
			HTTPClient: svc.HTTPClientManager().Client(ctx),
		})
		if platErr != nil {
			log.WithError(platErr).Warn("platform: files/profile client init reported an error")
		}
	}

	// Notification client ΓÇö same constructs as service-profile:
	// connection.NewServiceClient ΓåÆ NotificationServiceClient ΓåÆ Send(template+payload).
	var notificationCli notificationv1connect.NotificationServiceClient
	if uri := strings.TrimSpace(cfg.NotificationServiceURI); uri != "" {
		cli, nErr := setupNotificationClient(ctx, &cfg)
		if nErr != nil {
			log.WithError(nErr).Fatal("notify: notification client")
		}
		// A seeker's message goes on the phone channels they chose in
		// Settings (notify.DecideRoute); messages that name their channel or
		// contact pass through.
		var profiles notify.ProfileGetter
		if platClients != nil && platClients.Profile != nil {
			profiles = platClients.Profile
		}
		notificationCli = notify.WithMessageChannels(cli, phoneChannelsFromConfig(&cfg),
			func(ctx context.Context, profileID string) (notify.ChannelPrefs, error) {
				return notify.MessageChannels(ctx, sqlDB, profileID)
			},
			profiles, notify.TemplateChannels(notify.SyncCatalog(notifyTemplatesFromConfig(&cfg))))
		if transient, perr := notify.ProbeSender(ctx, cli, notify.RequiredTemplateNamesFor(notifyTemplatesFromConfig(&cfg))...); perr != nil {
			if !transient {
				// A rolling deploy can start this pod just before the setup Job
				// finishes syncing new templates. Keep serving and let queued
				// notifications retry instead of crash-looping the release.
				log.WithError(perr).Error("notify: sender partition not ready; queued sends will retry until the setup Job completes")
			} else {
				log.WithError(perr).Warn("notify: notification unreachable at boot; sends retry")
			}
		}
		log.WithField("uri", redact.URL(uri)).Info("notify: service-notification client enabled")
	} else {
		log.Warn("notify: NOTIFICATION_SERVICE_URI unset ΓÇö candidate notifications will not be queued")
	}
	notifyTemplates := notify.Templates{
		MatchesReady:     cfg.MessageTemplateMatchesReady,
		MatchesFree:      cfg.MessageTemplateMatchesFree,
		MatchesDigest:    cfg.MessageTemplateMatchesDigest,
		WeeklyJobsDigest: cfg.MessageTemplateWeeklyJobsDigest,
		CVStaleNudge:     cfg.MessageTemplateCVStaleNudge,
		ATSReport:        cfg.MessageTemplateATSReport,
		PassEndingSoon:   cfg.MessageTemplatePassEndingSoon,
		PassEnded:        cfg.MessageTemplatePassEnded,

		WhatsAppFreeTeaser: cfg.WhatsAppTemplateFreeTeaser,

		RenewalDue:                cfg.MessageTemplateRenewalDue,
		ReminderDue:               cfg.MessageTemplateReminderDue,
		InterviewReminder:         cfg.MessageTemplateInterviewReminder,
		InterviewInvite:           cfg.MessageTemplateInterviewInvite,
		JobClosed:                 cfg.MessageTemplateJobClosed,
		DeadlineReminder:          cfg.MessageTemplateDeadlineReminder,
		HearBackPrompt:            cfg.MessageTemplateHearBackPrompt,
		WhatsAppRenewalDue:        cfg.WhatsAppTemplateRenewalDue,
		WhatsAppPassEnding:        cfg.WhatsAppTemplatePassEnding,
		WhatsAppPassEnded:         cfg.WhatsAppTemplatePassEnded,
		WhatsAppATSReport:         cfg.WhatsAppTemplateATSReport,
		WhatsAppCVUpdate:          cfg.WhatsAppTemplateCVUpdate,
		WhatsAppInterviewInvite:   cfg.WhatsAppTemplateInterviewInvite,
		WhatsAppInterviewBooked:   cfg.WhatsAppTemplateInterviewBooked,
		WhatsAppApplicationUpdate: cfg.WhatsAppTemplateApplicationUpdate,
		WhatsAppPostLive:          cfg.WhatsAppTemplatePostLive,
		WhatsAppPostNotApproved:   cfg.WhatsAppTemplatePostNotApproved,
		WhatsAppNewJobs:           cfg.WhatsAppTemplateNewJobs,
		WeeklyJobsDigestEnabled:   cfg.WeeklyJobsDigestEnabled,
	}
	// Send asks for a recipient's language only where these templates
	// have text in it (English otherwise); the catalog says which.
	notify.RegisterCatalog(notifyTemplates)
	// Soft ensure at runtime so a missed setup Job can self-heal without
	// blocking boot. Setup path still fails hard if ensure fails.
	if notificationCli != nil {
		if err := notify.EnsureFromConfig(ctx, notificationCli, notifyTemplates); err != nil {
			log.WithError(err).Warn("notify: runtime template ensure incomplete (re-run migrate/setup Job)")
		}
	}
	profileIDForCandidate := func(ctx context.Context, candidateID string) string {
		return notify.ProfileID(ctx, sqlDB, candidateID)
	}

	wantsMatchAlerts := func(ctx context.Context, candidateID string) bool {
		if sqlDB == nil || candidateID == "" {
			return false
		}
		on, err := candidatestore.WantsMatchAlerts(ctx, sqlDB, candidateID)
		return err == nil && on
	}
	entitlementsFor := func(ctx context.Context, candidateID string) billing.Entitlements {
		if sqlDB == nil || candidateID == "" {
			return billing.EntitlementsFor("")
		}
		planID, sub, err := matching.NewIndexStore(sqlDB).CandidatePlanAndSubscription(ctx, candidateID)
		if err != nil {
			return billing.EntitlementsFor("")
		}
		return billing.EntitlementsForProfile(sub, planID)
	}
	// Free tier (ui/data/free_tier.json), enforced server-side for unpaid
	// candidates: shortlist + locked count, no fit score / direct apply,
	// saved-jobs cap, delayed match alerts.
	freeGate := &freetier.Gate{
		Limits:    freetier.Default(),
		Tier:      freetier.SQLTier{DB: sqlDB},
		Shortlist: matching.NewStore(sqlDB),
		MinScore:  cfg.MatchingMinScore,
	}
	acceptsEmail := func(ctx context.Context, candidateID string) bool {
		if sqlDB == nil {
			return false
		}
		ok, err := candidatestore.AcceptsEmail(ctx, sqlDB, candidateID)
		return err == nil && ok
	}
	// What can be charged now besides card in USD: the day's exchange rates
	// (pkg/fx, refreshed by Trustage) and where mobile money collects.
	fxStore := fx.NewStore(dbFn)
	fxReader := fx.NewReader(fxStore)
	markets := billing.Markets{Rates: fxReader}
	if mmc := billing.NewHTTPMobileMoneyCapability(cfg.MobileMoneyCapabilityURL); mmc != nil {
		markets.MobileMoney = mmc
	} else {
		log.Warn("billing: MOBILE_MONEY_CAPABILITY_URL unset — everyone is charged in USD by card")
	}
	matchAlerts := &alerts.Dispatcher{
		Markets:   markets,
		Notify:    notificationCli,
		Templates: notifyTemplates,
		ProfileID: profileIDForCandidate,
		SiteURL:   cfg.PublicSiteURL,
		MinScore:  cfg.MatchingAlertMinScore,
		Claims:    matching.NewStore(sqlDB),
		Country: func(ctx context.Context, candidateID string) string {
			p, err := candidatestore.LoadSeekerProfile(ctx, sqlDB, candidateID)
			if err != nil || p == nil {
				return ""
			}
			return p.HomeCountry
		},
		FreeTier:    freeGate,
		DB:          dbFn,
		WantsAlerts: wantsMatchAlerts,
		Hidden:      feedbackStore.HiddenOpportunityIDs,
		RestoreFirstMatch: func(ctx context.Context, candidateID string) error {
			return candidatestore.RestoreFirstMatchAlert(ctx, sqlDB, candidateID)
		},
		WantsFirstMatch: acceptsEmail,
		WantsTeaser:     acceptsEmail,
	}
	// WhatsApp assistant (off unless its flag is on):
	// apps/matching/cmd/whatsapp.go.
	waWiring := setupWhatsApp(ctx, svc, &cfg, dbFn, sqlDB, notificationCli, freeGate)
	if len(waWiring.options) > 0 {
		svc.Init(ctx, waWiring.options...)
	}
	var weekCounter httpv1.WeekCounter
	if persistStore != nil {
		weekCounter = persistStore
	}
	prefMatchH := eventv1.NewPreferenceMatchHandler(eventv1.PreferenceMatchDeps{
		Svc:             svc,
		Match:           matchSvc,
		Matchers:        matcherReg,
		Persist:         persistStore,
		WeekCount:       weekCounter,
		Entitlements:    entitlementsFor,
		TopK:            50,
		WantsAlerts:     wantsMatchAlerts,
		NotificationCli: notificationCli,
		Templates:       notifyTemplates,
		ProfileID:       profileIDForCandidate,
		PublicSiteURL:   cfg.PublicSiteURL,
		Alerts:          matchAlerts,
		Paid:            freeGate.Paid,
	})
	// The CV pipeline, the paid report and the advice on the site share one
	// scorer; it makes no AI call.
	cvScorer := cv.NewScorer()
	// cvService is the CV upload business layer: the upload handlers and
	// the queued sectioning share it. Its collaborators are assembled
	// further down; the queue consumers only start with svc.Run.
	cvJobs := candidatestore.NewCVJobRepository(dbFn)
	cvService := &cvupload.Service{
		Jobs: cvJobs,
		Enqueue: func(ctx context.Context, envelope []byte) error {
			return svc.QueueManager().Publish(ctx, eventsv1.SubjectCVExtract, envelope)
		},
		// Each upload queues an LLM sectioning job.
		RateLimit:    cfg.CVUploadRateLimit,
		RateWindow:   cfg.CVUploadRateWindow,
		AttemptLimit: cfg.CVUploadAttemptLimit,
		Workers:      svc.WorkManager(),
	}
	if extractor != nil {
		extractH := eventv1.NewCVExtractHandler(eventv1.CVExtractDeps{
			Svc:                   svc,
			Structurer:            cvService,
			Extractor:             cvExtractorAdapter{extractor},
			Scorer:                cvScorerAdapter{cvScorer},
			ExtractorModelVersion: cfg.InferenceModel,
			ScorerModelVersion:    "cv-scorer-v2",
		})
		improveH := eventv1.NewCVImproveHandler(eventv1.CVImproveDeps{
			Svc:          svc,
			Fixes:        eventv1.ScorerFixes{Scorer: cvScorer},
			ModelVersion: cfg.InferenceModel,
		})
		embedH := eventv1.NewCVEmbedHandler(eventv1.CVEmbedDeps{
			Svc:                         svc,
			Embedder:                    embedderAdapter{extractor},
			ModelVersion:                cfg.EmbeddingModel,
			CandidateEmbeddingQueueName: cfg.CandidateEmbeddingQueueName,
		})
		// Wire the cv-pipeline as durable queue subscribers. The upload
		// HTTP handler publishes onto SubjectCVExtract; cv-extract fans
		// out to SubjectCVImprove + SubjectCVEmbed; both terminate by
		// emitting their domain events.
		//
		// Publishers cannot use push:// (Frame subscriber-only scheme).
		// Production sets CV_EMBED_QUEUE_URL=push:// for the Pub/Sub push
		// sub; publish uses gcppubsub:// via CV_EMBED_PUBLISH_URL (or derive).
		extractPub := queuePublisherURL(cfg.CVExtractQueueURL, cfg.CVExtractPublishURL, cfg.GCPProject)
		improvePub := queuePublisherURL(cfg.CVImproveQueueURL, cfg.CVImprovePublishURL, cfg.GCPProject)
		embedPub := queuePublisherURL(cfg.CVEmbedQueueURL, cfg.CVEmbedPublishURL, cfg.GCPProject)
		svc.Init(ctx,
			queueurl.RegisterPublisher(eventsv1.SubjectCVExtract, extractPub),
			queueurl.RegisterPublisher(eventsv1.SubjectCVImprove, improvePub),
			queueurl.RegisterPublisher(eventsv1.SubjectCVEmbed, embedPub),
			queueurl.RegisterPublisher(cfg.CandidateEmbeddingQueueName, cfg.CandidateEmbeddingQueueURI),
			frame.WithRegisterSubscriber(eventsv1.SubjectCVExtract, cfg.CVExtractQueueURL, extractH),
			frame.WithRegisterSubscriber(eventsv1.SubjectCVImprove, cfg.CVImproveQueueURL, improveH),
			frame.WithRegisterSubscriber(eventsv1.SubjectCVEmbed, cfg.CVEmbedQueueURL, embedH),
			frame.WithRegisterEvents(prefMatchH),
		)
	} else {
		// Even without an extractor we still want preference-update
		// re-matching, since that path runs the existing match service
		// (which uses a previously-stored embedding, not a live LLM
		// call). The upload handler still needs the cv-extract publisher
		// registered so POST /candidates/cv/upload doesn't fail; with no
		// subscriber the message lands and is dropped (or retained for
		// later replay) - explicitly degraded mode.
		extractPub := queuePublisherURL(cfg.CVExtractQueueURL, cfg.CVExtractPublishURL, cfg.GCPProject)
		svc.Init(ctx,
			queueurl.RegisterPublisher(eventsv1.SubjectCVExtract, extractPub),
			queueurl.RegisterPublisher(cfg.CandidateEmbeddingQueueName, cfg.CandidateEmbeddingQueueURI),
			frame.WithRegisterEvents(prefMatchH),
		)
		log.Warn("candidates: no extractor configured - cv-extract/improve/embed subscribers disabled; uploads will archive + enqueue but not enrich")
	}

	// Domain events matching emits but does not consume (matches-ready,
	// stale nudge, weekly digest) come back on this service's
	// events queue. Without a handler the strict events manager nacks them
	// and the queue redelivers them forever; ack them explicitly.
	// cv-improved is consumed: its fixes back GET /me/cv/fixes.
	cvFixesRepo := candidatestore.NewCVFixesRepository(dbFn)
	svc.Init(ctx, frame.WithRegisterEvents(eventv1.DomainEventHandlers(cvFixesRepo)...))

	// --- Debouncer (shared by Phase-2 and Phase-4 paths) ---
	// Constructed here so both the candidate-change consumers (Phase 2) and
	// the /api/me/* extension routes (Phase 4) share the same distributed
	// debouncer when VALKEY_URL is configured.
	var deb matching.Debouncer = matching.NewMemoryDebouncer()
	if cfg.ValkeyURL != "" {
		valkey, valkeyErr := matching.NewValkeyDebouncer(cfg.ValkeyURL)
		if valkeyErr != nil {
			log.WithError(valkeyErr).Fatal("matching: valkey debouncer init failed")
		}
		if valkey != nil {
			deb = valkey
			log.WithField("url", redact.URL(cfg.ValkeyURL)).Info("matching: valkey debouncer enabled")
		}
	}

	// Empty-state cache: Valkey when configured, so every replica sees a
	// widening's invalidation; else Frame's bounded in-memory cache.
	emptyStateRaw := cache.NewInMemoryCache()
	if cfg.ValkeyURL != "" {
		raw, rawErr := framevalkey.New(cache.WithDSN(data.DSN(cfg.ValkeyURL)))
		if rawErr != nil {
			log.WithError(rawErr).Fatal("matching: valkey empty-state cache init failed")
		}
		emptyStateRaw = raw
	}
	svc.Init(ctx, frame.WithCache(meV1.EmptyStateCacheName, emptyStateRaw))

	// Dead-letter publisher is shared by every matching queue consumer.
	svc.Init(ctx, deadLetterPublisherOption(&cfg))
	dlqPub := &queuePublisherAdapter{svc: svc}
	dlq := matchingv1.NewDLQGuard(dlqPub, eventsv1.SubjectMatchingDeadletter, cfg.MatchingDLQThreshold)

	// --- Continuous matching pipeline (Path A fan-out + Path C gap-fill) ---
	// Path A and Path C are independent flags so killing Path C does not stop live fan-out.
	needMatchPipeline := cfg.MatchingCandidateChangeEnabled || cfg.MatchingFanOutEnabled
	var (
		refanOutRef     string
		refanOutKNN     *matching.KNN
		refanOutRetirer *matching.Retirer
	)
	if needMatchPipeline {
		gdb := dbFn(ctx, false)
		sqlDBPipe, err := gdb.DB()
		if err != nil {
			log.WithError(err).Fatal("matching: unwrap sql.DB from pool")
		}

		matchStore := matching.NewStore(sqlDBPipe)
		matchEvents := matching.NewEventLog(sqlDBPipe)
		matchIdx := matching.NewIndexStore(sqlDBPipe)
		matchKNN := matching.NewKNN(sqlDBPipe)

		var rerank matching.Reranker = matching.NoopReranker{}
		if cfg.MatchingRerankerEnabled {
			rerankTimeout := time.Duration(cfg.MatchingRerankerTimeoutSeconds) * time.Second
			rerankConc := cfg.MatchingRerankerConcurrency
			if extractor != nil && extractor.RerankerVersion() != "" {
				rerank = matching.NewPooledReranker(
					matching.NewExtractorReranker(extractor, cfg.RerankTopK), rerankConc, rerankTimeout)
				log.WithField("model", extractor.RerankerVersion()).
					WithField("timeout", rerankTimeout).
					Info("matching: cross-encoder reranker enabled")
			} else {
				rerank = matching.NewPooledReranker(matching.NoopReranker{}, rerankConc, rerankTimeout)
				log.Warn("matching: reranker enabled but no rerank backend configured ΓÇö using no-op")
			}
		}

		// Path C: embedding change ΓåÆ gap-fill (independent of Path A).
		if cfg.MatchingCandidateChangeEnabled {
			candText := matchingv1.NewSQLCandidateText(sqlDBPipe)
			cc := matchingv1.NewCandidateChangeConsumer(matchingv1.CandidateChangeConsumerDeps{
				IndexStore:      matchIdx,
				KNN:             matchKNN,
				Store:           matchStore,
				EventLog:        matchEvents,
				Reranker:        rerank,
				Weights:         matching.DefaultWeights(),
				Debouncer:       deb,
				DLQ:             dlq,
				Topic:           eventsv1.TopicCandidateEmbedding,
				CandText:        candText,
				DefaultMinScore: cfg.MatchingMinScore,
				DailyCapQuery:   matching.NewPGDailyCapQuery(sqlDBPipe),
			})
			svc.Init(ctx, frame.WithRegisterSubscriber(cfg.CandidateEmbeddingQueueName, cfg.CandidateEmbeddingQueueURI, cc))
			log.Info("matching: candidate-change (Path C) enabled ΓÇö embedding queue ΓåÆ gap-fill + rerank")
		} else {
			log.Warn("matching: Path C gap-fill DISABLED (MATCHING_CANDIDATE_CHANGE_ENABLED=false)")
		}

		// Path A: new opportunity embeddings ΓåÆ FanOut (independent of Path C).
		if cfg.MatchingFanOutEnabled {
			foURI := strings.TrimSpace(cfg.OpportunityFanOutQueueURI)
			if foURI == "" {
				log.Warn("matching: MATCHING_FANOUT_ENABLED but OPPORTUNITY_FANOUT_QUEUE_URI empty; Path A not registered")
			} else {
				foRef := strings.TrimSpace(cfg.OpportunityFanOutQueueName)
				if foRef == "" {
					foRef = eventsv1.SubjectOpportunityFanOut
				}
				var fanOutTitles matching.TitleSimilarity
				if extractor != nil {
					fanOutTitles = matching.EmbeddingTitleSimilarity{Embedder: extractor}
				}
				foConsumer := matchingv1.NewOpportunityFanOutConsumer(matchingv1.OpportunityFanOutConsumerDeps{
					KNN:             matchKNN,
					Store:           matchStore,
					EventLog:        matchEvents,
					Reranker:        rerank,
					Weights:         matching.DefaultWeights(),
					DailyCap:        matching.NewPGDailyCapQuery(sqlDBPipe),
					Svc:             svc,
					DB:              sqlDBPipe,
					NotificationCli: notificationCli,
					Templates:       notifyTemplates,
					PublicSiteURL:   cfg.PublicSiteURL,
					DefaultMinScore: cfg.MatchingMinScore,
					Alerts:          matchAlerts,
					Facts:           matchKNN,
					Seekers:         candidatestore.SeekerStore{DB: sqlDBPipe},
					Titles:          fanOutTitles,
					Feedback:        matching.NewFeedbackStore(sqlDBPipe),
				})
				svc.Init(ctx, frame.WithRegisterSubscriber(foRef, foURI, foConsumer))
				// Operator re-fan-out publishes onto the queue this consumer drains.
				refanOutRef = foRef + ".refanout"
				refanOutURI := strings.TrimSpace(cfg.MatchingRefanOutPublishURI)
				if refanOutURI == "" {
					refanOutURI = foURI
				}
				svc.Init(ctx, queueurl.RegisterPublisher(refanOutRef, refanOutURI))
				refanOutKNN = matchKNN
				refanOutRetirer = &matching.Retirer{
					DB: sqlDBPipe, Facts: matchKNN, Seekers: candidatestore.SeekerStore{DB: sqlDBPipe}, Titles: fanOutTitles,
				}
				log.WithField("queue", foRef).WithField("uri", redact.URL(foURI)).
					Info("matching: Path A fan-out LIVE ΓÇö new jobs ΓåÆ conversation-grounded candidate_matches (weekly+daily caps)")
			}
		} else {
			log.Warn("matching: Path A fan-out DISABLED (MATCHING_FANOUT_ENABLED=false)")
		}
	}

	// --- HTTP mux ---
	// Auth model: JWT by default. Private routes always wrap authMW.
	// Public endpoints are registered without auth (healthz, /billing/plans,
	// webhooks, match-kinds). Resolve OIDC JWT from Frame SecurityManager
	// (OAUTH2_* when oauth2.enabled). Without authenticator, boot fails
	// unless AUTH_REQUIRE_JWT=false (local/tests only ΓÇö header fallback).
	var authenticator security.Authenticator
	if secMgr := svc.SecurityManager(); secMgr != nil {
		authenticator = secMgr.GetAuthenticator(ctx)
	}
	if authenticator != nil {
		log.Info("matching: private routes require JWT (OIDC authenticator configured)")
	} else if cfg.AuthRequireJWT {
		log.Fatal("matching: no OIDC authenticator configured ΓÇö private routes require JWT by default. Configure OIDC or set AUTH_REQUIRE_JWT=false only for local/tests")
	} else {
		log.Warn("matching: AUTH_REQUIRE_JWT=false ΓÇö private routes accept X-Candidate-ID (dev/test only; never in production)")
	}
	authMW := httpmw.NewCandidateAuth(authenticator)
	adminAuth := httpmw.AdminAuthConfig{
		Authenticator:   authenticator,
		SharedSecret:    cfg.AdminSharedSecret,
		ServiceCallers:  httpmw.ParseServiceCallers(cfg.AdminServiceCallers),
		ServiceAudience: cfg.GetResourceAudience(),
	}
	if authenticator == nil && cfg.AdminSharedSecret == "" {
		log.Warn("matching: /_admin/* has no authenticator and no ADMIN_SHARED_SECRET ΓÇö admin routes will reject all requests (fail closed)")
	}

	mux := http.NewServeMux()
	// --- Public endpoints (explicitly unauthenticated) ---
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /candidates/match-kinds", func(w http.ResponseWriter, _ *http.Request) {
		kinds := matcherReg.EnabledKinds()
		sort.Strings(kinds)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string][]string{"enabled_kinds": kinds})
	})
	// Public transparency snapshot: serves only the latest suppressed daily
	// snapshot (or {"published":false}); never reads raw ledger rows.
	var transparencyReader httpv1.TransparencyReader
	var transparencyRefresher adminv1.TransparencyRefresher
	if sqlDB != nil {
		transparencySvc := transparency.NewService(sqlDB)
		transparencyReader = transparencySvc
		transparencyRefresher = transparencySvc
	} else {
		log.Warn("transparency: DB unavailable; public snapshot and daily refresh unavailable")
	}
	mux.Handle("GET /transparency", httpv1.TransparencyHandler(httpv1.TransparencyDeps{Reader: transparencyReader}))
	// Files and profile contacts use the platform clients built above.
	var cvFiles placement.FileStore = &placement.ArchiveFileStore{Archive: arch}
	// platformFiles is the files-service store when configured (portfolio
	// photos use it when matching has no R2 credentials).
	var platformFiles *placement.FilesServiceStore
	var contactDir profilecontacts.Directory = profilecontacts.Nil{}
	if cfg.FileServiceURI != "" || cfg.ProfileServiceURI != "" {
		if platClients != nil && platClients.Files != nil {
			platformFiles = &placement.FilesServiceStore{Client: platClients.Files}
			cvFiles = platformFiles
			log.WithField("uri", redact.URL(cfg.FileServiceURI)).Info("placement: CV binaries via platform files service")
		} else if cfg.FileServiceURI != "" {
			log.Warn("placement: FILE_SERVICE_URI set but files client unavailable ΓÇö using R2 archive")
		} else {
			log.Info("placement: FILE_SERVICE_URI unset ΓÇö CV binaries use R2 archive fallback")
		}
		if platClients != nil && platClients.Profile != nil {
			contactDir = profilecontacts.New(platClients.Profile)
			log.WithField("uri", redact.URL(cfg.ProfileServiceURI)).
				Info("profilecontacts: platform ProfileService enabled for CV contact sync")
		} else if cfg.ProfileServiceURI != "" {
			log.Warn("profilecontacts: PROFILE_SERVICE_URI set but client unavailable — CV contacts stay local only")
		}
	} else {
		log.Info("placement: FILE_SERVICE_URI unset ΓÇö CV binaries use R2 archive fallback")
		log.Info("profilecontacts: PROFILE_SERVICE_URI unset — CV contacts stay local only")
	}

	// Placement profile (business): qualifications + preferences ΓåÆ summary + vector.
	placementStore := placement.NewGormStore(dbFn)
	profileCV := placement.NewGormProfileStore(dbFn)
	var matchIndexStore *matching.IndexStore
	if sqlDB != nil {
		matchIndexStore = matching.NewIndexStore(sqlDB)
	}
	var placementEmbedder placement.Embedder
	// titleSim compares seeker and listing titles for the occupation gate.
	var titleSim matching.TitleSimilarity
	if extractor != nil {
		placementEmbedder = extractor
		titleSim = matching.EmbeddingTitleSimilarity{Embedder: extractor}
	}
	placementSvc := &placement.Service{
		Store:        placementStore,
		Files:        cvFiles,
		Profiles:     profileCV,
		Embedder:     placementEmbedder,
		Svc:          svc,
		EmbedQueue:   cfg.CandidateEmbeddingQueueName,
		ModelVersion: cfg.EmbeddingModel,
	}
	if sqlDB != nil {
		placementSvc.SeekerQuery = func(ctx context.Context, candidateID string) string {
			p, err := candidatestore.LoadSeekerProfile(ctx, sqlDB, candidateID)
			if err != nil {
				util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).
					Warn("placement: seeker profile unavailable; embedding the persona summary")
				return ""
			}
			return p.QueryText()
		}
	}
	if matchIndexStore != nil {
		// Assign only a real store: a nil *IndexStore in the interface
		// field would pass placement's nil checks and panic on use.
		placementSvc.Index = matchIndexStore
	}

	cvService.Archive = arch
	cvService.Text = textExtractor{}
	cvService.Files = cvFiles
	cvService.Profiles = profileCV
	cvService.Placement = placementSvc
	cvService.Drafts = httpv1.CVDraftAdapter{Drafts: candidateRepo}
	cvService.DB = sqlDB
	cvService.Contacts = contactDir
	if extractor != nil {
		cvService.Structure = cvExtractorAdapter{extractor}
	}
	uploadDeps := httpv1.UploadDeps{CV: cvService}
	// Legacy upload/preferences/match paths require auth ΓÇö identity from JWT
	// subject (or X-Candidate-ID only when OIDC is unset in dev).
	mux.Handle("POST /candidates/cv/upload", authMW(httpv1.UploadHandler(uploadDeps)))

	// /me/cv ΓÇö dashboard + chat CV. Pipeline on PUT:
	// extract text ΓåÆ files service (file-id on profile) ΓåÆ placement summary (sync)

	// GET returns file-id + qualifications from placement summary.
	mux.Handle("PUT /me/cv", authMW(httpv1.MeCVHandler(uploadDeps)))
	mux.Handle("GET /me/cv", authMW(httpv1.MeCVGetHandler(uploadDeps)))
	// The seeker's latest CV fixes; the free plan sees the first in full.
	mux.Handle("GET /me/cv/fixes", authMW(httpv1.MeCVFixesHandler(&cvfixes.Service{Store: cvFixesRepo, Tier: freeGate, Uploads: cvJobs,
		Advisor: &cvreport.Service{DB: sqlDB, Scorer: cvScorer}})))
	mux.Handle("POST /candidates/preferences", authMW(httpv1.PreferencesHandler(svc, sqlDB)))
	mux.Handle("GET /candidates/match", authMW(httpv1.MatchHandler(httpv1.MatchDeps{
		Svc:             svc,
		ServiceCtx:      ctx,
		Store:           candStore,
		Search:          search,
		Persist:         persistStore,
		WeekCount:       weekCounter,
		Entitlements:    entitlementsFor,
		WantsAlerts:     wantsMatchAlerts,
		NotificationCli: notificationCli,
		Templates:       notifyTemplates,
		ProfileID:       profileIDForCandidate,
		PublicSiteURL:   cfg.PublicSiteURL,
		FreeTier:        freeGate,
		Alerts:          matchAlerts,
	})))

	// --- /me/subscription (dashboard summary) ---
	// The gateway HTTPRoute forwards /me/* unchanged to this backend.
	// The Phase-4 router uses /api/me/* paths which aren't exposed
	// through the gateway today, so register on the gateway-visible
	// path. A nil MatchSummarizer is acceptable ΓÇö the handler returns
	// zero counts and the dashboard renders its setup-incomplete state.
	var meSubMatches httpv1.MatchSummarizer
	if gdb := dbFn(ctx, true); gdb != nil {
		if sqlDB, dbErr := gdb.DB(); dbErr == nil {
			meSubMatches = httpv1.FreeTierSummaries{Inner: matching.NewStore(sqlDB), Gate: freeGate}
		} else {
			log.WithError(dbErr).Warn("me/subscription: sql.DB unwrap failed; counts will be zero")
		}
	}
	mux.Handle("GET /me/subscription", authMW(
		httpv1.SubscriptionHandler(httpv1.SubscriptionDeps{
			Candidates: candidateRepo,
			Matches:    meSubMatches,
		}),
	))

	// Free career tools ΓÇö value before pay (CV ATS score + vector/keyword job fitness).
	var toolsEmbedder httpv1.ToolsEmbedder
	if extractor != nil {
		toolsEmbedder = extractor
	}
	toolsDeps := httpv1.ToolsDeps{
		DB:       sqlDB,
		Embedder: toolsEmbedder,
		Index:    matchIndexStore,
	}
	mux.Handle("POST /me/tools/job-fit", authMW(httpv1.JobFitHandler(toolsDeps)))
	// The paid CV ATS report is registered after billingActivator is built (below).

	// /me/onboarding ΓÇö resumable wizard. Same handler serves GET +
	// PUT; the underlying repo type implements both interfaces.
	// authMW wraps the registration with JWT verification + subject
	// extraction; the inner middleware populates the candidate ID
	// into the request context.
	onboardingHandler := authMW(httpv1.OnboardingHandler(httpv1.OnboardingDeps{
		Drafts:    candidateRepo,
		Placement: placementSvc,
		Profiles:  profileCV,
	}))
	mux.Handle("GET /me/onboarding", onboardingHandler)
	mux.Handle("PUT /me/onboarding", onboardingHandler)
	// POST /me/chat — shared preference / intake + opportunity side-chat.
	// Always platform chat-agent; no local LLM/heuristic fallback.
	// Background loops registered once, at the end, through background.Option.
	var backgroundLoops []background.Loop
	var chatHandler http.HandlerFunc
	if cfg.ChatAgentEnabled && strings.TrimSpace(cfg.ChatAgentServiceURI) != "" {
		agentClient := chatagentclient.New(
			strings.TrimSpace(cfg.ChatAgentServiceURI),
			svc.HTTPClientManager().Client(ctx),
		)
		// Prefer authenticated S2S HTTP (OAuth audience /chat-agent) when config allows.
		// Note: OAuth is on Connect interceptors; chatagentclient is plain HTTP and
		// must set TokenSource or CreateSession/Turn go unauthenticated.
		if opts, oerr := apis.ClientOptions(ctx, &cfg, apis.ServiceTarget{
			Endpoint:  strings.TrimSpace(cfg.ChatAgentServiceURI),
			ServiceID: servicecatalog.ServiceID("chat-agent"),
		}); oerr != nil {
			util.Log(ctx).WithError(oerr).Warn("me/chat: chat-agent auth options unavailable; using plain HTTP client")
		} else if base, berr := connection.NewConnectClientBase(ctx, opts...); berr != nil {
			util.Log(ctx).WithError(berr).Warn("me/chat: chat-agent connect base failed; using plain HTTP client")
		} else if base != nil && base.Client() != nil {
			agentClient = chatagentclient.New(base.Endpoint(), base.Client())
			var ds apis.DialSettings
			for _, opt := range opts {
				opt.Apply(&ds)
			}
			if ts, terr := connection.NewOAuth2TokenSource(ctx, &ds, base.Client()); terr != nil {
				util.Log(ctx).WithError(terr).Warn("me/chat: chat-agent OAuth token source unavailable")
			} else if ts != nil {
				agentClient.TokenSource = func(c context.Context) (string, error) {
					tok, err := ts.Token()
					if err != nil {
						return "", err
					}
					if tok == nil || tok.AccessToken == "" {
						return "", fmt.Errorf("chat-agent oauth token empty")
					}
					return tok.AccessToken, nil
				}
			}
		}
		chatSessions := httpv1.NewChatSessionStore()
		chatHandler = httpv1.MeChatAgentHandler(&httpv1.MeChatAgentDeps{
			Client:    agentClient,
			Drafts:    candidateRepo,
			Placement: placementSvc,
			Profiles:  profileCV,
			Sessions:  chatSessions,
		})
		backgroundLoops = append(backgroundLoops, httpv1.SessionEndLoop(chatSessions, agentClient))
		util.Log(ctx).WithField("uri", redact.URL(cfg.ChatAgentServiceURI)).Info("me/chat: using platform chat-agent")
	} else {
		util.Log(ctx).Error("me/chat: CHAT_AGENT_ENABLED and CHAT_AGENT_SERVICE_URI are required — no local fallback")
		chatHandler = httpv1.MeChatAgentHandler(nil)
	}
	mux.Handle("POST /me/chat", authMW(chatHandler))

	// /candidates/onboard ΓÇö wizard final submit. Promotes the draft
	// into the canonical profile columns and clears the draft in one
	// transaction. The candidate's subscription tier stays "free"
	// here; service-payment flips it to "active" via webhook when
	// the checkout the wizard kicked off completes.
	onboardStore := &candidateOnboardAdapter{repo: candidateRepo}
	mux.Handle("POST /candidates/onboard", authMW(
		httpv1.CandidatesOnboardHandler(httpv1.CandidatesOnboardDeps{
			Store: onboardStore,
			// Best-effort initial-match trigger: emits PreferencesUpdatedV1
			// so the PreferenceMatchHandler gives a freshly-onboarded
			// candidate gap-fill matches even before/without a CV.
			Match: &onboardMatchTrigger{svc: svc},
			// Optional phone number → ProfileService contact (id on the row).
			Contacts: contactDir,
		}),
	))

	// /me/saved-jobs ΓÇö star/unstar. Both verbs share the same handler;
	// the handler dispatches on r.Method internally.
	var savedJobsStore *savedjobs.Store
	if gdb := dbFn(ctx, false); gdb != nil {
		if sqlDB, dbErr := gdb.DB(); dbErr == nil {
			savedJobsStore = savedjobs.NewStore(sqlDB)
		} else {
			log.WithError(dbErr).Warn("me/saved-jobs: sql.DB unwrap failed; star/unstar will 502")
		}
	}
	savedJobsHandler := authMW(httpv1.SavedJobsHandler(httpv1.SavedJobsDeps{
		Store:           savedJobsStore,
		FreeTier:        freeGate,
		Recommendations: matching.NewStore(sqlDB),
	}))
	mux.Handle("POST /me/saved-jobs", savedJobsHandler)
	mux.Handle("DELETE /me/saved-jobs/{opportunity_id}", savedJobsHandler)

	// /me/match-feedback — "Good match" / "Not for me" on a match. A
	// not-for-me vote hides the listing from the shortlist and digests.
	// nudgeRematch (set with the /api/me deps below) matches a seeker again
	// after their location nudge changed; a vote runs it on the worker pool.
	var nudgeRematch func(ctx context.Context, key string) error
	matchFeedbackHandler := authMW(httpv1.MatchFeedbackHandler(httpv1.MatchFeedbackDeps{
		Store: feedbackStore,
		Seekers: func(ctx context.Context, candidateID string) (*matching.SeekerProfile, error) {
			return candidatestore.LoadSeekerProfile(ctx, sqlDB, candidateID)
		},
		Rematch: func(reqCtx context.Context, candidateID string) {
			if nudgeRematch == nil {
				return
			}
			job := workerpool.NewJob(func(jobCtx context.Context, _ workerpool.JobResultPipe[struct{}]) error {
				if err := nudgeRematch(jobCtx, candidateID); err != nil {
					util.Log(jobCtx).WithError(err).WithField("candidate_id", candidateID).
						Warn("me/match-feedback: re-match after the location nudge changed failed")
				}
				return nil
			})
			if err := frame.SubmitJob(ctx, svc, job); err != nil {
				util.Log(reqCtx).WithError(err).WithField("candidate_id", candidateID).
					Warn("me/match-feedback: worker pool refused the re-match; the next refresh applies the nudge")
			}
		},
		Recommendations: matching.NewStore(sqlDB),
	}))
	mux.Handle("GET /me/match-feedback", matchFeedbackHandler)
	mux.Handle("PUT /me/match-feedback/{opportunity_id}", matchFeedbackHandler)
	mux.Handle("DELETE /me/match-feedback/{opportunity_id}", matchFeedbackHandler)

	// /me/opportunities ΓÇö unified feed (joins matches + saved + applications).
	// Constructs a fresh *matching.Store from the same pool the subscription
	// handler uses. Guard against nil: if the DB is unavailable, skip the
	// route rather than panic on first request ΓÇö the dashboard degrades
	// gracefully without the feed.
	if gdb := dbFn(ctx, true); gdb != nil {
		if sqlDB, dbErr := gdb.DB(); dbErr == nil {
			oppFeedStore := matching.NewStore(sqlDB)
			mux.Handle("GET /me/opportunities/{id}/apply", authMW(
				httpv1.ApplyDetailsHandler(httpv1.ApplyDetailsDeps{
					Candidates: candidateRepo,
					Store:      &httpv1.SQLApplyDetails{DB: sqlDB},
				}),
			))
			mux.Handle("GET /me/opportunities", authMW(
				httpv1.OpportunitiesHandler(httpv1.OpportunitiesDeps{Store: oppFeedStore, FreeTier: freeGate}),
			))
		} else {
			log.WithError(dbErr).Warn("me/opportunities: sql.DB unwrap failed; GET /me/opportunities not registered")
		}
	} else {
		log.Warn("me/opportunities: DB pool unavailable; GET /me/opportunities not registered")
	}

	// /me/applications ΓÇö manual apply. Writes directly to the applications
	// table via directApplicationStarter; the standalone apps/applications
	// service isn't deployed yet (see paid-flow spec, "Reality check on
	// what's already shipped").
	var appStarter httpv1.ApplicationStarter
	var appStages httpv1.StageSetter
	var outcomeStore *applications.OutcomeStore
	var autoApplyDeps httpv1.AutoApplyDeps
	trackerDeps := &httpv1.TrackerDeps{}
	if gdb := dbFn(ctx, false); gdb != nil {
		if sqlDB, dbErr := gdb.DB(); dbErr == nil {
			appStarter = &directApplicationStarter{db: sqlDB}
			appStages = applications.NewStore(sqlDB)
			outcomeStore = applications.NewOutcomeStore(sqlDB)
			trackerDeps.Store = applications.NewStore(sqlDB)
			trackerDeps.EventLog = applications.NewEventLog(sqlDB)
			trackerDeps.NotesStore = applications.NewNotesStore(sqlDB)
			trackerDeps.RemindersStore = applications.NewRemindersStore(sqlDB)
			trackerDeps.DraftsStore = applications.NewDraftStore(sqlDB)
			trackerDeps.InterviewsStore = applications.NewInterviewStore(sqlDB)
			trackerDeps.PrepsStore = applications.NewPrepStore(sqlDB)
			trackerDeps.OffersStore = applications.NewOfferStore(sqlDB)
			trackerDeps.Outcomes = outcomeStore
			if extractor != nil {
				trackerDeps.FollowupLLM = extractor
				trackerDeps.FollowupModel = infModel
			}
			var internalSubmitter applyengine.InternalSubmitter
			if atsTracker := account.NewATSApplications(ctx, strings.TrimSpace(cfg.ATSServiceURI)); atsTracker != nil {
				trackerDeps.HireApplications = atsTracker
				internalSubmitter = &httpv1.AutoApplyInternalSubmitter{
					ATS: atsTracker, Store: trackerDeps.Store, Events: trackerDeps.EventLog,
					Outcomes: outcomeStore,
				}
			}
			applyService := &applyengine.Service{
				Registry: buildAutoApplyRegistry(internalSubmitter),
				Store:    applyengine.NewStore(sqlDB),
			}
			trackerDeps.ApplyService = applyService
			autoApplyDeps = httpv1.AutoApplyDeps{
				Service:       applyService,
				Store:         trackerDeps.Store,
				Opportunities: &httpv1.SQLAutoApplyOpportunityLoader{DB: sqlDB},
			}
		} else {
			log.WithError(dbErr).Warn("me/applications: sql.DB unwrap failed; apply will 502")
		}
	}
	// Stawi Hire application stage changes from the ATS outbox: record them
	// in the seeker outcome ledger and keep the tracker projection current
	// without waiting for a tracker read.
	if outcomeStore != nil && trackerDeps.Store != nil {
		stageRef := strings.TrimSpace(cfg.ApplicationStageQueueName)
		if stageRef == "" {
			stageRef = eventsv1.SubjectApplicationStageChanged
		}
		if stageURI := strings.TrimSpace(cfg.ApplicationStageQueueURI); stageURI != "" {
			svc.Init(ctx, frame.WithRegisterSubscriber(stageRef, stageURI,
				matchingv1.NewApplicationStageConsumer(matchingv1.ApplicationStageConsumerDeps{
					Store: trackerDeps.Store, Outcomes: outcomeStore, DLQ: dlq,
				})))
			log.WithField("queue", stageRef).Info("matching: Stawi Hire application stage stream consumer registered")
		} else {
			log.Warn("matching: APPLICATION_STAGE_QUEUE_URI empty; Stawi Hire stage stream consumer disabled")
		}
	} else {
		log.Warn("matching: applications DB unavailable; Stawi Hire stage stream consumer not registered")
	}
	mux.Handle("POST /me/applications", authMW(
		httpv1.ApplicationsHandler(httpv1.ApplicationsDeps{Starter: appStarter, Store: trackerDeps.Store, Outcomes: outcomeStore, Recommendations: matching.NewStore(sqlDB)}),
	))
	// The seeker's own stage (and how they applied) for an application,
	// so it follows them to every device.
	mux.Handle("PUT /me/applications/{opportunity_id}/stage", authMW(
		httpv1.ApplicationStageHandler(httpv1.ApplicationStageDeps{Stages: appStages, Store: trackerDeps.Store, Outcomes: outcomeStore, Recommendations: matching.NewStore(sqlDB)}),
	))
	// Unified Stawi CV candidate tracker: Stawi Hire + External applications
	// in one list, with candidate confirmation and stage corrections.
	mux.Handle("GET /me/applications", authMW(httpv1.TrackerListHandler(trackerDeps)))
	mux.Handle("POST /me/applications/external", authMW(httpv1.TrackerCreateExternalHandler(trackerDeps)))
	mux.Handle("GET /me/applications/{id}", authMW(httpv1.TrackerDetailHandler(trackerDeps)))
	mux.Handle("PATCH /me/applications/{id}", authMW(httpv1.TrackerPatchHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/confirm", authMW(httpv1.TrackerConfirmHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/notes", authMW(httpv1.TrackerNoteHandler(trackerDeps)))
	mux.Handle("PATCH /me/applications/{id}/notes/{note_id}", authMW(httpv1.TrackerNoteHandler(trackerDeps)))
	mux.Handle("DELETE /me/applications/{id}/notes/{note_id}", authMW(httpv1.TrackerNoteHandler(trackerDeps)))
	mux.Handle("GET /me/applications/reminder-settings", authMW(httpv1.TrackerReminderSettingsHandler(trackerDeps)))
	mux.Handle("PATCH /me/applications/reminder-settings", authMW(httpv1.TrackerReminderSettingsHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/reminders", authMW(httpv1.TrackerReminderHandler(trackerDeps)))
	mux.Handle("PATCH /me/applications/{id}/reminders/{rid}", authMW(httpv1.TrackerReminderHandler(trackerDeps)))
	mux.Handle("DELETE /me/applications/{id}/reminders/{rid}", authMW(httpv1.TrackerReminderHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/apply-pack", authMW(httpv1.ExternalApplyPackHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/follow-up-draft", authMW(httpv1.TrackerDraftHandler(trackerDeps)))
	mux.Handle("PATCH /me/applications/{id}/drafts/{draft_id}", authMW(httpv1.TrackerDraftHandler(trackerDeps)))
	mux.Handle("GET /me/applications/{id}/interviews", authMW(httpv1.TrackerInterviewHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/interviews", authMW(httpv1.TrackerInterviewHandler(trackerDeps)))
	mux.Handle("GET /me/applications/{id}/interviews/{iid}", authMW(httpv1.TrackerInterviewHandler(trackerDeps)))
	mux.Handle("PATCH /me/applications/{id}/interviews/{iid}", authMW(httpv1.TrackerInterviewHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/interview-prep", authMW(httpv1.TrackerInterviewPrepHandler(trackerDeps)))
	mux.Handle("PATCH /me/applications/{id}/interview-prep/{prep_id}", authMW(httpv1.TrackerInterviewPrepHandler(trackerDeps)))
	mux.Handle("GET /me/applications/{id}/offer", authMW(httpv1.TrackerOfferHandler(trackerDeps)))
	mux.Handle("PUT /me/applications/{id}/offer", authMW(httpv1.TrackerOfferHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/offer-guidance", authMW(httpv1.TrackerOfferGuidanceHandler(trackerDeps)))
	mux.Handle("POST /me/applications/{id}/offer-drafts", authMW(httpv1.TrackerOfferDraftHandler(trackerDeps)))

	// Consent-first auto-apply foundations: preferences/consent, plan preview,
	// idempotent explicit submission, and status/history.
	mux.Handle("GET /me/applications/auto-apply/preferences", authMW(httpv1.AutoApplyPreferencesHandler(autoApplyDeps)))
	mux.Handle("PATCH /me/applications/auto-apply/preferences", authMW(httpv1.AutoApplyPreferencesHandler(autoApplyDeps)))
	mux.Handle("POST /me/applications/auto-apply/plan", authMW(httpv1.AutoApplyPlanHandler(autoApplyDeps)))
	mux.Handle("POST /me/applications/auto-apply/submit", authMW(httpv1.AutoApplySubmitHandler(autoApplyDeps)))
	mux.Handle("GET /me/applications/auto-apply/submissions", authMW(httpv1.AutoApplySubmissionsHandler(autoApplyDeps)))
	mux.Handle("GET /me/applications/auto-apply/submissions/{attempt_id}", authMW(httpv1.AutoApplySubmissionsHandler(autoApplyDeps)))

	// --- Billing / payments + subscription ---------------------------------
	// The gateway strips /matching, so the UI's /billing/* calls land here.
	//   GET  /billing/plans            (public)  ΓÇö plan catalog
	//   POST /billing/checkout         (auth'd)  ΓÇö start a payment
	//   GET  /billing/checkout/status  (auth'd)  ΓÇö poll a checkout
	//   POST /billing/webhook          (public)  ΓÇö service-payment callback
	//   POST /_admin/billing/reconcile (Trustage)ΓÇö reconcile pending checkouts
	//
	// Monthly seeker subscriptions in service-billing (BILLING_SUBSCRIPTIONS_URI);
	// one-time purchases are invoiced there too, so billing issues their receipts.
	billingSubs, bsErr := newConnectBilling(ctx, &cfg)
	if bsErr != nil {
		log.WithError(bsErr).Fatal("billing: subscriptions misconfigured")
	}
	var billingInvoices billing.InvoiceCollector
	if billingSubs != nil {
		billingInvoices = billingSubs
	}
	// Construct the payment gateway from BILLING_SERVICE_URI via
	// services.NewClients (co-deployed service-payment + service-billing pod,
	// dialled with the service_payment OAuth audience). When the URI is unset
	// the NopGateway keeps /billing/plans working and degrades checkout to a
	// 503 so the binary still boots in dev/test.
	var billingGateway billing.Gateway = billing.NopGateway{}
	clients, clientsErr := services.NewClients(ctx, &cfg, services.ClientConfig{
		BillingURI: cfg.BillingServiceURI,
		HTTPClient: svc.HTTPClientManager().Client(ctx),
	})
	if clientsErr != nil {
		// NewClients records the first init error but still returns the
		// partially-populated set; a nil Payment client just means we stay
		// on the NopGateway. Log and continue rather than fail boot.
		log.WithError(clientsErr).Warn("billing: service client init reported an error; checkout may be degraded")
	}
	billingEnabled := clients != nil && clients.Payment != nil
	if billingEnabled {
		billingGateway = billing.NewPaymentGateway(clients.Payment, billing.GatewayOptions{
			Partition:             billingPartition(&cfg),
			PublicSiteURL:         cfg.PublicSiteURL,
			CheckoutServiceURI:    cfg.CheckoutServiceURI,
			CheckoutInternalToken: cfg.CheckoutInternalToken,
			CheckoutPublicBaseURL: cfg.CheckoutPublicBaseURL,
			Invoices:              billingInvoices,
		})
		log.WithField("payment_uri", redact.URL(cfg.BillingServiceURI)).
			WithField("checkout_uri", redact.URL(cfg.CheckoutServiceURI)).
			WithField("checkout_token_set", strings.TrimSpace(cfg.CheckoutInternalToken) != "").
			Info("billing: payment gateway enabled (hosted checkout preferred)")
	} else {
		// Still allow hosted checkout alone when only CHECKOUT_SERVICE_URI is set.
		if strings.TrimSpace(cfg.CheckoutServiceURI) != "" {
			billingGateway = billing.NewPaymentGateway(nil, billing.GatewayOptions{
				Partition:             billingPartition(&cfg),
				PublicSiteURL:         cfg.PublicSiteURL,
				CheckoutServiceURI:    cfg.CheckoutServiceURI,
				CheckoutInternalToken: cfg.CheckoutInternalToken,
				CheckoutPublicBaseURL: cfg.CheckoutPublicBaseURL,
				Invoices:              billingInvoices,
			})
			billingEnabled = true
			log.WithField("checkout_uri", redact.URL(cfg.CheckoutServiceURI)).
				WithField("checkout_token_set", strings.TrimSpace(cfg.CheckoutInternalToken) != "").
				Info("billing: hosted checkout gateway enabled without payment client")
		} else {
			log.Warn("billing: BILLING_SERVICE_URI/CHECKOUT_SERVICE_URI unset ΓÇö checkout degraded (plans still served)")
		}
	}

	// Payment currency + message language on the caller's own profile,
	// read and written with matching's own service-account credentials (a
	// seeker token lacks the profile audience) on a short-timeout client:
	// the read sits on the checkout path. Without PROFILE_SERVICE_URI prices
	// follow the country only and /me/preferences answers 503.
	var prefs httpv1.CurrencyPreference
	prefStore, prefErr := preferences.NewServiceStore(ctx, &cfg, cfg.ProfileServiceURI)
	switch {
	case prefErr != nil:
		log.WithError(prefErr).Warn("preferences: profile client unavailable — prices follow the country only")
	case prefStore == nil:
		log.Info("preferences: PROFILE_SERVICE_URI unset — prices follow the country only")
	}
	// The phones on the caller's profile: whether mobile money can charge
	// them (the checkout currency).
	var payerPhones httpv1.PayerPhones
	if prefStore != nil {
		prefs = prefStore
		payerPhones = prefStore
	}

	var subscriptionCheckout *billing.SubscriptionCheckout
	var billingCollection billing.CollectionClient
	if billingSubs != nil {
		billingCollection = billingSubs
		subscriptionCheckout = billing.NewSubscriptionCheckout(billingSubs, billing.NewBindingStore(dbFn), cfg.PublicSiteURL).
			WithPublicBaseURL(cfg.CheckoutPublicBaseURL)
		log.WithField("billing_uri", redact.URL(cfg.BillingSubscriptionsURI)).
			Info("billing: seeker plans sold as monthly subscriptions in service-billing")
	} else {
		log.Info("billing: BILLING_SUBSCRIPTIONS_URI unset — seeker plans sold as one-month passes")
	}

	// Checkout ledger + activation share one *sql.DB-backed store. When the
	// pool is unavailable the routes still register but persistence/activation
	// degrade (the gateway calls still work; the reconciler/poller can't
	// resolve rows).
	var checkoutStore *billing.Store
	var billingActivator *billing.Activator
	if gdb := dbFn(ctx, false); gdb != nil {
		if sqlDB, dbErr := gdb.DB(); dbErr == nil {
			checkoutStore = billing.NewStore(sqlDB)
			// A second click on Subscribe reopens the open checkout instead
			// of starting a second one.
			subscriptionCheckout.WithPending(checkoutStore)
			if billingSubs != nil && strings.TrimSpace(cfg.CheckoutServiceURI) != "" {
				subscriptionCheckout.WithMonths(billingGateway, billingSubs, billing.NewHTTPCheckoutClient(
					cfg.CheckoutServiceURI, cfg.CheckoutInternalToken, cfg.CheckoutPublicBaseURL))
			}
			billingActivator = billing.NewActivator(checkoutStore, candidateRepo)
			if billingSubs != nil {
				billingActivator = billingActivator.WithSubscriptions(billingSubs, billingSubs, candidateRepo)
			}
			// $2 one-time CV ATS report vs matched jobs → email HTML attachment.
			atsReportDeps := httpv1.ATSReportDeps{
				Markets:       markets,
				Phones:        payerPhones,
				DB:            sqlDB,
				Scorer:        cvScorer,
				Gateway:       billingGateway,
				Store:         checkoutStore,
				Matches:       matching.NewStore(sqlDB),
				Notify:        notificationCli,
				Template:      cfg.MessageTemplateATSReport,
				PublicSiteURL: cfg.PublicSiteURL,
				FreeTier:      freeGate,
			}
			billingActivator = billingActivator.WithOneTimeFulfiller(&httpv1.ATSReportFulfiller{Deps: atsReportDeps})
			mux.Handle("POST /me/tools/ats-report", authMW(httpv1.ATSReportCheckoutHandler(atsReportDeps)))
			log.Info("billing: ATS report one-time product ($2) enabled")
		} else {
			log.WithError(dbErr).Warn("billing: sql.DB unwrap failed; checkout persistence + activation disabled")
		}
	}

	// Security: when real payments are enabled the webhook (which flips
	// subscriptions to paid) MUST be authenticated. Refuse to boot rather
	// than expose a forgeable, unauthenticated activation endpoint.
	if billingEnabled && cfg.BillingWebhookSecret == "" {
		log.Fatal("billing: payment gateway enabled but BILLING_WEBHOOK_SECRET is empty ΓÇö refusing to start (the activation webhook would be unauthenticated)")
	}

	var prefHandlerStore httpv1.PreferenceStore
	if prefStore != nil {
		prefHandlerStore = prefStore
	}
	prefHandler := httpv1.MePreferencesHandlerWithDeps(httpv1.MePreferencesDeps{
		Store:             prefHandlerStore,
		ActiveJobs:        matching.NewStore(sqlDB),
		MaxActiveJobLimit: matching.NormalizeActiveJobLimitMax(cfg.ActiveJobLimitMax),
	})
	mux.Handle("GET /me/preferences", authMW(prefHandler))
	mux.Handle("PUT /me/preferences", authMW(prefHandler))
	mux.Handle("GET /api/me/preferences", authMW(prefHandler))
	mux.Handle("PUT /api/me/preferences", authMW(prefHandler))

	// Public: the catalog answers anyone; a signed-in caller's preferred
	// currency is the default where their country is offered it.
	mux.Handle("GET /billing/plans", httpmw.OptionalCandidateAuth(authenticator)(
		httpv1.PlansHandler(httpv1.PlansDeps{Preferences: prefs, Phones: payerPhones, Markets: markets})))
	// The day's rates, for the other services that price in them.
	mux.Handle("GET /billing/rates", httpv1.RatesHandler(fxReader))
	// Upgrade starts the payment on the hosted checkout at once (the prompt
	// or the card page, no tap on the checkout page). nil without a
	// checkout service: the payer starts it on the page.
	var checkoutStarter billing.SessionStarter
	if strings.TrimSpace(cfg.CheckoutServiceURI) != "" {
		checkoutStarter = billing.NewHTTPCheckoutClient(
			cfg.CheckoutServiceURI, cfg.CheckoutInternalToken, cfg.CheckoutPublicBaseURL)
	}
	mux.Handle("POST /billing/checkout", authMW(
		httpv1.CheckoutHandler(httpv1.CheckoutDeps{
			Starter:               checkoutStarter,
			CheckoutPublicBaseURL: cfg.CheckoutPublicBaseURL,
			Gateway:               billingGateway,
			Store:                 checkoutStore,
			Candidates:            candidateRepo,
			Subscriptions:         subscriptionCheckout,
			Preferences:           prefs,
			Phones:                payerPhones,
			Markets:               markets,
		}),
	))
	// Status enforces ownership via the stored checkout, so it requires the
	// store; without it the handler 503s ΓÇö don't register it at all.
	if checkoutStore != nil {
		mux.Handle("GET /billing/checkout/status", authMW(
			httpv1.CheckoutStatusHandler(httpv1.CheckoutStatusDeps{
				Gateway:    billingGateway,
				Store:      checkoutStore,
				Activator:  billingActivator,
				Candidates: candidateRepo,
			}),
		))
	} else {
		log.Warn("billing/checkout/status: checkout store unavailable; route not registered")
	}

	// Subscription lifecycle (cancel end-of-period, change plan, history).
	lifecycle := httpv1.BillingLifecycleDeps{
		Candidates: candidateRepo,
		Store:      checkoutStore,
		Collection: billingCollection,
	}
	if billingSubs != nil {
		lifecycle.Invoices = billingSubs
	}
	mux.Handle("POST /billing/cancel", authMW(httpv1.CancelHandler(lifecycle)))
	// A paused subscription (period ended unpaid) pays its outstanding
	// renewal here and is restored at once.
	renewDeps := httpv1.RenewDeps{Candidates: candidateRepo}
	if billingSubs != nil {
		renewer := &billing.Renewer{
			Reader:        billingSubs,
			Collection:    billingSubs,
			Mirror:        candidateRepo,
			Plans:         billing.NewBindingStore(dbFn),
			ReturnURL:     subscriptionCheckout.ReturnURL(),
			PublicBaseURL: cfg.CheckoutPublicBaseURL,
		}
		if checkoutStore != nil {
			renewer.Ledger, renewer.Pending = checkoutStore, checkoutStore
		}
		renewDeps.Renewer = renewer
	}
	mux.Handle("POST /billing/renew", authMW(httpv1.RenewHandler(renewDeps)))
	mux.Handle("POST /billing/change-plan", authMW(httpv1.ChangePlanHandler(lifecycle)))
	mux.Handle("GET /billing/invoices", authMW(httpv1.InvoicesHandler(lifecycle)))
	// The hosted checkout hands a payer back to pay by card in USD: what to
	// start for one of their own pending checkouts.
	mux.Handle("GET /billing/checkout/alternative", authMW(httpv1.CardAlternativeHandler(lifecycle)))
	// Usage history reuses the same match summarizer as /me/subscription.
	mux.Handle("GET /billing/usage-history", authMW(httpv1.UsageHistoryHandler(meSubMatches)))
	// Webhook carries no candidate JWT (the provider can't); it is gated
	// SOLELY by the mandatory HMAC signature, so register it only when the
	// secret is configured (and we fail boot above if billing is live without
	// one).
	if cfg.BillingWebhookSecret != "" {
		mux.HandleFunc("POST /billing/webhook", httpv1.WebhookHandler(httpv1.WebhookDeps{
			Activator: billingActivator,
			Secret:    cfg.BillingWebhookSecret,
		}))
	} else {
		log.Warn("billing/webhook: BILLING_WEBHOOK_SECRET unset; webhook route not registered")
	}
	// Trustage-driven reconciler sweep ΓÇö the safety net behind the webhook.
	if checkoutStore != nil && billingActivator != nil {
		billingReconciler := billing.NewReconciler(checkoutStore, billingGateway, billingActivator, cfg.BillingReconcileBatch).
			WithFinalizer(candidateRepo)
		if billingSubs != nil {
			billingReconciler = billingReconciler.WithSubscriptionSync(billingSubs, candidateRepo)
		}
		if strings.TrimSpace(cfg.CheckoutServiceURI) != "" {
			// Refunds of seeker plan payments (passes and subscriptions)
			// end the paid period: checkout's ?include=refunds signal.
			refundReader := billing.NewHTTPCheckoutClient(cfg.CheckoutServiceURI, cfg.CheckoutInternalToken, cfg.CheckoutPublicBaseURL)
			billingReconciler = billingReconciler.WithRefundWatch(refundReader, checkoutStore, candidateRepo, billingCollection).
				WithRefundEventGrace(cfg.BillingRefundEventGrace)
		}
		mux.Handle("POST /_admin/billing/reconcile", httpmw.RequireAdmin(adminAuth, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			res, recErr := billingReconciler.Run(r.Context())
			if recErr != nil {
				log.WithError(recErr).Error("_admin/billing/reconcile: sweep failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "reconcile_failed", "billing reconcile sweep failed")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		})))
	} else {
		log.Warn("_admin/billing/reconcile: store/activator unavailable; reconcile route not registered")
	}

	// Billing subscription lifecycle events (activated, billed,
	// payment_failed, past_due, cancelled) → candidate_profiles.
	if billingSubs != nil && strings.TrimSpace(cfg.BillingLifecycleQueueURI) != "" {
		lifecycleHandler := &billing.LifecycleHandler{
			Mirror:        candidateRepo,
			Plans:         billing.NewBindingStore(dbFn),
			Collection:    billingSubs,
			ReturnURL:     subscriptionCheckout.ReturnURL(),
			PublicBaseURL: cfg.CheckoutPublicBaseURL,
		}
		if checkoutStore != nil {
			lifecycleHandler.Ledger = checkoutStore
		}
		tenantID, partitionID := cfg.BillingPartition()
		lifecycleHandler.Partition = billing.Partition{TenantID: tenantID, PartitionID: partitionID}
		if notificationCli != nil {
			// Without a notification client no reminder is sent (and the
			// event is not redelivered forever).
			lifecycleHandler.Remind = adminv1.RenewalPayReminder(adminv1.NotifySender(notificationCli),
				notifyTemplates, cfg.PublicSiteURL)
		}
		svc.Init(ctx, frame.WithRegisterSubscriber(cfg.BillingLifecycleQueueName, cfg.BillingLifecycleQueueURI, lifecycleHandler))
		log.WithField("queue", cfg.BillingLifecycleQueueName).WithField("uri", redact.URL(cfg.BillingLifecycleQueueURI)).
			Info("billing: subscription lifecycle consumer enabled")
	} else if billingSubs != nil {
		log.Warn("billing: BILLING_LIFECYCLE_QUEUE_URI unset — subscriptions are mirrored by the reconciler only")
	}

	// Trustage fires this daily: fetch, check and store the exchange rates.
	fxRefresher := newRatesRefresher(fxStore)
	mux.Handle("POST /_admin/billing/rates/refresh", httpmw.RequireAdmin(adminAuth,
		adminv1.RatesRefreshHandler(fxRefresher, fxReader.Forget)))

	// One-month passes never renew on their own: Trustage fires this hourly
	// to email holders 3 days before and after their pass ends.
	mux.Handle("POST /_admin/billing/pass_reminders", httpmw.RequireAdmin(adminAuth,
		adminv1.PassRemindersHandler(adminv1.PassRemindersDeps{
			Store:         candidateRepo,
			Send:          adminv1.NotifySender(notificationCli),
			Templates:     notifyTemplates,
			PublicSiteURL: cfg.PublicSiteURL,
			Markets:       markets,
		})))

	// POST /_admin/matches/refanout — operator re-fan-out of the live
	// catalogue after a matching rule change (docs/ops/matching-pipeline.md).
	if refanOutKNN != nil {
		mux.Handle("POST /_admin/matches/refanout",
			httpmw.RequireAdmin(adminAuth, adminv1.RefanOutHandler(adminv1.RefanOutDeps{
				Lister:           refanOutKNN,
				Publisher:        adminv1.NewQueueFanOutPublisher(svc, refanOutRef),
				MaxBatch:         cfg.MatchingRefanOutMaxBatch,
				RatePerSec:       cfg.MatchingRefanOutRatePerSec,
				Retirer:          refanOutRetirer,
				MaxRetireBatch:   cfg.MatchingRetireMaxBatch,
				MaxRetirePerCall: cfg.MatchingRetireMaxPerCall,
				MaxRetireCall:    time.Duration(cfg.MatchingRetireMaxCallSeconds) * time.Second,
			})))
	}

	// Match feedback for operators: aggregate metrics, the anonymised eval
	// export (make eval-matching EVAL_FEEDBACK_CASES=…) and the supply-gap
	// report (empty or thin shortlists by occupation and country).
	feedbackAdmin := adminv1.MatchFeedbackAdminDeps{
		Store: feedbackStore,
		Seekers: func(ctx context.Context, candidateID string) (*matching.SeekerProfile, error) {
			return candidatestore.LoadSeekerProfile(ctx, sqlDB, candidateID)
		},
		ShortlistFloor: matching.ShortlistFloor(cfg.MatchingMinScore),
	}
	mux.Handle("GET /_admin/matches/feedback/metrics",
		httpmw.RequireAdmin(adminAuth, adminv1.MatchFeedbackMetricsHandler(feedbackAdmin)))
	mux.Handle("GET /_admin/applications/outcomes/metrics",
		httpmw.RequireAdmin(adminAuth, adminv1.OutcomeMetricsHandler(adminv1.OutcomeMetricsDeps{Store: outcomeStore})))
	// Fairness audit: aggregate proxy-group match/interview metrics, exposure
	// across comparable listings, and auditable mitigation candidates. The
	// public read serves the same suppressed aggregate report; it never
	// returns candidate or listing identifiers.
	fairnessStore := fairness.NewStore(sqlDB, matching.ShortlistFloor(cfg.MatchingMinScore))
	mux.Handle("GET /_admin/fairness/report",
		httpmw.RequireAdmin(adminAuth, adminv1.FairnessReportHandler(adminv1.FairnessReportDeps{Store: fairnessStore})))
	mux.Handle("GET /public/fairness-report",
		httpv1.PublicFairnessReportHandler(httpv1.PublicFairnessDeps{Store: fairnessStore}))
	// Trustage schedules reminder delivery every minute and the job-closure
	// sweep every five minutes; each endpoint runs one bounded pass.
	if sqlDB != nil {
		outbox := applications.NewOutboxStore(sqlDB)
		if cfg.JobClosureSweepEnabled {
			sweep := &reminders.ClosureSweep{
				DB: sqlDB, Outbox: outbox, Outcomes: outcomeStore, Release: matching.NewStore(sqlDB),
				Batch: cfg.JobClosureSweepBatch, Interval: cfg.JobClosureSweepInterval,
			}
			mux.Handle("POST /_admin/applications/job-closure-sweep",
				httpmw.RequireAdmin(adminAuth, adminv1.JobClosureSweepHandler(adminv1.JobClosureSweepDeps{Runner: sweep})))
			log.WithField("batch", cfg.JobClosureSweepBatch).
				Info("job-closure-sweep: Trustage endpoint enabled")
		}
		if cfg.ReminderDeliveryEnabled {
			if notificationCli == nil {
				log.Warn("reminder-delivery: NOTIFICATION_SERVICE_URI unset — delivery endpoint disabled; queued reminders stay pending")
			} else {
				worker := &reminders.Worker{
					Outbox: outbox, Applications: applications.NewStore(sqlDB),
					Reminders:  applications.NewRemindersStore(sqlDB),
					Interviews: applications.NewInterviewStore(sqlDB),
					Signals:    emailinsight.NewStore(sqlDB),
					Notify:     notificationCli, Templates: notifyTemplates,
					ProfileID: profileIDForCandidate, SiteURL: cfg.PublicSiteURL,
					Interval: cfg.ReminderDeliveryInterval, Lease: cfg.ReminderDeliveryLease,
					Batch: cfg.ReminderDeliveryBatch, MaxAttempts: cfg.ReminderDeliveryMaxAttempts,
					RetryBase: cfg.ReminderDeliveryRetryBase, RetryCap: cfg.ReminderDeliveryRetryCap,
					Retention:      cfg.ReminderDeliveryRetention,
					QuietStartHour: cfg.ReminderQuietStartHour, QuietEndHour: cfg.ReminderQuietEndHour,
					QuietLocation: matching.LoadLocationOrUTC(cfg.ReminderQuietTimezone),
				}
				mux.Handle("POST /_admin/applications/reminders/deliver",
					httpmw.RequireAdmin(adminAuth, adminv1.ReminderDeliveryHandler(adminv1.ReminderDeliveryDeps{Runner: worker})))
				log.WithField("batch", cfg.ReminderDeliveryBatch).
					Info("reminder-delivery: Trustage endpoint enabled")
			}
		}
	} else {
		log.Warn("reminder-delivery/job-closure-sweep: DB unavailable; Trustage endpoints not registered")
	}

	// Managed-plan workbench: active subscribers, staff-recorded applications
	// and outcomes tracked in the same ledger as any other application.
	var managedWorkbench adminv1.ManagedWorkbench
	if sqlDB != nil && outcomeStore != nil {
		managedWorkbench = applications.NewManagedStore(sqlDB, outcomeStore)
	}
	managedAdmin := adminv1.ManagedAdminDeps{Workbench: managedWorkbench}
	mux.Handle("GET /_admin/managed/queue",
		httpmw.RequireAdmin(adminAuth, adminv1.ManagedQueueHandler(managedAdmin)))
	mux.Handle("POST /_admin/managed/subscribers/{candidate_id}/applications",
		httpmw.RequireAdmin(adminAuth, adminv1.ManagedRecordApplicationHandler(managedAdmin)))
	mux.Handle("POST /_admin/managed/subscribers/{candidate_id}/applications/{application_id}/outcomes",
		httpmw.RequireAdmin(adminAuth, adminv1.ManagedRecordOutcomeHandler(managedAdmin)))
	mux.Handle("GET /_admin/matches/feedback/export",
		httpmw.RequireAdmin(adminAuth, adminv1.MatchFeedbackExportHandler(feedbackAdmin)))
	mux.Handle("POST /_admin/matches/feedback/sweep",
		httpmw.RequireAdmin(adminAuth, adminv1.FeedbackSweepHandler(adminv1.FeedbackSweepDeps{
			ExpireAvoid: feedbackStore.ExpireAvoid,
			DirtyAvoid:  feedbackStore.DirtyAvoidKeys,
			Rematch: func(ctx context.Context, key string) error {
				if nudgeRematch == nil {
					return nil
				}
				return nudgeRematch(ctx, key)
			},
			ClearOldReasonText: feedbackStore.ClearOldReasonText,
		})))
	// Moderators are told of posts held for review: the notices the catalog
	// worker queues are addressed to the Stawi CV partition's alert contacts
	// (set in the admin; the partition is NOTIFICATION_SENDER_*_ID), else to
	// POST_REVIEW_MODERATOR_CONTACT_IDS (deprecated, one release), and sent
	// on each Trustage fire (definitions/trustage/posts-review-notices.json).
	moderators := postreview.ContactIDs(cfg.PostReviewModeratorContactIDs)
	alertContacts := moderation.NewAlertContactRepository(ctx, pool, svc.WorkManager())
	alertTenant, alertPartition := cfg.NotificationSenderTenantID, cfg.NotificationSenderPartitionID
	if alertTenant == "" || alertPartition == "" {
		log.Warn("matching: NOTIFICATION_SENDER_TENANT_ID / _PARTITION_ID unset — held-post alerts use " +
			"POST_REVIEW_MODERATOR_CONTACT_IDS only")
	}
	mux.Handle("POST /_admin/posts/review-notices/drain",
		httpmw.RequireAdmin(adminAuth, postreview.DrainHandler(&postreview.Sender{
			DB: dbFn, Notify: notificationCli, SiteURL: cfg.PublicSiteURL, Moderators: moderators,
			AlertContacts: func(ctx context.Context) ([]string, error) {
				if alertTenant == "" || alertPartition == "" {
					return nil, nil
				}
				// A claimless drain: the alert contacts table is tenanted.
				return alertContacts.ContactIDsFor(migrate.SystemScope(ctx, "post review alert contacts"),
					alertTenant, alertPartition)
			},
		})))
	// Scam classifier moderation sweep (Trustage, definitions/trustage/
	// moderation-scam-sweep.json): evaluates live listings with unresolved
	// scam flags and removes confirmed scams, recording reasons and handling
	// time from the first report. One bounded pass per fire; no ticker.
	var guaranteeRefunder billing.InvoiceRefunder
	var guaranteeInvoiceHistory billing.InvoiceHistory
	if billingSubs != nil {
		guaranteeRefunder = billingSubs
		guaranteeInvoiceHistory = billingSubs
	}
	guaranteeSvc := scamguarantee.NewService(dbFn, guaranteeRefunder, guaranteeInvoiceHistory)
	scamSvc := moderation.NewScamService(dbFn)
	scamSvc.OnScamConfirmed = func(hookCtx context.Context, slug string) error {
		_, err := guaranteeSvc.ProcessListing(hookCtx, slug)
		return err
	}
	mux.Handle("POST /_admin/moderation/scam-sweep",
		httpmw.RequireAdmin(adminAuth, adminv1.ScamSweepHandler(adminv1.ScamSweepDeps{Runner: scamSvc})))
	// Scam-job guarantee: pending case retries and recently confirmed scam
	// listings (Trustage, definitions/trustage/moderation-scam-guarantee.json).
	mux.Handle("POST /_admin/moderation/scam-guarantee/sweep",
		httpmw.RequireAdmin(adminAuth, adminv1.ScamGuaranteeSweepHandler(adminv1.ScamGuaranteeSweepDeps{Runner: guaranteeSvc})))
	mux.Handle("GET /_admin/moderation/scam-guarantee/metrics",
		httpmw.RequireAdmin(adminAuth, adminv1.ScamGuaranteeMetricsHandler(adminv1.ScamGuaranteeMetricsDeps{Runner: guaranteeSvc})))
	mux.Handle("GET /_admin/moderation/scam-guarantee/cases",
		httpmw.RequireAdmin(adminAuth, adminv1.ScamGuaranteeCasesHandler(adminv1.ScamGuaranteeCasesDeps{Lister: guaranteeSvc})))
	mux.Handle("GET /_admin/moderation/scam/metrics",
		httpmw.RequireAdmin(adminAuth, adminv1.ScamMetricsHandler(adminv1.ScamMetricsDeps{Runner: scamSvc})))
	// Daily public transparency snapshot (Trustage, definitions/trustage/
	// transparency-snapshot.json). One synchronous aggregate, suppress and
	// upsert pass per fire; overlap is idempotent on snapshot_date.
	mux.Handle("POST /_admin/transparency/snapshot",
		httpmw.RequireAdmin(adminAuth, adminv1.TransparencySnapshotHandler(adminv1.TransparencySnapshotDeps{Refresher: transparencyRefresher})))
	mux.Handle("GET /_admin/matches/supply-gaps",
		httpmw.RequireAdmin(adminAuth, adminv1.SupplyGapsHandler(adminv1.SupplyGapsDeps{
			Gaps: func(ctx context.Context, opt matching.SupplyGapOptions) ([]matching.SupplyGap, error) {
				return matching.SupplyGaps(ctx, sqlDB, opt)
			},
			ShortlistFloor: matching.ShortlistFloor(cfg.MatchingMinScore),
		})))

	// --- Trustage admin endpoints (shared secret or admin JWT) ---
	mux.Handle("POST /_admin/cv/stale_nudge",
		httpmw.RequireAdmin(adminAuth, adminv1.CVStaleNudgeHandler(adminv1.CVStaleNudgeDeps{
			Svc:             svc,
			Lister:          staleLister,
			Claimer:         staleLister,
			StaleAfter:      60 * 24 * time.Hour,
			NotificationCli: notificationCli,
			Templates:       notifyTemplates,
			ProfileID:       profileIDForCandidate,
			PublicSiteURL:   cfg.PublicSiteURL,
		})))
	digestLoc := matching.LoadLocationOrUTC(cfg.DigestTimezone)
	digestWeekday := matching.ParseWeekday(cfg.DigestWeeklyWeekday)
	mux.Handle("POST /_admin/candidates/weekly_jobs_digest",
		httpmw.RequireAdmin(adminAuth, adminv1.WeeklyJobsDigestHandler(adminv1.WeeklyJobsDigestDeps{
			Svc:             svc,
			Lister:          unpaidLister,
			Claimer:         candidateRepo,
			Jobs:            newJobsLister,
			Stats:           weeklyStats,
			PlansURL:        cfg.PlansURL,
			Window:          7 * 24 * time.Hour,
			JobLimit:        10,
			DefaultCadence:  cfg.DigestDefaultCadence,
			WeeklyWeekday:   digestWeekday,
			Location:        digestLoc,
			NotificationCli: notificationCli,
			Templates:       notifyTemplates,
			ProfileID:       profileIDForCandidate,
			PublicSiteURL:   cfg.PublicSiteURL,
			Hidden:          feedbackStore,
			Enabled:         cfg.WeeklyJobsDigestEnabled,
		})))

	// POST /_admin/matches/weekly_digest ΓÇö Trustage digest cron (schedule
	// is configurable in definitions/trustage/*-digest.json). Filters
	// recipients by each user's email_digest preference (daily/weekly/off)
	// and DIGEST_* env (weekday + timezone). Free/unpaid ΓåÆ weekly_jobs_digest.
	if gdb := dbFn(ctx, false); gdb != nil {
		if sqlDB, dbErr := gdb.DB(); dbErr == nil {
			activeLister := adminv1.NewRepoActiveCandidateLister(candidateRepo)
			matchStoreAdmin := matching.NewStore(sqlDB)
			mux.Handle("POST /_admin/matches/weekly_digest",
				httpmw.RequireAdmin(adminAuth, adminv1.MatchesWeeklyDigestHandler(adminv1.MatchesWeeklyDigestDeps{
					Svc:             svc,
					Active:          activeLister,
					Index:           matching.NewIndexStore(sqlDB),
					KNN:             matching.NewKNN(sqlDB),
					Store:           matchStoreAdmin,
					EventLog:        matching.NewEventLog(sqlDB),
					Reranker:        matching.NoopReranker{},
					Weights:         matching.DefaultWeights(),
					Since:           30 * 24 * time.Hour,
					DefaultMinScore: cfg.MatchingMinScore,
					AlertMinScore:   cfg.MatchingAlertMinScore,
					SemanticRecall:  cfg.MatchingSemanticRecall,
					MaxDistance:     cfg.MatchingSemanticMaxDistance,
					HardCountries:   cfg.MatchingHardGeo,
					DefaultCadence:  cfg.DigestDefaultCadence,
					WeeklyWeekday:   digestWeekday,
					Location:        digestLoc,
					Claimer:         candidateRepo,
					NotificationCli: notificationCli,
					Templates:       notifyTemplates,
					ProfileID:       profileIDForCandidate,
					PublicSiteURL:   cfg.PublicSiteURL,
					SeekerDB:        sqlDB,
					SeekerEmbedder:  placementEmbedder,
					Titles:          titleSim,
				})))
		} else {
			log.WithError(dbErr).Warn("_admin/matches/weekly_digest: sql.DB unwrap failed; route not registered")
		}
	} else {
		log.Warn("_admin/matches/weekly_digest: DB pool unavailable; route not registered")
	}

	// --- Phase-4 extension-facing /api/me/* routes (flag-gated per spec ┬º5.5) ---
	if cfg.MatchingExtensionEnabled {
		// Open *sql.DB for the new pkg/matching stores. The same pattern
		// already used by the Phase-2 fan-out wiring above.
		gdb := dbFn(ctx, false)
		sqlDB, err := gdb.DB()
		if err != nil {
			log.WithError(err).Fatal("matching: open sql.DB for /api/me/* routes")
		}
		extDeps := &meV1.Deps{
			DB:               sqlDB,
			PhoneChannels:    phoneChannelsFromConfig(&cfg),
			Matches:          matching.NewStore(sqlDB),
			MatchEvents:      matching.NewEventLog(sqlDB),
			Rules:            matching.NewRulesStore(sqlDB),
			IndexStore:       matching.NewIndexStore(sqlDB),
			KNN:              matching.NewKNN(sqlDB),
			Reranker:         matching.NoopReranker{},
			Weights:          matching.DefaultWeights(),
			Debouncer:        deb,
			IdempotencyStore: applications.NewIdempotencyStore(sqlDB, 24*time.Hour),
			DailyCap:         matching.NewPGDailyCapQuery(sqlDB),
			InvokeCounter:    &matching.PGInvokeCounter{DB: sqlDB},
			DefaultMinScore:  cfg.MatchingMinScore,
			AlertMinScore:    cfg.MatchingAlertMinScore,
			SemanticRecall:   cfg.MatchingSemanticRecall,
			MaxDistance:      cfg.MatchingSemanticMaxDistance,
			HardCountries:    cfg.MatchingHardGeo,
			Contacts:         contactDir, // platform ProfileService — sole contact store
			// Rebuild embedding on-demand when match refresh finds no vector
			// (async embed after CV upload can lag or fail silently).
			Placement:   placementSvc,
			Titles:      titleSim,
			FreeTier:    freeGate,
			EmptyStates: meV1.NewEmptyStateCache(svc.CacheManager(), meV1.EmptyStateCacheName),
			Feedback:    feedbackStore,
		}
		meV1.Mount(mux, extDeps, authMW)
		nudgeRematch = extDeps.RematchAfterNudge
		locationNudge := authMW(meV1.LocationNudgeHandler(extDeps))
		mux.Handle("GET /me/location-nudge", locationNudge)
		mux.Handle("DELETE /me/location-nudge", locationNudge)
		// Gateway-visible aliases: SPA calls /matching/me/* (same shape as
		// /me/subscription, /me/opportunities).
		mux.Handle("POST /me/matches/refresh", authMW(meV1.RefreshMatchesHandler(extDeps)))
		mux.Handle("GET /me/matches/empty-state", authMW(meV1.EmptyStateHandler(extDeps)))
		mux.Handle("GET /me/matches/summary", authMW(meV1.MatchSummaryHandler(extDeps)))
		mux.Handle("POST /me/matches/widen", authMW(meV1.WidenHandler(extDeps)))
		mux.Handle("POST /me/matches/{match_id}/dismiss", authMW(meV1.DismissMatchHandler(extDeps)))
		mux.Handle("GET /me/notifications", authMW(meV1.NotificationsHandler(extDeps)))
		mux.Handle("PUT /me/notifications", authMW(meV1.NotificationsHandler(extDeps)))
		mux.Handle("GET /me/profile-fields", authMW(meV1.ProfileFieldsHandler(extDeps)))
		mux.Handle("PUT /me/profile-fields", authMW(meV1.ProfileFieldsHandler(extDeps)))
		log.Info("matching: /api/me/* routes + /me/matches/refresh|dismiss + /me/notifications + /me/profile-fields")
	}

	// Consented talent (Stawi CV Hire). The candidate opts in or out with
	// /me/employer-discovery; the ATS lists opted-in candidates with its
	// own service token (internal role, this app's audience, a listed
	// service_name), never a user or admin token.
	mux.Handle("GET /me/employer-discovery", authMW(httpv1.EmployerDiscoveryHandler(sqlDB)))
	mux.Handle("PUT /me/employer-discovery", authMW(httpv1.EmployerDiscoveryHandler(sqlDB)))
	talentCallers := httpmw.ParseServiceCallers(cfg.TalentServiceCallers)
	mux.Handle("GET /_internal/talent", httpmw.RequireServiceCaller(authenticator, talentCallers,
		cfg.GetResourceAudience(), httpv1.TalentSearchHandler(sqlDB)))
	mux.Handle("GET /_internal/talent/consent", httpmw.RequireServiceCaller(authenticator, talentCallers,
		cfg.GetResourceAudience(), httpv1.TalentConsentHandler(sqlDB)))
	// The ATS (a talent caller) asks whether a free post is live before it
	// takes an application to it, and reads an employer workspace's catalog
	// moderation standing for the employer verification checks.
	mux.Handle("GET /_internal/listings/live", httpmw.RequireServiceCaller(authenticator, talentCallers,
		cfg.GetResourceAudience(), httpv1.ListingLiveHandler(sqlDB)))
	mux.Handle("GET /_internal/employers/standing", httpmw.RequireServiceCaller(authenticator, talentCallers,
		cfg.GetResourceAudience(), httpv1.EmployerStandingHandler(sqlDB)))

	// Portfolio ("My work"): seeker photos, past work and links. Photos are
	// private: served only through signed URLs handed to the owner and,
	// via the ATS (which checks the application and its consent), to
	// employers the seeker applied to.
	portfolioSvc := newPortfolioService(ctx, &cfg, dbFn, platformFiles)
	httpv1.PortfolioRoutes{
		Seeker: authMW,
		Internal: func(h http.Handler) http.Handler {
			return httpmw.RequireServiceCaller(authenticator, talentCallers, cfg.GetResourceAudience(), h)
		},
		Admin: func(h http.Handler) http.Handler { return httpmw.RequireAdmin(adminAuth, h) },
	}.Register(mux, portfolioSvc)

	// Connected email insights (shared Mailbox Service consumer): candidate
	// settings UI/API, leased event-stream worker and account export/delete.
	var emailSvc *emailinsight.Service
	var emailLoops []background.Loop
	if sqlDB != nil {
		var mailboxClient emailinsight.MailboxClient
		if uri := strings.TrimSpace(cfg.MailboxServiceURI); uri != "" {
			httpClient := svc.HTTPClientManager().Client(ctx, client.WithHTTPTimeout(45*time.Second))
			cli, mErr := connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
				Endpoint:  uri,
				ServiceID: servicecatalog.ServiceMailbox,
			}, mailboxv1connect.NewMailboxServiceClient, apis.WithHTTPClient(httpClient))
			if mErr != nil {
				log.WithError(mErr).Error("email-insight: mailbox client unavailable; connected email disabled")
			} else {
				mailboxClient = cli
				log.WithField("uri", redact.URL(uri)).Info("email-insight: shared Mailbox Service client enabled")
			}
		} else {
			log.Warn("email-insight: MAILBOX_SERVICE_URI unset — connected email settings and worker disabled")
		}
		oauthProviders := make([]string, 0)
		for _, raw := range strings.Split(cfg.MailboxOAuthProviders, ",") {
			if p := strings.ToLower(strings.TrimSpace(raw)); p != "" {
				oauthProviders = append(oauthProviders, p)
			}
		}
		emailStore := emailinsight.NewStore(sqlDB)
		emailSvc = &emailinsight.Service{
			Store:               emailStore,
			Mailbox:             mailboxClient,
			Applications:        applications.NewStore(sqlDB),
			Outcomes:            outcomeStore,
			OAuthProviders:      oauthProviders,
			PublicSiteURL:       cfg.PublicSiteURL,
			DefaultBackfillDays: cfg.EmailInsightBackfillDays,
			Now:                 time.Now,
		}
		if mailboxClient != nil && cfg.EmailInsightEnabled {
			var classifier emailinsight.Classifier
			if extractor != nil {
				classifier = &emailinsight.LLMClassifier{LLM: extractor}
			}
			if classifier == nil {
				log.Warn("email-insight: worker disabled — AI inference is not configured (mailbox events will wait)")
			} else {
				worker := &emailinsight.Worker{
					Store:              emailStore,
					Mailbox:            mailboxClient,
					Classifier:         classifier,
					Applications:       applications.NewStore(sqlDB),
					Outcomes:           outcomeStore,
					Outbox:             applications.NewOutboxStore(sqlDB),
					Interval:           cfg.EmailInsightInterval,
					Lease:              cfg.EmailInsightLease,
					EventsLimit:        int32(cfg.EmailInsightEventsLimit),
					Batch:              cfg.EmailInsightBatch,
					MaxPages:           cfg.EmailInsightMaxPages,
					AutoApplyThreshold: cfg.EmailInsightAutoApply,
					MinConfidence:      cfg.EmailInsightMinConfidence,
					// Prompts stay off (WhatsApp path waits for P1-09).
				}
				emailLoops = append(emailLoops, worker.Loop())
				log.WithField("interval", cfg.EmailInsightInterval.String()).Info("email-insight: mailbox event worker enabled")
			}
		}
		emailinsight.Routes{Seeker: authMW}.Register(mux, emailSvc)
	}

	// Settings, Account: delete everything the seeker owns here, or download
	// it. The sign-in account itself stays with the profile service.
	accountSvc := &account.Service{
		Store:     seekerdata.NewStore(dbFn),
		Portfolio: portfolioSvc,
		Mailbox:   emailSvc,
	}
	if checkoutStore != nil {
		accountSvc.Payments = checkoutStore
	}
	if platformFiles != nil {
		accountSvc.CVFiles = &placement.FilesObjects{Store: platformFiles}
	}
	if bucket := strings.TrimSpace(cfg.R2AttachmentsBucket); bucket != "" {
		blobs, berr := applications.NewR2BlobStore(applications.R2BlobConfig{
			AccountID: cfg.R2AccountID, AccessKeyID: cfg.R2AccessKeyID, SecretAccessKey: cfg.R2SecretAccessKey, Bucket: bucket,
		})
		if berr != nil {
			log.WithError(berr).Fatal("account: attachments store")
		}
		accountSvc.Attachments = blobs
	}
	if ats := account.NewATSApplications(ctx, strings.TrimSpace(cfg.ATSServiceURI)); ats != nil {
		accountSvc.OnSite = ats
	} else {
		log.Warn("account: ATS_SERVICE_URI unset; account delete is refused (applications to employers would be left)")
	}
	httpv1.AccountRoutes{Seeker: authMW}.Register(mux, accountSvc)

	// Hire stories: a seeker records explicit written consent for a verified
	// hired outcome, admins publish a sealed story only from a recorded
	// consent, and the public read serves only stories with active consent.
	hireStoryDeps := httpv1.HireStoryDeps{Store: hirestories.NewStore(dbFn)}
	mux.Handle("GET /me/hire-story-consent", authMW(httpv1.MeHireStoryConsentHandler(hireStoryDeps)))
	mux.Handle("PUT /me/hire-story-consent/{application_id}", authMW(httpv1.MeHireStoryConsentHandler(hireStoryDeps)))
	mux.Handle("DELETE /me/hire-story-consent/{application_id}", authMW(httpv1.MeHireStoryConsentHandler(hireStoryDeps)))
	mux.Handle("GET /public/hire-stories", httpv1.PublicHireStoriesHandler(hireStoryDeps))
	mux.Handle("POST /_admin/hire-stories/publish",
		httpmw.RequireAdmin(adminAuth, httpv1.AdminPublishHireStoryHandler(hireStoryDeps)))

	// definitions.changed.v1 broadcast ΓÇö invalidates the loader cache
	// and live-rebuilds the kind registry on admin edits. Registered as
	// a separate Init pass so it doesn't tangle with the flag-gated CV
	// subscriber wiring above.
	if loader != nil {
		rebuild := func(ctx context.Context) error {
			fresh, err := opportunity.LoadFromDefinitions(ctx, loader)
			if err != nil {
				return err
			}
			reg.Replace(fresh)
			return nil
		}
		svc.Init(ctx, frame.WithRegisterEvents(definitions.NewBroadcastConsumer(loader, rebuild)))
		if mgr := svc.EventsManager(); mgr != nil {
			mgr.SetStrict(false)
		}
		log.WithField("topic", eventsv1.TopicDefinitionsChanged).Info("definitions: broadcast consumer wired")
	}

	// Trustage-scheduled matching sweeps: delayed match alerts, placement and
	// candidate re-embeds and the CV structure reaper each run one bounded
	// pass per fire (no in-process ticker). Routes are registered here so all
	// admin endpoints stay behind the shared admin auth.
	reembedDeps := &meV1.Deps{DB: sqlDB, Placement: placementSvc}
	placementReembed := &placement.ReembedWorker{
		DB: dbFn,
		Reembed: func(ctx context.Context, candidateID string) error {
			return meV1.ReembedCandidate(ctx, reembedDeps, candidateID)
		},
	}
	if sqlDB != nil {
		mux.Handle("POST /_admin/matches/alerts/sweep",
			httpmw.RequireAdmin(adminAuth, adminv1.MatchAlertSweepHandler(adminv1.MatchAlertSweepDeps{Runner: matchAlerts})))
		mux.Handle("POST /_admin/candidates/placement-reembed/sweep",
			httpmw.RequireAdmin(adminAuth, adminv1.PlacementReembedSweepHandler(adminv1.PlacementReembedSweepDeps{Runner: placementReembed})))
		mux.Handle("POST /_admin/cv/structure/reap",
			httpmw.RequireAdmin(adminAuth, adminv1.CVStructureReaperHandler(adminv1.CVStructureReaperDeps{
				Runner: cvupload.ReaperRunner{Jobs: cvJobs},
			})))
		if cfg.CandidateReembedEnabled && extractor != nil {
			candidateReembedder := &matchingv1.CandidateReembedder{
				DB: sqlDB, Index: matching.NewIndexStore(sqlDB), Embedder: extractor,
				// Persona-owned vectors are rebuilt by the placement re-embed
				// sweep, from the persona.
				QueuePersona: func(ctx context.Context, candidateID string) error {
					// A fresh reason per claim: a candidate whose vector goes
					// stale again is queued again, not deduped against an
					// earlier, settled rebuild (the claim lease already stops
					// duplicates).
					return placement.EnqueueReembed(dbFn(ctx, false).WithContext(ctx), candidateID,
						fmt.Sprintf("embed-version-%d-%s", matching.CandidateEmbedVersion, util.IDString()))
				},
				Batch: cfg.CandidateReembedBatch, Interval: cfg.CandidateReembedInterval,
			}
			mux.Handle("POST /_admin/candidates/reembed/sweep",
				httpmw.RequireAdmin(adminAuth, adminv1.CandidateReembedSweepHandler(adminv1.CandidateReembedSweepDeps{Runner: candidateReembedder})))
			log.Info("candidate-reembed: Trustage endpoint enabled")
		} else {
			log.Info("candidate-reembed: disabled or no extractor; Trustage endpoint not registered")
		}
	} else {
		log.Warn("matching sweeps: DB unavailable; Trustage endpoints not registered")
	}

	svc.Init(ctx, frame.WithHTTPHandler(mux))
	// Remaining frame-managed background loops: chat session end, WhatsApp
	// session purge, email-insight mailbox polling and the R2 definitions
	// refresh. Periodic matching sweeps above run on Trustage.
	loops := append(backgroundLoops, waWiring.loops...)
	loops = append(loops, emailLoops...)
	if loader != nil {
		loops = append(loops, loader.Loop())
	}
	svc.Init(ctx, background.Option(loops...))

	if err := svc.Run(ctx, ""); err != nil {
		log.WithError(err).Error("candidates: service run failed")
		os.Exit(1)
	}
}

// --- Adapters ΓÇö wire concrete pkg/* types to the v1 handler interfaces. ---

// queuePublisherAdapter bridges *frame.Service to matchingv1.DeadLetterPublisher.
// It publishes raw bytes directly onto the named queue subject so the DLQGuard
// can drop poisoned messages without re-encoding them.
type queuePublisherAdapter struct{ svc *frame.Service }

// deadLetterPublisherOption registers the publisher the DLQ guard writes to.
// The queue manager resolves SubjectMatchingDeadletter as a publisher name,
// so it must be registered or every dead-letter publish fails.
func deadLetterPublisherOption(cfg *candidatesconfig.CandidatesConfig) frame.Option {
	return queueurl.RegisterPublisher(eventsv1.SubjectMatchingDeadletter, cfg.MatchingDeadletterQueueURL)
}

func (a *queuePublisherAdapter) Publish(ctx context.Context, subject string, payload []byte) error {
	return a.svc.QueueManager().Publish(ctx, subject, payload)
}

// onboardMatchTrigger satisfies httpv1.OnboardMatchTrigger by emitting a
// PreferencesUpdatedV1 event onto the preferences-updated topic. The
// PreferenceMatchHandler (a Frame Events subscriber) consumes it and runs
// the match pipeline for each opted-in kind, so a candidate gets initial
// gap-fill matches immediately after onboarding ΓÇö even before a CV lands.
//
// OptIns is keyed by the candidate's selected kinds (empty job_types ΓåÆ
// fall back to "job"); the values are empty JSON objects since onboarding
// doesn't collect kind-specific preference blobs yet.
type onboardMatchTrigger struct{ svc *frame.Service }

func (t *onboardMatchTrigger) TriggerInitialMatch(ctx context.Context, candidateID string, kinds []string) error {
	if len(kinds) == 0 {
		kinds = []string{"job"}
	}
	optIns := make(map[string]json.RawMessage, len(kinds))
	for _, k := range kinds {
		optIns[k] = json.RawMessage(`{}`)
	}
	payload := eventsv1.PreferencesUpdatedV1{
		CandidateID: candidateID,
		OptIns:      optIns,
		UpdatedAt:   time.Now().UTC(),
	}
	env := eventsv1.NewEnvelope(eventsv1.TopicCandidatePreferencesUpdated, payload)
	return t.svc.EventsManager().Emit(ctx, eventsv1.TopicCandidatePreferencesUpdated, env)
}

type textExtractor struct{}

func (textExtractor) FromPDF(ctx context.Context, b []byte) (string, error) {
	return extraction.ExtractTextFromPDFContext(ctx, b)
}
func (textExtractor) FromDOCX(_ context.Context, b []byte) (string, error) {
	return extraction.ExtractTextFromDOCX(b)
}
func (textExtractor) FromDOC(_ context.Context, b []byte) (string, error) {
	return extraction.ExtractTextFromDOC(b)
}

// firstCSVToken returns the first non-empty comma-separated token (for
// multi-key inference secrets shared with chat-agent).
func firstCSVToken(s string) string {
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			return p
		}
	}
	return ""
}

// queuePublisherURL picks a Frame-legal publisher URL.
// Prefer explicit publishURL; otherwise if queueURL is push://topic derive
// gcppubsub://project/topic using GCP project; otherwise reuse queueURL
// (mem/nats/gcppubsub are valid for both publish and subscribe).
func queuePublisherURL(queueURL, publishURL, gcpProject string) string {
	if p := strings.TrimSpace(publishURL); p != "" {
		return p
	}
	q := strings.TrimSpace(queueURL)
	if q == "" {
		return q
	}
	u, err := url.Parse(q)
	if err != nil || u == nil {
		return q
	}
	if !strings.EqualFold(u.Scheme, "push") {
		return q
	}
	topic := strings.TrimSpace(u.Host)
	if topic == "" {
		topic = strings.Trim(strings.TrimPrefix(u.Path, "/"), "/")
	}
	project := strings.TrimSpace(gcpProject)
	if project == "" {
		project = strings.TrimSpace(os.Getenv("GCP_PROJECT"))
	}
	if project == "" || topic == "" {
		// Fall back to in-process so startup does not hard-fail when
		// project is missing; async cross-instance delivery is degraded.
		return "mem://" + topic
	}
	return "gcppubsub://" + project + "/" + topic
}

type cvExtractorAdapter struct{ e *extraction.Extractor }

func (a cvExtractorAdapter) ExtractCV(ctx context.Context, text string) (*extraction.CVFields, error) {
	return a.e.ExtractCV(ctx, text)
}

// cvScorerAdapter bridges cv.Scorer ΓåÆ eventv1.CVScorer.
// cv.Scorer.Score returns *cv.CVStrengthReport; we map its Components +
// OverallScore into the handler's local ScoreComponents type.
type cvScorerAdapter struct{ s *cv.Scorer }

func (a cvScorerAdapter) Score(ctx context.Context, cvText string, fields *extraction.CVFields, targetRole string) *eventv1.ScoreComponents {
	rep := a.s.Score(ctx, cvText, fields, targetRole)
	return &eventv1.ScoreComponents{
		ATS:      rep.Components.ATS,
		Keywords: rep.Components.Keywords,
		Impact:   rep.Components.Impact,
		RoleFit:  rep.Components.RoleFit,
		Clarity:  rep.Components.Clarity,
		Overall:  rep.OverallScore,
	}
}

type embedderAdapter struct{ e *extraction.Extractor }

func (a embedderAdapter) Embed(ctx context.Context, text string) ([]float32, error) {
	return a.e.Embed(ctx, text)
}

// candidateOnboardAdapter satisfies httpv1.CandidatesOnboardStore by
// running the wizard-finalisation work inside a single
// CandidateRepository.Transaction. The transaction guarantees the
// canonical profile update and the draft clear commit together ΓÇö a
// crash between them otherwise leaves a "completed onboarding but
// the draft still says step 2" state that confuses the resume path.
type candidateOnboardAdapter struct {
	repo *repository.CandidateRepository
}

func (a *candidateOnboardAdapter) OnboardAtomically(ctx context.Context, profileID string, mutate func(*domain.CandidateProfile)) (string, error) {
	var candidateID string
	err := a.repo.Transaction(ctx, func(txRepo *repository.CandidateRepository) error {
		// profileID is JWT sub (platform person). Job-seeker row is separate
		// (candidate_profiles.id product-local, profile_id = JWT sub).
		cand, err := txRepo.EnsureByProfileID(ctx, profileID)
		if err != nil {
			return fmt.Errorf("job seeker ensure: %w", err)
		}
		mutate(cand)
		// Named columns only: a full-row save would write back the billing
		// columns read above and undo a payment activated meanwhile.
		if err := txRepo.SaveOnboarding(ctx, cand); err != nil {
			return fmt.Errorf("candidate update: %w", err)
		}
		// Keep the preference-chat transcript available for later refine.
		// Wizard step advances to 3; fields stay as a snapshot for resume.
		if err := preserveChatAfterOnboard(ctx, txRepo, cand.ID, cand); err != nil {
			return fmt.Errorf("preserve chat session: %w", err)
		}
		candidateID = cand.ID
		return nil
	})
	return candidateID, err
}

// preserveChatAfterOnboard writes a completed-session envelope so the
// conversation remains available after profile promotion (refine later).
func preserveChatAfterOnboard(ctx context.Context, repo *repository.CandidateRepository, candidateID string, cand *domain.CandidateProfile) error {
	raw, err := repo.GetOnboardingDraft(ctx, candidateID)
	if err != nil {
		return err
	}
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	var prior struct {
		Messages []msg `json:"messages"`
	}
	if len(raw) > 0 && string(raw) != "{}" {
		_ = json.Unmarshal(raw, &prior)
	}
	fields := map[string]any{
		"target_job_title":    cand.TargetJobTitle,
		"experience_level":    cand.ExperienceLevel,
		"job_search_status":   cand.JobSearchStatus,
		"preferred_regions":   decodeStringList(cand.PreferredRegions),
		"preferred_languages": decodeStringList(cand.Languages),
		"job_types":           decodeStringList(cand.PreferredRoles),
		"country":             strings.TrimSpace(cand.PreferredCountries),
		"plan":                cand.PlanID,
	}
	env := map[string]any{
		"step":       3,
		"fields":     fields,
		"messages":   prior.Messages,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	}
	out, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return repo.SetOnboardingDraft(ctx, candidateID, out)
}

// decodeStringList parses JSON arrays or comma/semicolon-separated text
// used on candidate_profiles preference columns.
func decodeStringList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(s), &arr); err == nil {
			return arr
		}
	}
	sep := ","
	if strings.Contains(s, ";") && !strings.Contains(s, ",") {
		sep = ";"
	}
	var out []string
	for _, p := range strings.Split(s, sep) {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// buildAutoApplyRegistry wires the adapter registry. Core endpoints never
// branch on provider names; detected ATS adapters are registered here.
func buildAutoApplyRegistry(internal applyengine.InternalSubmitter) *applyengine.Registry {
	reg := applyengine.NewRegistry()
	if err := reg.Register(&applyengine.InternalAdapter{Submitter: internal}); err != nil {
		util.Log(context.Background()).WithError(err).Warn("auto-apply: internal adapter not registered")
	}
	for _, platform := range []string{"greenhouse", "lever", "workable", "ashby", "smartrecruiters", "workday"} {
		if err := reg.Register(applyengine.ATSAdapter{Platform: platform}); err != nil {
			util.Log(context.Background()).WithError(err).WithField("platform", platform).
				Warn("auto-apply: ATS adapter not registered")
		}
	}
	if err := reg.RegisterFallback(applyengine.ExternalAdapter{}); err != nil {
		util.Log(context.Background()).WithError(err).Warn("auto-apply: external adapter not registered")
	}
	return reg
}

// directApplicationStarter is the pragmatic ApplicationStarter while
// apps/applications isn't deployed as its own service. It writes
// directly to the shared `applications` table via pkg/applications.Store.
//
// Idempotent: if the (candidate, opportunity) pair already has an
// application row, StartApplication returns the existing row's ID and
// submitted_at rather than 409-ing. This mirrors the idempotent style
// the rest of the /me/* surface uses.
//
// Status is applications.StatusSubmitted (valid state machine), not the
// invalid "applied" string. candidate_matches is flipped to applied when
// a match row exists for the pair.
//
// match_id is NOT NULL in the schema. We do a best-effort lookup of an
// existing match_id from candidate_matches for the pair; if nothing is
// found we synthesise one ("manual_"+xid) so the insert can proceed.
type directApplicationStarter struct {
	db *sql.DB
}

func (a *directApplicationStarter) StartApplication(ctx context.Context, candidateID, opportunityID, method string) (string, time.Time, error) {
	if a.db == nil {
		return "", time.Time{}, fmt.Errorf("applications: sql.DB unavailable")
	}

	// Best-effort: reuse an existing match's id if there is one.
	matchID := "manual_" + xid.New().String()
	_ = a.db.QueryRowContext(ctx,
		`SELECT match_id FROM candidate_matches WHERE candidate_id=$1 AND opportunity_id=$2 LIMIT 1`,
		candidateID, opportunityID,
	).Scan(&matchID)

	now := time.Now().UTC()
	store := applications.NewStore(a.db)
	app, err := store.Create(ctx, applications.Application{
		ApplicationID:         xid.New().String(),
		CandidateID:           candidateID,
		OpportunityID:         opportunityID,
		MatchID:               matchID,
		Status:                applications.StatusSubmitted,
		CurrentStage:          "applied",
		SeekerStage:           string(applications.SeekerApplied),
		Source:                string(applications.SourceExternal),
		SubmissionConfirmedAt: &now,
		SubmittedAt:           &now,
		Metadata:              map[string]any{"method": method},
	})
	if errors.Is(err, applications.ErrAlreadyExists) {
		// Idempotent: return the existing row.
		existing, getErr := store.GetByPair(ctx, candidateID, opportunityID)
		if getErr != nil {
			return "", time.Time{}, fmt.Errorf("applications: fetch existing after conflict: %w", getErr)
		}
		appliedAt := existing.CreatedAt
		if existing.SubmittedAt != nil {
			appliedAt = *existing.SubmittedAt
		}
		return existing.ApplicationID, appliedAt, nil
	}
	if err != nil {
		return "", time.Time{}, fmt.Errorf("applications: create: %w", err)
	}
	// Stamp submitted_at for older rows and mark the match applied.
	_, _ = a.db.ExecContext(ctx,
		`UPDATE applications SET submitted_at = COALESCE(submitted_at, $2) WHERE application_id = $1`,
		app.ApplicationID, now)
	matchStore := matching.NewStore(a.db)
	_ = matchStore.MarkApplied(ctx, candidateID, opportunityID)

	appliedAt := now
	if app.SubmittedAt != nil {
		appliedAt = *app.SubmittedAt
	}
	return app.ApplicationID, appliedAt, nil
}

// setupNotificationClient dials service-notification the same way profile
// does: connection.NewServiceClient + ServiceNotification catalog id.
func setupNotificationClient(
	ctx context.Context,
	cfg *candidatesconfig.CandidatesConfig,
) (notificationv1connect.NotificationServiceClient, error) {
	// Without the sender partition mail goes out under this service
	// account's own (root) partition, From the platform address instead of
	// hello@stawicv.com.
	sender := notify.SenderPartition{TenantID: cfg.NotificationSenderTenantID, PartitionID: cfg.NotificationSenderPartitionID}
	if err := notify.RequireSender(cfg.NotificationServiceURI, sender); err != nil {
		return nil, err
	}
	cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
		Endpoint:              cfg.NotificationServiceURI,
		WorkloadAPITargetPath: cfg.NotificationServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceNotification,
	}, notificationv1connect.NewNotificationServiceClient)
	if err != nil {
		return nil, err
	}
	return notify.FromPartition(cli, sender)
}

// ensureNotificationTemplates saves the opportunities product templates in
// service-notification from the catalog, replacing stored copies, so wording
// changes ship with a release. Called from the setup/migrate Job.
// Fatals when NOTIFICATION_SERVICE_URI is set but ensure fails so digests
// cannot silently drop. Skips with a warning when URI is empty (local/dev).
func ensureNotificationTemplates(ctx context.Context, cfg *candidatesconfig.CandidatesConfig) {
	log := util.Log(ctx)
	uri := strings.TrimSpace(cfg.NotificationServiceURI)
	if uri == "" {
		log.Warn("setup: NOTIFICATION_SERVICE_URI unset — skipping notification template ensure")
		return
	}
	cli, err := setupNotificationClient(ctx, cfg)
	if err != nil {
		log.WithError(err).Fatal("setup: notification client for templates")
	}
	tpls := notifyTemplatesFromConfig(cfg)
	if err := notify.SyncFromConfig(ctx, cli, tpls); err != nil {
		log.WithError(err).Fatal("setup: sync notification templates")
	}
	log.WithField("templates", notify.RequiredTemplateNamesFor(tpls)).
		WithField("synced", len(notify.SyncCatalog(tpls))).
		Info("setup: notification templates synced")
}

// phoneChannelsFromConfig is which phone channels service-notification can
// deliver on.
func phoneChannelsFromConfig(cfg *candidatesconfig.CandidatesConfig) notify.PhoneChannels {
	return notify.PhoneChannels{WhatsApp: cfg.NotifyWhatsAppLive, SMS: cfg.NotifySMSLive}
}

// notifyTemplatesFromConfig is the product's template names (config
// overrides included).
func notifyTemplatesFromConfig(cfg *candidatesconfig.CandidatesConfig) notify.Templates {
	return notify.Templates{
		MatchesReady:     cfg.MessageTemplateMatchesReady,
		MatchesFree:      cfg.MessageTemplateMatchesFree,
		MatchesDigest:    cfg.MessageTemplateMatchesDigest,
		WeeklyJobsDigest: cfg.MessageTemplateWeeklyJobsDigest,
		CVStaleNudge:     cfg.MessageTemplateCVStaleNudge,
		ATSReport:        cfg.MessageTemplateATSReport,

		ATSInterviewScheduled: cfg.MessageTemplateATSInterviewScheduled,
		PassEndingSoon:        cfg.MessageTemplatePassEndingSoon,
		PassEnded:             cfg.MessageTemplatePassEnded,
		ATSApplicationUpdated: cfg.MessageTemplateATSApplicationUpdated,
		ATSWorkspaceInvite:    cfg.MessageTemplateATSWorkspaceInvite,
		ATSInterviewProposed:  cfg.MessageTemplateATSInterviewProposed,
		ATSApplicantNew:       cfg.MessageTemplateATSApplicantNew,

		PostIntakeLink: cfg.MessageTemplatePostIntakeLink,
		PostIntakeHelp: cfg.MessageTemplatePostIntakeHelp,
		PostIntakePay:  cfg.MessageTemplatePostIntakePay,
		PostExpiring:   cfg.MessageTemplatePostExpiring,

		WhatsAppFreeTeaser: cfg.WhatsAppTemplateFreeTeaser,

		RenewalDue:                cfg.MessageTemplateRenewalDue,
		ReminderDue:               cfg.MessageTemplateReminderDue,
		InterviewReminder:         cfg.MessageTemplateInterviewReminder,
		InterviewInvite:           cfg.MessageTemplateInterviewInvite,
		JobClosed:                 cfg.MessageTemplateJobClosed,
		DeadlineReminder:          cfg.MessageTemplateDeadlineReminder,
		HearBackPrompt:            cfg.MessageTemplateHearBackPrompt,
		WhatsAppRenewalDue:        cfg.WhatsAppTemplateRenewalDue,
		WhatsAppPassEnding:        cfg.WhatsAppTemplatePassEnding,
		WhatsAppPassEnded:         cfg.WhatsAppTemplatePassEnded,
		WhatsAppATSReport:         cfg.WhatsAppTemplateATSReport,
		WhatsAppCVUpdate:          cfg.WhatsAppTemplateCVUpdate,
		WhatsAppInterviewInvite:   cfg.WhatsAppTemplateInterviewInvite,
		WhatsAppInterviewBooked:   cfg.WhatsAppTemplateInterviewBooked,
		WhatsAppApplicationUpdate: cfg.WhatsAppTemplateApplicationUpdate,
		WhatsAppPostLive:          cfg.WhatsAppTemplatePostLive,
		WhatsAppPostNotApproved:   cfg.WhatsAppTemplatePostNotApproved,
		WhatsAppNewJobs:           cfg.WhatsAppTemplateNewJobs,
		WeeklyJobsDigestEnabled:   cfg.WeeklyJobsDigestEnabled,
	}
}
