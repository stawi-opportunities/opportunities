package config

import (
	"strings"

	"github.com/pitabwire/frame/v3/config"
)

// Config drives the employer ATS service (Frame ConfigurationDefault + OIDC).
type Config struct {
	config.ConfigurationDefault

	// HTTPPathPrefix optional reverse-proxy prefix.
	HTTPPathPrefix string `env:"ATS_HTTP_PATH_PREFIX" envDefault:""`

	// AuthRequireJWT requires OIDC at runtime (default true). Set false only
	// for local/tests so tenancy headers work (X-Profile-ID / X-Tenant-ID / X-Partition-ID).
	AuthRequireJWT bool `env:"AUTH_REQUIRE_JWT" envDefault:"true"`

	// MigrationPath is relative to process CWD for setup Job.
	MigrationPath string `env:"ATS_MIGRATION_PATH" envDefault:"apps/ats/migrations/0001"`

	// NotificationServiceURI dials service-notification for interview emails/ICS.
	NotificationServiceURI string `env:"NOTIFICATION_SERVICE_URI" envDefault:""`
	// NotificationServiceWorkloadAPITargetPath optional SPIFFE path.
	NotificationServiceWorkloadAPITargetPath string `env:"NOTIFICATION_SERVICE_WORKLOAD_API_TARGET_PATH" envDefault:"/ns/notifications/sa/service-notification"`
	// NotificationSenderTenantID / NotificationSenderPartitionID name the
	// Stawi CV product partition (not the employer's) that candidate mail is
	// sent under: service-notification takes the From address from that
	// partition's support_contacts.email (hello@stawicv.com) and looks the
	// templates up there. Required with NOTIFICATION_SERVICE_URI.
	NotificationSenderTenantID string `env:"NOTIFICATION_SENDER_TENANT_ID" envDefault:""`
	// NotifyWhatsAppLive / NotifySMSLive: which phone channels
	// service-notification can deliver on (as on matching). A message
	// addressed only to a profile is never sent on one that cannot.
	NotifyWhatsAppLive            bool   `env:"NOTIFY_WHATSAPP_LIVE" envDefault:"false"`
	NotifySMSLive                 bool   `env:"NOTIFY_SMS_LIVE" envDefault:"false"`
	NotificationSenderPartitionID string `env:"NOTIFICATION_SENDER_PARTITION_ID" envDefault:""`
	// BillingTenantID / BillingPartitionID name the Stawi CV partition job
	// post checkouts are opened in (the same as matching's seeker
	// payments). Empty falls back to the notification sender partition.
	BillingTenantID    string `env:"BILLING_TENANT_ID" envDefault:""`
	BillingPartitionID string `env:"BILLING_PARTITION_ID" envDefault:""`
	// BillingInvoicesURI is service-billing (BillingService +
	// CollectionService): set, each paid post is invoiced there and paid on
	// billing's hosted checkout, and billing sends the receipt. Empty: post
	// checkouts are opened on the checkout service directly, without an
	// invoice or receipt.
	BillingInvoicesURI string `env:"BILLING_INVOICES_URI" envDefault:""`
	// MessageTemplateInterviewScheduled is the notification template name.
	MessageTemplateInterviewScheduled string `env:"MESSAGE_TEMPLATE_ATS_INTERVIEW_SCHEDULED" envDefault:"template.opportunities.ats.interview.scheduled"`
	// MessageTemplateApplicationUpdated is the application-status template
	// (received, rejected, hired).
	MessageTemplateApplicationUpdated string `env:"MESSAGE_TEMPLATE_ATS_APPLICATION_UPDATED" envDefault:"template.opportunities.ats.application.updated"`
	// MessageTemplateInterviewProposed asks the candidate to pick a time.
	MessageTemplateInterviewProposed string `env:"MESSAGE_TEMPLATE_ATS_INTERVIEW_PROPOSED" envDefault:"template.opportunities.ats.interview.proposed"`
	// MessageTemplateApplicantNew tells a free post's poster of an
	// application (email, SMS or WhatsApp by the poster's contact).
	MessageTemplateApplicantNew string `env:"MESSAGE_TEMPLATE_ATS_APPLICANT_NEW" envDefault:"template.opportunities.ats.applicant.new"`
	// MessageTemplateWorkspaceInvite is the workspace invitation template.
	MessageTemplateWorkspaceInvite string `env:"MESSAGE_TEMPLATE_ATS_WORKSPACE_INVITE" envDefault:"template.opportunities.ats.workspace.invite"`

	// TenancyServiceURI dials service-tenancy to create workspace partitions
	// (CreatePartition as this service account). Required with JWT.
	TenancyServiceURI string `env:"TENANCY_SERVICE_URI" envDefault:""`
	// TenancyServiceWorkloadAPITargetPath optional SPIFFE path.
	TenancyServiceWorkloadAPITargetPath string `env:"TENANCY_SERVICE_WORKLOAD_API_TARGET_PATH" envDefault:""`
	// WorkspaceTenantID is the tenant employer workspaces are created in
	// (the Stawi CV tenant), each a child of the Stawi CV Hire container
	// partition; never chosen by a request.
	WorkspaceTenantID string `env:"HIRE_WORKSPACE_TENANT_ID" envDefault:""`
	// WorkspaceContainerPartitionID is the "Stawi CV Hire" container
	// partition of the workspace tenant: every workspace partition is its
	// child (and service_ats's grants are anchored on it). Required with
	// TENANCY_SERVICE_URI.
	WorkspaceContainerPartitionID string `env:"HIRE_WORKSPACE_CONTAINER_PARTITION_ID" envDefault:""`
	// WorkspaceRegistryPartitionID is the partition of the Stawi CV tenant
	// the workspace registry (workspaces, members, invites) lives in: the
	// Stawi CV partition. Required with JWT.
	WorkspaceRegistryPartitionID string `env:"HIRE_WORKSPACE_REGISTRY_PARTITION_ID" envDefault:""`
	// PostsEnabled turns job posting on (posts live in the registry
	// partition); false makes GetPostingConfig answer enabled=false.
	// Off by default: turned on in the deploy once the catalog side ships.
	PostsEnabled bool `env:"POSTS_ENABLED" envDefault:"false"`
	// PostsPerPosterDaily, PostsOpenMax and PostsGlobalDaily bound new posts:
	// per poster per day, running per poster, and site-wide per day.
	PostsPerPosterDaily int64 `env:"POSTS_PER_POSTER_DAILY" envDefault:"3"`
	PostsOpenMax        int64 `env:"POSTS_OPEN_MAX" envDefault:"10"`
	PostsGlobalDaily    int64 `env:"POSTS_GLOBAL_DAILY_CAP" envDefault:"500"`
	// PostsIntakeEnabled turns on job posts sent by WhatsApp or SMS (off by
	// default: it needs the Stawi CV WhatsApp/SMS number set up in
	// service-notification with an rx route publishing to
	// PostsIntakeQueueURL).
	PostsIntakeEnabled bool `env:"POSTS_INTAKE_ENABLED" envDefault:"false"`
	// PostsIntakeQueueURL is the rx route's queue the inbound messages
	// arrive on (binary notificationv1.Notification).
	PostsIntakeQueueURL string `env:"POSTS_INTAKE_QUEUE_URL" envDefault:""`
	// PostsIntakePartitionID, when set, is the partition of the Stawi CV
	// number's rx route: a message service-notification tags with another
	// partition is dropped (a shared or misrouted queue).
	PostsIntakePartitionID string `env:"POSTS_INTAKE_PARTITION_ID" envDefault:""`
	// MessageTemplatePostIntakeLink / _Help are the replies (confirm link;
	// how to write the message), in English and Swahili.
	MessageTemplatePostIntakeLink string `env:"MESSAGE_TEMPLATE_POST_INTAKE_LINK" envDefault:"template.opportunities.post.intake.link"`
	MessageTemplatePostIntakeHelp string `env:"MESSAGE_TEMPLATE_POST_INTAKE_HELP" envDefault:"template.opportunities.post.intake.help"`
	// CheckoutServiceURI is the hosted checkout's internal session API
	// (service-payment apps/checkout, the pay.stawi.org page) that paid job
	// posts are bought through, as the seeker products are (same names as
	// opportunities-matching's). Empty: only free posts can be posted (paid
	// ones answer UNAVAILABLE).
	CheckoutServiceURI string `env:"CHECKOUT_SERVICE_URI" envDefault:""`
	// MobileMoneyCapabilityURL is the mobile money rail's live collection
	// capability (the same GET /capability matching reads). Set: a posting
	// checkout is priced in the local currency only for a poster mobile
	// money can charge (or where a local card is offered), else in USD by
	// card, as the seeker products are. Empty: USD by card everywhere.
	MobileMoneyCapabilityURL string `env:"MOBILE_MONEY_CAPABILITY_URL" envDefault:""`
	// CheckoutInternalToken must match the checkout service's
	// CHECKOUT_INTERNAL_TOKEN.
	CheckoutInternalToken string `env:"CHECKOUT_INTERNAL_TOKEN" envDefault:""`
	// CheckoutPublicBaseURL is the public pay page origin and optional path prefix
	// (e.g. https://stawicv.com/pay), sent to checkout as public_base_url and
	// used as the page URL fallback.
	CheckoutPublicBaseURL string `env:"CHECKOUT_PUBLIC_BASE_URL" envDefault:"https://pay.stawi.org"`
	// PostPaymentReconcileSeconds is the legacy in-process interval for
	// confirming posting payments. Payment reconciliation is now scheduled by
	// Trustage (definitions/trustage/ats-post-payments-reconcile.json); the
	// value is kept for configuration compatibility and does not schedule work.
	PostPaymentReconcileSeconds int `env:"POST_PAYMENT_RECONCILE_SECONDS" envDefault:"60"`
	// MessageTemplatePostIntakePay sends a message post's checkout link;
	// MessageTemplatePostExpiring tells a poster their post ends soon.
	MessageTemplatePostIntakePay string `env:"MESSAGE_TEMPLATE_POST_INTAKE_PAY" envDefault:"template.opportunities.post.intake.pay"`
	MessageTemplatePostExpiring  string `env:"MESSAGE_TEMPLATE_POST_EXPIRING" envDefault:"template.opportunities.post.expiring"`
	// WorkspaceDailyCap caps new workspaces a day across all employers.
	WorkspaceDailyCap int64 `env:"HIRE_WORKSPACE_DAILY_CAP" envDefault:"200"`

	// AdminSharedSecret authenticates Trustage / machine callers of the
	// /_admin/* routes (including the scheduled sweeps) via X-Admin-Token or
	// Authorization: Bearer. Optional when Trustage service auth is used;
	// must be at least 16 bytes when set.
	AdminSharedSecret string `env:"ADMIN_SHARED_SECRET" envDefault:""`
	// AdminServiceCallers lists the service_name claims of internal platform
	// services allowed to call the /_admin/* routes with their own service
	// token (Trustage steps with auth mode "service"). The token must also
	// carry the internal role and this app's OAUTH2_RESOURCE_AUDIENCE.
	// Trustage's tenancy service account is named "service_trustage", which
	// the token hook emits as service_name. Empty allows no service callers.
	AdminServiceCallers string `env:"ADMIN_SERVICE_CALLERS" envDefault:"service_trustage"`

	// HireServiceCallers lists the internal service names allowed to read
	// hired candidates for an employer via GET /_internal/hires. Tradeflow
	// imports hires into employee contracts using this endpoint.
	HireServiceCallers string `env:"HIRE_SERVICE_CALLERS" envDefault:"service_tradeflow"`

	// ProfileServiceURI is service-profile, called with the ATS's own
	// service-account credentials from its home partition to read the
	// caller's own verified contacts (creating a workspace, accepting an
	// invite, posting) and to keep company profiles. Required with JWT.
	ProfileServiceURI string `env:"PROFILE_SERVICE_URI" envDefault:""`
	// FileServiceURI is service-files, called with the ATS's own service
	// account to store company logos as PUBLIC media. Required with JWT.
	FileServiceURI string `env:"FILE_SERVICE_URI" envDefault:""`
	// FilesPublicBaseURL is the public base URL of files media
	// (/files/v1/public/media on the public API gateway); a stored logo URL
	// is <base>/<server_name>/<media_id>.
	FilesPublicBaseURL string `env:"FILES_PUBLIC_BASE_URL" envDefault:"https://api.stawi.org/files/v1/public/media"`

	// CORSAllowedOrigins is the comma-separated list of browser origins
	// allowed to call this API with credentials: exact origins
	// ("https://stawicv.com") or wildcard subdomains
	// ("https://*.stawicv.com"). Empty sets no CORS headers (the edge owns CORS).
	CORSAllowedOrigins string `env:"CORS_ALLOWED_ORIGINS" envDefault:""`

	// PublicSiteURL is the public site origin, the one place this service
	// takes it from (deep links in interview emails).
	PublicSiteURL string `env:"PUBLIC_SITE_URL" envDefault:"https://stawicv.com"`

	// MatchingServiceURI is opportunities-matching, the consented talent
	// pool (GET /_internal/talent with this app's token; the requested
	// audiences must include /matching). Empty: no suggested candidates.
	MatchingServiceURI string `env:"MATCHING_SERVICE_URI" envDefault:""`

	// EmployerListingQueueURL publishes job listing changes to the catalog
	// (subject svc.opportunities.catalog.employer_listing.v1; the worker
	// consumes it). Required with AUTH_REQUIRE_JWT=true: without it a
	// published job never reaches the public board.
	EmployerListingQueueURL string `env:"EMPLOYER_LISTING_QUEUE_URL" envDefault:""`

	// ApplicationStageQueueURL publishes seeker-visible application stage
	// changes to matching (subject
	// svc.opportunities.ats.application.stage_changed.v1). Empty leaves
	// stage changes pending in the outbox.
	ApplicationStageQueueURL string `env:"APPLICATION_STAGE_QUEUE_URL" envDefault:""`

	// OutboxPollIntervalSeconds is the legacy in-process interval between
	// outbox drain cycles. Draining is scheduled by Trustage
	// (definitions/trustage/ats-outbox-drain.json); kept for configuration
	// compatibility and does not schedule work.
	OutboxPollIntervalSeconds int `env:"ATS_OUTBOX_POLL_SECONDS" envDefault:"15"`

	// CalendarServiceURI dials service_calendar (required). All availability,
	// slots, and interview bookings go through calendar — no local fallback.
	CalendarServiceURI string `env:"CALENDAR_SERVICE_URI" envDefault:""`
	// CalendarServiceWorkloadAPITargetPath optional SPIFFE path for mesh.
	CalendarServiceWorkloadAPITargetPath string `env:"CALENDAR_SERVICE_WORKLOAD_API_TARGET_PATH" envDefault:""`
	// CalendarDirect when true dials calendar over Frame's HTTP client, which
	// attaches this app's OAuth2 token (requested audiences must include
	// /calendar). The mesh path does the same automatically while the
	// platform service catalog has no calendar entry.
	CalendarDirect bool `env:"CALENDAR_SERVICE_DIRECT" envDefault:"false"`
}

// BillingPartition is the partition post checkouts are opened in:
// BILLING_TENANT_ID / BILLING_PARTITION_ID, else the notification sender
// partition (the Stawi CV product partition), as in matching.
func (c *Config) BillingPartition() (tenantID, partitionID string) {
	tenantID, partitionID = strings.TrimSpace(c.BillingTenantID), strings.TrimSpace(c.BillingPartitionID)
	if tenantID == "" && partitionID == "" {
		return strings.TrimSpace(c.NotificationSenderTenantID), strings.TrimSpace(c.NotificationSenderPartitionID)
	}
	return tenantID, partitionID
}
