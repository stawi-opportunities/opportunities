// Package moderationapi serves OpportunitiesAdminService: Stawi CV moderation
// settings (alert contacts) and the stawi_cv admin wizard's check.
package moderationapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/permissions"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/security/authorizer"
	connectInterceptors "github.com/pitabwire/frame/v3/security/interceptors/connect"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	adminv1 "github.com/stawi-opportunities/opportunities/apps/api/gen/opportunities/admin/v1"
	"github.com/stawi-opportunities/opportunities/apps/api/gen/opportunities/admin/v1/adminv1connect"
	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

// ServiceDescriptor is OpportunitiesAdminService: it carries the
// service_opportunities permission manifest and the admin manifest.
func ServiceDescriptor() protoreflect.ServiceDescriptor {
	return adminv1.File_opportunities_admin_v1_admin_proto.Services().ByName("OpportunitiesAdminService")
}

// tenancyAccessNamespace is the Plane-1 data-access namespace.
const tenancyAccessNamespace = "tenancy_access"

// RoleHolders answers whether a partition has someone who can moderate.
type RoleHolders interface {
	HasModerator(ctx context.Context, tenantID, partitionID string) (bool, error)
}

// moderatingRoles are the role relations the OPL maps moderation_manage to.
var moderatingRoles = map[string]struct{}{"owner": {}, "admin": {}, "moderator": {}}

type ketoRoleHolders struct {
	authz     security.Authorizer
	namespace string
}

// NewKetoRoleHolders reads the partition's role tuples in
// service_opportunities, which tenancy writes from its access records.
func NewKetoRoleHolders(authz security.Authorizer) RoleHolders {
	return ketoRoleHolders{authz: authz, namespace: permissions.ForService(ServiceDescriptor()).Namespace}
}

func (k ketoRoleHolders) HasModerator(ctx context.Context, tenantID, partitionID string) (bool, error) {
	tuples, err := k.authz.ListRelations(ctx, security.ObjectRef{Namespace: k.namespace, ID: tenantID + "/" + partitionID})
	if err != nil {
		return false, fmt.Errorf("moderationapi: list role tuples: %w", err)
	}
	for _, t := range tuples {
		if _, ok := moderatingRoles[t.Relation]; ok {
			return true, nil
		}
	}
	return false, nil
}

// Server implements OpportunitiesAdminService. Permissions are checked by the
// interceptors (method_permissions); every call works on the caller's own
// partition from their claims.
type Server struct {
	Contacts moderation.AlertContactRepository
	Roles    RoleHolders
	// Audit is the api's admin audit log (admin_audit_log). Every change is
	// recorded there: its intent before it is made (no record, no change)
	// and its outcome after.
	Audit adminaudit.Recorder
}

var _ adminv1connect.OpportunitiesAdminServiceHandler = (*Server)(nil)

func toProto(rows []*moderation.AlertContact) ([]*adminv1.AlertContact, []string) {
	contacts := make([]*adminv1.AlertContact, 0, len(rows))
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		contacts = append(contacts, &adminv1.AlertContact{
			ContactId: r.ContactID, Label: r.Label, CreatedAt: timestamppb.New(r.CreatedAt),
		})
		ids = append(ids, r.ContactID)
	}
	return contacts, ids
}

func repoError(err error) error {
	if errors.Is(err, moderation.ErrNoPartition) {
		return connect.NewError(connect.CodePermissionDenied, err.Error()).WithCause(err)
	}
	return connect.NewError(connect.CodeInternal, "alert contacts unavailable").WithCause(err)
}

func (s *Server) ListAlertContacts(ctx context.Context, _ *adminv1.ListAlertContactsRequest) (*adminv1.ListAlertContactsResponse, error) {
	rows, err := s.Contacts.List(ctx)
	if err != nil {
		return nil, repoError(err)
	}
	contacts, ids := toProto(rows)
	return &adminv1.ListAlertContactsResponse{Contacts: contacts, ContactIds: ids}, nil
}

// Audit log names for alert contact changes.
const (
	auditAction       = "alert_contacts.set"
	auditResourceType = "alert_contacts"
)

var errAuditUnavailable = errors.New("the change was not made because its audit record could not be written; retry")

func (s *Server) SetAlertContacts(ctx context.Context, req *adminv1.SetAlertContactsRequest) (*adminv1.SetAlertContactsResponse, error) {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || claims.GetTenantID() == "" || claims.GetPartitionID() == "" || claims.GetProfileID() == "" {
		return nil, connect.NewError(connect.CodePermissionDenied, moderation.ErrNoPartition.Error()).WithCause(moderation.ErrNoPartition)
	}
	before, err := s.Contacts.List(ctx)
	if err != nil {
		return nil, repoError(err)
	}
	_, beforeIDs := toProto(before)
	change := adminaudit.Change{
		ActorID: claims.GetProfileID(), Action: auditAction, ResourceType: auditResourceType,
		ResourceID: claims.GetTenantID() + "/" + claims.GetPartitionID(),
	}
	intent := change
	intent.Before, intent.After, intent.Phase = beforeIDs, req.GetContactIds(), adminaudit.PhaseIntent
	if s.Audit == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errAuditUnavailable.Error())
	}
	if err := s.Audit.Record(ctx, intent); err != nil {
		util.Log(ctx).WithError(err).Error("moderation: audit intent not recorded; alert contacts unchanged")
		return nil, connect.NewError(connect.CodeUnavailable, errAuditUnavailable.Error()).WithCause(err)
	}

	rows, err := s.Contacts.Replace(ctx, req.GetContactIds())
	if err != nil {
		return nil, repoError(err)
	}
	contacts, ids := toProto(rows)
	outcome := change
	outcome.After, outcome.Phase = ids, adminaudit.PhaseOutcome
	if err := s.Audit.Record(ctx, outcome); err != nil {
		util.Log(ctx).WithError(err).Error("moderation: audit outcome not recorded (the intent row records the attempt)")
	}
	util.Log(ctx).WithField("contacts", len(rows)).Info("moderation: alert contacts set")
	return &adminv1.SetAlertContactsResponse{Contacts: contacts, ContactIds: ids}, nil
}

// CheckModerationSetup is COMPLETE when the partition has an owner, admin or
// moderator and at least one alert contact. A read failure is an ERROR
// result, not a failed call, so the checklist can show it.
func (s *Server) CheckModerationSetup(ctx context.Context, _ *adminv1.CheckModerationSetupRequest) (*commonv1.ProbeResult, error) {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || claims.GetTenantID() == "" || claims.GetPartitionID() == "" {
		return nil, connect.NewError(connect.CodePermissionDenied, moderation.ErrNoPartition.Error()).WithCause(moderation.ErrNoPartition)
	}
	hasModerator, err := s.Roles.HasModerator(ctx, claims.GetTenantID(), claims.GetPartitionID())
	if err != nil {
		util.Log(ctx).WithError(err).Warn("moderation: setup check could not read role holders")
		return &commonv1.ProbeResult{State: commonv1.ProbeResult_ERROR, Message: "Could not read who can moderate; try again shortly."}, nil
	}
	rows, err := s.Contacts.List(ctx)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("moderation: setup check could not read alert contacts")
		return &commonv1.ProbeResult{State: commonv1.ProbeResult_ERROR, Message: "Could not read the alert contacts; try again shortly."}, nil
	}
	switch {
	case !hasModerator:
		return &commonv1.ProbeResult{State: commonv1.ProbeResult_INCOMPLETE,
			Message: "Nobody can review held posts: give someone the moderator role under Users & roles."}, nil
	case len(rows) == 0:
		return &commonv1.ProbeResult{State: commonv1.ProbeResult_INCOMPLETE,
			Message: "Add at least one alert contact to be told when a post is held for review."}, nil
	default:
		return &commonv1.ProbeResult{State: commonv1.ProbeResult_COMPLETE,
			Message: fmt.Sprintf("Moderation is set up; %d alert contact(s).", len(rows))}, nil
	}
}

// NewHandler mounts the service behind Frame's standard Connect chain
// (otel, protovalidate, JWT authentication, tenancy claims), then Plane-1
// tenancy access (tenancy_access#member of the caller's partition) and the
// function permissions from method_permissions. It returns the path prefix
// to route to the handler.
func NewHandler(ctx context.Context, srv *Server, authn security.Authenticator, authz security.Authorizer) (string, http.Handler, error) {
	if authn == nil {
		return "", nil, errors.New("moderationapi: an authenticator is required")
	}
	if authz == nil {
		return "", nil, errors.New("moderationapi: a Keto authorizer is required")
	}
	sd := ServiceDescriptor()
	functionChecker := authorizer.NewFunctionChecker(authz, permissions.ForService(sd).Namespace)
	tenancyChecker := authorizer.NewTenancyAccessChecker(authz, tenancyAccessNamespace)
	interceptors, err := connectInterceptors.DefaultList(ctx, authn,
		connectInterceptors.NewTenancyAccessInterceptor(tenancyChecker),
		connectInterceptors.NewFunctionAccessInterceptor(functionChecker, permissions.BuildProcedureMap(sd)),
	)
	if err != nil {
		return "", nil, fmt.Errorf("moderationapi: interceptors: %w", err)
	}
	server := connect.NewServer(interceptors...)
	adminv1connect.RegisterOpportunitiesAdminServiceHandler(server, srv)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	return "/" + adminv1connect.OpportunitiesAdminServiceName + "/", mux, nil
}
