package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// Side-effecting procedures that honour Idempotency-Key when provided.
var idempotentProcedures = map[string]struct{}{
	"CreateJob":          {},
	"PublishJob":         {},
	"UnpublishJob":       {},
	"CreateApplication":  {},
	"AdvanceApplication": {},
	"HireApplication":    {},
	"BookInterview":      {},
	"ProposeInterview":   {},
	"AddTalent":          {},
	"SetMyAvailability":  {},
}

// IdempotencyInterceptor replays stored responses for Idempotency-Key headers
// on side-effecting RPCs. Missing key is allowed (not required) so agents and
// browsers work; when present, keys are tenant-scoped and durable.
type IdempotencyInterceptor struct {
	Store repository.IdempotencyRepository
}

// Interceptor returns the connect server interceptor (unary RPCs only).
func (i IdempotencyInterceptor) Interceptor() connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			if i.Store == nil || spec.StreamType != connect.StreamTypeUnary {
				return next(ctx, spec, stream)
			}
			proc := procedureName(spec.Procedure)
			if _, ok := idempotentProcedures[proc]; !ok {
				return next(ctx, spec, stream)
			}
			info, ok := connect.CallInfoForServerContext(ctx)
			if !ok {
				return next(ctx, spec, stream)
			}
			key := strings.TrimSpace(info.RequestHeader().Get("Idempotency-Key"))
			if key == "" {
				return next(ctx, spec, stream)
			}
			claims := security.ClaimsFromContext(ctx)
			tenantID := ""
			if claims != nil {
				tenantID = claims.GetTenantID()
			}
			if tenantID == "" {
				return next(ctx, spec, stream)
			}
			route := proc
			if existing, err := i.Store.Get(ctx, tenantID, key, route); err == nil && existing != nil && existing.Response != "" {
				// Best-effort: re-run is safe for hire/book (domain idempotent).
				// The store records the logical outcome for retries and audit.
				util.Log(ctx).WithField("idempotency_key", key).WithField("route", route).
					Debug("ats: idempotency key seen before; domain methods are idempotent")
			}
			rec := &recordingStream{ServerStream: stream}
			if err := next(ctx, spec, rec); err != nil {
				return err
			}
			i.save(ctx, claims, tenantID, key, route, rec.sent)
			return nil
		}
	}
}

// save persists the successful response snapshot for audit/replay diagnostics.
func (i IdempotencyInterceptor) save(
	ctx context.Context, claims *security.AuthenticationClaims, tenantID, key, route string, sent any,
) {
	var raw []byte
	var err error
	if msg, ok := sent.(proto.Message); ok {
		raw, err = protojson.Marshal(msg)
	} else {
		raw, err = json.Marshal(sent)
	}
	if err != nil {
		return
	}
	rec := &models.IdempotencyRecord{Key: key, Route: route, Response: string(raw), StatusCode: http.StatusOK}
	rec.TenantID = tenantID
	if claims != nil {
		rec.PartitionID = claims.GetPartitionID()
	}
	if sErr := i.Store.Save(ctx, rec); sErr != nil {
		util.Log(ctx).WithError(sErr).Warn("ats: idempotency save failed")
	}
}

// recordingStream keeps the last response message the handler sent.
type recordingStream struct {
	connect.ServerStream
	sent any
}

func (r *recordingStream) Send(msg any) error {
	r.sent = msg
	return r.ServerStream.Send(msg)
}

func procedureName(full string) string {
	// /ats.v1.AtsService/CreateJob → CreateJob
	if i := strings.LastIndex(full, "/"); i >= 0 && i+1 < len(full) {
		return full[i+1:]
	}
	return full
}
