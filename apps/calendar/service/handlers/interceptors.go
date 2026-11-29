package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/permissions"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/security/authorizer"
	connectInterceptors "github.com/pitabwire/frame/v3/security/interceptors/connect"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/reflect/protoreflect"

	calendarv1 "github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1"
	"github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1/calendarv1connect"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
)

func ServiceDescriptor() protoreflect.ServiceDescriptor {
	return calendarv1.File_calendar_v1_calendar_proto.Services().ByName("CalendarService")
}

// DevHeaderClaimsInterceptor turns X-Profile-ID / X-Tenant-ID /
// X-Partition-ID headers into claims (local/dev only, AUTH_REQUIRE_JWT=false).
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
		TenantID: tid, PartitionID: part, ProfileID: pid,
		RegisteredClaims: jwt.RegisteredClaims{Subject: pid},
	}
	return c.ClaimsToContext(ctx)
}

type ConnectOptions struct {
	Authenticator      security.Authenticator
	Authorizer         security.Authorizer
	AllowDevHeaders    bool
	EnforcePermissions bool
}

func NewConnectMux(ctx context.Context, biz *business.Service, opts ConnectOptions) (http.Handler, error) {
	impl := NewConnectServer(biz)
	interceptors, err := buildInterceptors(ctx, opts)
	if err != nil {
		return nil, err
	}
	server := connect.NewServer(interceptors...)
	calendarv1connect.RegisterCalendarServiceHandler(server, impl)
	path := "/" + calendarv1connect.CalendarServiceName + "/"
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok", "service": "calendar", "api": "connect",
			"path": path, "namespace": "service_calendar",
			"permissions_enforce": opts.EnforcePermissions,
		})
	})
	return mux, nil
}

func buildInterceptors(ctx context.Context, opts ConnectOptions) ([]connect.ServerInterceptor, error) {
	log := util.Log(ctx)
	if opts.AllowDevHeaders {
		log.Warn("calendar: Connect using dev tenancy headers")
		return []connect.ServerInterceptor{DevHeaderClaimsInterceptor()}, nil
	}
	if opts.Authenticator == nil {
		return nil, errors.New("calendar: authenticator required when AUTH_REQUIRE_JWT=true")
	}
	var more []connect.ServerInterceptor
	if opts.EnforcePermissions {
		if opts.Authorizer == nil {
			return nil, errors.New("calendar: authorizer required when EnforcePermissions=true")
		}
		sd := ServiceDescriptor()
		ns := permissions.ForService(sd).Namespace
		if ns == "" {
			ns = "service_calendar"
		}
		functionChecker := authorizer.NewFunctionChecker(opts.Authorizer, ns)
		procMap := permissions.BuildProcedureMap(sd)
		more = append(more, connectInterceptors.NewFunctionAccessInterceptor(functionChecker, procMap))
	}
	return connectInterceptors.DefaultList(ctx, opts.Authenticator, more...)
}
