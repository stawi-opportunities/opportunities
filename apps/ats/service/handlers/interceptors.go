package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3/security"
	connectInterceptors "github.com/pitabwire/frame/v3/security/interceptors/connect"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// ServiceDescriptor returns the AtsService descriptor for permission registration.
func ServiceDescriptor() protoreflect.ServiceDescriptor {
	return atsv1.File_ats_v1_ats_proto.Services().ByName("AtsService")
}

// DevHeaderClaimsInterceptor injects tenancy claims from X-Profile-ID /
// X-Tenant-ID / X-Partition-ID when no JWT claims are present (local/dev).
// DevHeaderClaimsInterceptor injects tenancy claims from X-Profile-ID /
// X-Tenant-ID / X-Partition-ID when no JWT claims are present (local/dev).
func DevHeaderClaimsInterceptor() connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			if info, ok := connect.CallInfoForServerContext(ctx); ok {
				ctx = injectDevClaims(ctx, info.RequestHeader())
			}
			return next(ctx, spec, stream)
		}
	}
}

func injectDevClaims(ctx context.Context, h *connect.Header) context.Context {
	if security.ClaimsFromContext(ctx) != nil {
		return ctx
	}
	pid := h.Get("X-Profile-ID")
	tid := h.Get("X-Tenant-ID")
	part := h.Get("X-Partition-ID")
	if pid == "" || tid == "" || part == "" {
		return ctx
	}
	c := &security.AuthenticationClaims{
		TenantID:    tid,
		PartitionID: part,
		ProfileID:   pid,
		// The contact the person signed in with (a token's contact_id).
		ContactID: h.Get("X-Contact-ID"),
		RegisteredClaims: jwt.RegisteredClaims{
			Subject: pid,
		},
	}
	return c.ClaimsToContext(ctx)
}

// ConnectOptions configures the authentication and workspace interceptors.
type ConnectOptions struct {
	Authenticator   security.Authenticator
	AllowDevHeaders bool
	// Idempotency optional store for Idempotency-Key on side-effecting RPCs.
	Idempotency repository.IdempotencyRepository
	// Admin gates the operator routes (POST /_admin/posts/refund) and the
	// Trustage-scheduled sweep endpoints under /_admin/*; nil mounts none.
	Admin *httpmw.AdminAuthConfig
	// Outbox drains pending notification and application-stage outbox rows
	// for POST /_admin/outbox/drain; nil answers 503 until wired.
	Outbox OutboxDrainRunner
	// HireCallers / HireAudience gate GET /_internal/hires (service-to-service).
	HireCallers  []string
	HireAudience string
}

// NewConnectMux mounts AtsService (Connect) + /healthz.
func NewConnectMux(
	ctx context.Context,
	biz *business.Service,
	opts ConnectOptions,
) (http.Handler, error) {
	impl := NewConnectServer(biz)
	interceptors, err := buildInterceptors(ctx, biz, opts)
	if err != nil {
		return nil, err
	}

	server := connect.NewServer(interceptors...)
	atsv1connect.RegisterAtsServiceHandler(server, impl)
	path := "/" + atsv1connect.AtsServiceName + "/"
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	if opts.Admin != nil {
		admin := *opts.Admin
		mux.Handle("POST /_admin/posts/refund", httpmw.RequireAdmin(admin, PostRefundHandler(biz)))
		// Scheduled sweeps and outbox drains: Trustage calls these endpoints
		// (definitions/trustage/ats-*.json). They are never public; the admin
		// wrapper authenticates a shared secret, admin role JWT or allowed
		// internal service token before any work runs.
		mux.Handle("POST /_admin/workspaces/sweep",
			httpmw.RequireAdmin(admin, WorkspaceSweepHandler(WorkspaceSweepDeps{Runner: biz})))
		mux.Handle("POST /_admin/posts/expiry-sweep",
			httpmw.RequireAdmin(admin, PostExpirySweepHandler(PostExpirySweepDeps{Runner: biz})))
		mux.Handle("POST /_admin/posts/payments/reconcile",
			httpmw.RequireAdmin(admin, PostPaymentReconcileHandler(PostPaymentReconcileDeps{Runner: biz})))
		mux.Handle("POST /_admin/posts/refunds/sweep",
			httpmw.RequireAdmin(admin, PostRefundSweepHandler(PostRefundSweepDeps{Runner: biz})))
		mux.Handle("POST /_admin/outbox/drain",
			httpmw.RequireAdmin(admin, OutboxDrainHandler(OutboxDrainDeps{Runner: opts.Outbox})))
		mux.Handle("POST /_admin/employers/{workspaceID}/verification/revoke",
			httpmw.RequireAdmin(admin, RevokeEmployerVerificationHandler(biz)))
		mux.Handle("POST /_admin/employers/verification/refresh",
			httpmw.RequireAdmin(admin, RefreshEmployerVerificationHandler(biz)))
	}
	if opts.Authenticator != nil && len(opts.HireCallers) > 0 && strings.TrimSpace(opts.HireAudience) != "" {
		mux.Handle("GET /_internal/hires", httpmw.RequireServiceCaller(
			opts.Authenticator, opts.HireCallers, opts.HireAudience,
			InternalHiresHandler{Service: biz},
		))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "ok",
			"service":       "ats",
			"api":           "connect",
			"path":          path,
			"authorization": "workspace roles",
			"namespace":     "service_ats",
		})
	})
	return mux, nil
}

// buildInterceptors: authenticate (JWT, or dev headers locally), bind and
// authorize the workspace (WorkspaceInterceptor: membership and role are
// the authority for employer RPCs), then idempotency, so an unauthorised
// call never claims a key.
func buildInterceptors(ctx context.Context, biz *business.Service, opts ConnectOptions) ([]connect.ServerInterceptor, error) {
	log := util.Log(ctx)
	more := []connect.ServerInterceptor{WorkspaceInterceptor{Service: biz}.Interceptor()}
	if opts.Idempotency != nil {
		more = append(more, IdempotencyInterceptor{Store: opts.Idempotency}.Interceptor())
	}
	if opts.AllowDevHeaders {
		log.Warn("ats: Connect using dev identity headers (AUTH_REQUIRE_JWT=false)")
		return append([]connect.ServerInterceptor{DevHeaderClaimsInterceptor()}, more...), nil
	}
	if opts.Authenticator == nil {
		return nil, errors.New("ats: authenticator required when AUTH_REQUIRE_JWT=true")
	}
	list, err := connectInterceptors.DefaultList(ctx, opts.Authenticator, more...)
	if err != nil {
		return nil, err
	}
	log.Info("ats: Connect using JWT + default Frame interceptors + workspace roles")
	return list, nil
}
