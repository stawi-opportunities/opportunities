package services

import (
	"context"
	"fmt"

	"buf.build/gen/go/antinvestor/billing/connectrpc/go/v2/collection/v1/collectionv1connect"
	"buf.build/gen/go/antinvestor/billing/connectrpc/go/v2/v1/billingv1connect"
	"buf.build/gen/go/antinvestor/files/connectrpc/go/v2/files/v1/filesv1connect"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"buf.build/gen/go/antinvestor/payment/connectrpc/go/v2/v1/paymentv1connect"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/servicecatalog"
	"github.com/antinvestor/service-trustage/gen/go/workflow/v1/workflowv1connect"
	"github.com/pitabwire/util"
)

// Clients holds optional Connect RPC clients for antinvestor platform services.
// Each field may be nil when the corresponding service URI is not configured.
type Clients struct {
	Notification notificationv1connect.NotificationServiceClient
	Files        filesv1connect.FilesServiceClient
	Redirect     *RedirectClient
	// Payment is the service_payment Connect client (same
	// co-deployed pod as Billing, but dialled with a separate
	// OAuth2 audience because the two services have different
	// permission namespaces).
	Payment paymentv1connect.PaymentServiceClient
	// Billing is the service_billing Connect client. Used for
	// subscription / catalog / invoice RPCs.
	Billing billingv1connect.BillingServiceClient
	Profile profilev1connect.ProfileServiceClient
}

// ClientConfig holds the URIs for each service.
type ClientConfig struct {
	NotificationURI string
	// NotificationWorkloadAPITargetPath is optional SPIFFE path for
	// service-notification (profile uses the same field).
	NotificationWorkloadAPITargetPath string
	FileURI                           string
	RedirectURI                       string
	BillingURI                        string
	ProfileURI                        string

	// HTTPClient overrides the http.Client backing the redirect REST
	// client. Production callers should pass
	// svc.HTTPClientManager().Client(ctx); nil falls back to an
	// unauthenticated Frame client (see NewRedirectClient).
	HTTPClient HTTPDoer
}

// NewClients creates Connect RPC clients for each configured service.
// Missing URIs are silently skipped — the corresponding client field stays nil.
func NewClients(ctx context.Context, cfg any, cc ClientConfig) (*Clients, error) {
	log := util.Log(ctx)
	clients := &Clients{}
	var firstErr error

	record := func(name string, err error) {
		log.WithError(err).WithField("service", name).Warn("service client init failed")
		if firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", name, err)
		}
	}

	if cc.NotificationURI != "" {
		cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
			Endpoint:              cc.NotificationURI,
			WorkloadAPITargetPath: cc.NotificationWorkloadAPITargetPath,
			ServiceID:             servicecatalog.ServiceNotification,
		}, notificationv1connect.NewNotificationServiceClient)
		if err != nil {
			record("notification", err)
		} else {
			clients.Notification = cli
		}
	}

	if cc.FileURI != "" {
		cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
			Endpoint:  cc.FileURI,
			ServiceID: servicecatalog.ServiceFiles,
		}, filesv1connect.NewFilesServiceClient)
		if err != nil {
			record("files", err)
		} else {
			clients.Files = cli
		}
	}

	if cc.RedirectURI != "" {
		clients.Redirect = NewRedirectClient(cc.RedirectURI, cc.HTTPClient)
	}

	// service_payment + service_billing are co-deployed under the
	// one endpoint (BillingURI points at that pod). We dial it twice
	// with separate audiences so each Connect client carries the
	// right JWT for its service's permission namespace.
	if cc.BillingURI != "" {
		payCli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
			Endpoint:  cc.BillingURI,
			ServiceID: servicecatalog.ServicePayment,
		}, paymentv1connect.NewPaymentServiceClient)
		if err != nil {
			record("payment", err)
		} else {
			clients.Payment = payCli
		}

		billCli, billErr := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
			Endpoint:  cc.BillingURI,
			ServiceID: servicecatalog.ServiceBilling,
		}, billingv1connect.NewBillingServiceClient)
		if billErr != nil {
			record("billing", billErr)
		} else {
			clients.Billing = billCli
		}
	}

	if cc.ProfileURI != "" {
		cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
			Endpoint:  cc.ProfileURI,
			ServiceID: servicecatalog.ServiceProfile,
		}, profilev1connect.NewProfileServiceClient)
		if err != nil {
			record("profile", err)
		} else {
			clients.Profile = cli
		}
	}

	return clients, firstErr
}

// NewTrustageWorkflowClient dials the Trustage workflow service using the
// standard antinvestor OAuth2 machinery. Returns a Connect RPC client ready
// for workflow sync operations.
func NewTrustageWorkflowClient(
	ctx context.Context,
	cfg any,
	trustageURL string,
) (workflowv1connect.WorkflowServiceClient, error) {
	return connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
		Endpoint:  trustageURL,
		ServiceID: servicecatalog.ServiceTrustage,
	}, workflowv1connect.NewWorkflowServiceClient)
}

// BillingSubscriptionClients are the service-billing clients the seeker
// subscriptions use: BillingService (catalog, GetSubscription) and
// CollectionService (StartSubscription, ConfirmPayment, CollectPayment,
// CancelSubscription), both dialled with the service_billing audience.
type BillingSubscriptionClients struct {
	Billing    billingv1connect.BillingServiceClient
	Collection collectionv1connect.CollectionServiceClient
}

// NewBillingSubscriptionClients dials service-billing at uri.
func NewBillingSubscriptionClients(ctx context.Context, cfg any, uri string) (BillingSubscriptionClients, error) {
	target := apis.ServiceTarget{Endpoint: uri, ServiceID: servicecatalog.ServiceBilling}
	bill, err := connection.NewServiceClient(ctx, cfg, target, billingv1connect.NewBillingServiceClient)
	if err != nil {
		return BillingSubscriptionClients{}, fmt.Errorf("billing client: %w", err)
	}
	coll, err := connection.NewServiceClient(ctx, cfg, target, collectionv1connect.NewCollectionServiceClient)
	if err != nil {
		return BillingSubscriptionClients{}, fmt.Errorf("billing collection client: %w", err)
	}
	return BillingSubscriptionClients{Billing: bill, Collection: coll}, nil
}
