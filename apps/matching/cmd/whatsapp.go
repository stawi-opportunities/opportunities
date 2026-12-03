package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3"
	frameclient "github.com/pitabwire/frame/v3/client"
	"github.com/pitabwire/util"
	"gorm.io/gorm"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/queueurl"
	"github.com/stawi-opportunities/opportunities/pkg/whatsappbot"
)

// whatsAppPostIntakeRef is the publisher the assistant hands job post
// drafts to the ATS post intake through.
const whatsAppPostIntakeRef = "whatsapp-post-intake"

// whatsAppWiring is what the WhatsApp features add to the service.
type whatsAppWiring struct {
	options []frame.Option
	loops   []background.Loop
	// alerts is the daily WhatsApp match alert (nil when off).
	alerts *whatsappbot.Alerts
}

// setupWhatsApp wires the WhatsApp assistant and the WhatsApp match alerts,
// each only when its flag is on and its configuration is complete; a
// half-configured feature stays off with a warning rather than failing the
// service.
func setupWhatsApp(ctx context.Context, svc *frame.Service, cfg *candidatesconfig.CandidatesConfig,
	dbFn func(context.Context, bool) *gorm.DB, sqlDB *sql.DB,
	notificationCli notificationv1connect.NotificationServiceClient, freeGate *freetier.Gate) whatsAppWiring {
	log := util.Log(ctx)
	var w whatsAppWiring

	if cfg.WhatsAppAlertsEnabled {
		switch {
		case notificationCli == nil || sqlDB == nil:
			log.Warn("whatsapp alerts: WHATSAPP_ALERTS_ENABLED needs NOTIFICATION_SERVICE_URI and the database; alerts stay off")
		default:
			loc, err := time.LoadLocation(cfg.WhatsAppAlertsTimezone)
			if err != nil {
				log.WithError(err).Warn("whatsapp alerts: unknown WHATSAPP_ALERTS_TIMEZONE; using Africa/Nairobi")
				loc = nil
			}
			if err := notify.EnsureDefinitions(ctx, notificationCli, notify.WhatsAppCatalog(cfg.MessageTemplateMatchesWhatsApp)); err != nil {
				log.WithError(err).Warn("whatsapp alerts: template not ensured; deliveries retry until it exists")
			}
			w.alerts = &whatsappbot.Alerts{
				DB: dbFn, Notify: notificationCli,
				Template: notify.OrDefault(cfg.MessageTemplateMatchesWhatsApp, notify.DefaultTemplateMatchesWhatsApp),
				SiteURL:  cfg.PublicSiteURL, Location: loc,
				QuietStart: cfg.WhatsAppAlertsQuietStart, QuietEnd: cfg.WhatsAppAlertsQuietEnd,
				Wants: func(ctx context.Context, candidateID string) (bool, string, error) {
					var on bool
					var lang string
					err := sqlDB.QueryRowContext(ctx, `SELECT comm_whatsapp, comm_whatsapp_lang FROM candidate_profiles
						WHERE (id = $1 OR profile_id = $1) AND deleted_at IS NULL LIMIT 1`, candidateID).Scan(&on, &lang)
					if errors.Is(err, sql.ErrNoRows) {
						return false, "", nil // the candidate is gone: off
					}
					return on, lang, err
				},
			}
			w.loops = append(w.loops, w.alerts.Loop(time.Minute))
			log.Info("whatsapp alerts: enabled")
		}
	}

	if !cfg.WhatsAppAssistantEnabled {
		return w
	}
	queueURL := strings.TrimSpace(cfg.WhatsAppAssistantQueueURL)
	searchURL := strings.TrimSpace(cfg.WhatsAppAssistantSearchAPIURL)
	if queueURL == "" || searchURL == "" || notificationCli == nil || sqlDB == nil {
		log.Warn("whatsapp assistant: WHATSAPP_ASSISTANT_ENABLED needs WHATSAPP_ASSISTANT_QUEUE_URL, " +
			"WHATSAPP_ASSISTANT_SEARCH_API_URL, NOTIFICATION_SERVICE_URI and the database; the assistant stays off")
		return w
	}
	engine := &whatsappbot.Engine{
		Search: whatsappbot.SearchAPI{
			BaseURL: searchURL,
			HTTP:    frameclient.NewHTTPClient(ctx, frameclient.WithHTTPTimeout(10*time.Second), frameclient.WithHTTPNoAuth()),
		},
		Matches:  httpv1.WhatsAppMatches{Deps: httpv1.OpportunitiesDeps{Store: matching.NewStore(sqlDB), FreeTier: freeGate}},
		Accounts: whatsappbot.CandidateAccounts{DB: sqlDB},
		SiteURL:  cfg.PublicSiteURL,
	}
	if cfg.WhatsAppAssistantPostsEnabled {
		if intakeURL := strings.TrimSpace(cfg.WhatsAppAssistantPostIntakeURL); intakeURL != "" {
			w.options = append(w.options, queueurl.RegisterPublisher(whatsAppPostIntakeRef, intakeURL))
			engine.PostsEnabled = true
			engine.Intake = whatsappbot.QueueIntake{
				Partition: cfg.WhatsAppAssistantPartitionID,
				Publish: func(ctx context.Context, payload []byte, headers map[string]string) error {
					if svc.QueueManager() == nil {
						return errors.New("queue manager not ready")
					}
					return svc.QueueManager().Publish(ctx, whatsAppPostIntakeRef, payload, headers)
				},
			}
		} else {
			log.Warn("whatsapp assistant: WHATSAPP_ASSISTANT_POSTS_ENABLED needs WHATSAPP_ASSISTANT_POST_INTAKE_URL; Post a job stays off")
		}
	}
	processor := &whatsappbot.Processor{
		DB: dbFn, Engine: engine, Replies: whatsappbot.NotificationReplies{Client: notificationCli},
		SessionTTL: cfg.WhatsAppAssistantSessionTTL, Window: cfg.WhatsAppAssistantWindow,
		WindowLimit: cfg.WhatsAppAssistantWindowLimit, DailyLimit: cfg.WhatsAppAssistantDailyLimit,
	}
	w.options = append(w.options, frame.WithRegisterSubscriber("whatsapp-assistant-inbound", queueURL,
		whatsappbot.Handler{Processor: processor, Partition: cfg.WhatsAppAssistantPartitionID}))
	w.loops = append(w.loops, background.Loop{Name: "whatsapp-assistant-purge", Run: func(ctx context.Context) error {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			if err := processor.Purge(ctx); err != nil && ctx.Err() == nil {
				util.Log(ctx).WithError(err).Warn("whatsapp assistant: purge failed")
			}
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
			}
		}
	}})
	log.WithField("posts", engine.PostsEnabled).Info("whatsapp assistant: enabled")
	return w
}
