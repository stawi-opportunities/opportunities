package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// Side-effecting procedures that honour Idempotency-Key when provided.
var idempotentProcedures = map[string]struct{}{
	"CreateJob":          {},
	"PublishJob":         {},
	"UnpublishJob":       {},
	"CloseJob":           {},
	"UpdateJob":          {},
	"CreateApplication":  {},
	"ApplyToJob":         {},
	"AdvanceApplication": {},
	"HireApplication":    {},
	"BookInterview":      {},
	"ProposeInterview":   {},
	"AddTalent":          {},
	"SetMyAvailability":  {},
	"CreateWorkspace":    {},
	"CreatePost":         {},
	"RenewMyPost":        {},
	"BuyPostPack":        {},
}

// settlingProcedures store their response in the transaction that makes
// their effect (repository.KeyClaim), so an unfinished claim of theirs had
// no effect and a retry may take it over within seconds. The others keep an
// abandoned claim until it is stale.
var settlingProcedures = map[string]struct{}{
	"CreatePost":  {},
	"RenewMyPost": {},
}

// maxIdempotencyKey bounds the header (the column is varchar(160)).
const maxIdempotencyKey = 160

// IdempotencyInterceptor makes a side-effecting unary RPC with an
// Idempotency-Key header run once per (tenant, key, procedure):
//
//   - the first request claims the key, runs, and stores its response;
//   - a retry with the same request body gets the stored response replayed,
//     without running again;
//   - a retry while the first is still running gets ABORTED (retry later);
//   - reusing the key for a different request gets INVALID_ARGUMENT;
//   - a failed first request releases the key, so the client can retry.
//
// When the caller disconnects, their cancelled request can neither release
// nor complete its key. A settling procedure (settlingProcedures) does not
// need to: its response is stored with its effect, and without one a retry
// takes the claim over, after which the first execution can no longer
// commit.
//
// The key is scoped by the caller (tenant, partition and profile), so two
// callers can never see each other's responses.
// Requests without the header run normally.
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
			route := procedureName(spec.Procedure)
			if _, ok := idempotentProcedures[route]; !ok {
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
			if len(key) > maxIdempotencyKey {
				return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("Idempotency-Key longer than %d", maxIdempotencyKey))
			}
			md, ok := spec.Schema.(protoreflect.MethodDescriptor)
			if !ok {
				return next(ctx, spec, stream)
			}
			claims := security.ClaimsFromContext(ctx)
			if claims == nil {
				return next(ctx, spec, stream)
			}
			// Scope: the caller in their workspace (tenant, partition and
			// profile), so a key can only ever replay the same caller's own
			// response; a candidate (any tenant) is scoped by profile alone.
			scope := claims.GetTenantID() + "/" + claims.GetPartitionID() + "/" + claims.GetProfileID()
			if route == "ApplyToJob" || route == "CreateWorkspace" || claims.GetTenantID() == "" {
				scope = "profile:" + claims.GetProfileID()
			}
			scope = scopeKey(scope)
			return i.serve(ctx, spec, stream, next, md, claims, scope, key, route)
		}
	}
}

func (i IdempotencyInterceptor) serve(
	ctx context.Context, spec connect.Spec, stream connect.ServerStream, next connect.ServerFunc,
	md protoreflect.MethodDescriptor, claims *security.AuthenticationClaims, scope, key, route string,
) error {
	reqType, err := protoregistry.GlobalTypes.FindMessageByName(md.Input().FullName())
	if err != nil {
		return next(ctx, spec, stream)
	}
	req := reqType.New().Interface()
	if err := stream.Receive(req); err != nil {
		return err
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return connect.NewError(connect.CodeInvalidArgument, "ats: unreadable request")
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])

	rec := &models.IdempotencyRecord{Key: key, Route: route, RequestHash: hash}
	rec.TenantID = scope
	rec.PartitionID = claims.GetPartitionID()
	_, settling := settlingProcedures[route]
	existing, err := i.Store.Claim(ctx, rec, settling)
	if err != nil {
		util.Log(ctx).WithError(err).Error("ats: idempotency claim")
		return connect.NewError(connect.CodeUnavailable, "ats: idempotency store unavailable")
	}
	if existing != nil {
		return replay(ctx, stream, md, existing, hash)
	}

	rs := &replayStream{ServerStream: stream, req: req}
	runCtx := ctx
	if settling {
		runCtx = repository.WithKeyClaim(ctx, repository.KeyClaim{ID: rec.ID, Token: rec.ClaimToken})
	}
	runErr := next(runCtx, spec, rs)
	// A handler that answered did its work, also when the answer could not
	// be delivered: its key is completed, never released.
	if runErr != nil && rs.sent == nil {
		if relErr := i.Store.Release(ctx, rec); relErr != nil {
			util.Log(ctx).WithError(relErr).WithField("idempotency_key", key).
				Warn("ats: idempotency key not released after a failed request")
		}
		return runErr
	}
	if settling && runErr == nil && rs.sent != nil {
		return nil // stored with its effect
	}
	if msg, ok := rs.sent.(proto.Message); ok {
		if out, mErr := protojson.Marshal(msg); mErr == nil {
			rec.Response = string(out)
			rec.StatusCode = http.StatusOK
			if cErr := i.Store.Complete(ctx, rec); cErr != nil {
				util.Log(ctx).WithError(cErr).WithField("idempotency_key", key).Warn("ats: idempotency response not stored")
			}
		}
	}
	return runErr
}

// replay answers a repeated key from its stored record.
func replay(ctx context.Context, stream connect.ServerStream, md protoreflect.MethodDescriptor, rec *models.IdempotencyRecord, hash string) error {
	if rec.RequestHash != "" && rec.RequestHash != hash {
		return connect.NewError(connect.CodeInvalidArgument,
			"ats: Idempotency-Key was already used for a different request")
	}
	if rec.StatusCode == 0 || rec.Response == "" {
		return connect.NewError(connect.CodeAborted,
			"ats: a request with this Idempotency-Key is still in progress; retry shortly")
	}
	respType, err := protoregistry.GlobalTypes.FindMessageByName(md.Output().FullName())
	if err != nil {
		return connect.NewError(connect.CodeInternal, errInternal.Error())
	}
	resp := respType.New().Interface()
	if err := protojson.Unmarshal([]byte(rec.Response), resp); err != nil {
		return connect.NewError(connect.CodeInternal, errInternal.Error())
	}
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		info.ResponseHeader().Set("Idempotent-Replayed", "true")
	}
	return stream.Send(resp)
}

// replayStream hands the handler the request the interceptor already read
// and keeps the response the handler sent.
type replayStream struct {
	connect.ServerStream
	req  proto.Message
	used bool
	sent any
}

func (r *replayStream) Receive(msg any) error {
	if r.used {
		return io.EOF
	}
	dst, ok := msg.(proto.Message)
	if !ok {
		return errors.New("ats: idempotency: non-proto request")
	}
	proto.Reset(dst)
	proto.Merge(dst, r.req)
	r.used = true
	return nil
}

func (r *replayStream) Send(msg any) error {
	r.sent = msg
	return r.ServerStream.Send(msg)
}

// scopeKey is a fixed-width form of a caller scope (it is stored in the
// 50-character tenant_id column).
func scopeKey(scope string) string {
	sum := sha256.Sum256([]byte(scope))
	return "idem:" + hex.EncodeToString(sum[:20])
}

func procedureName(full string) string {
	// /ats.v1.AtsService/CreateJob → CreateJob
	if i := strings.LastIndex(full, "/"); i >= 0 && i+1 < len(full) {
		return full[i+1:]
	}
	return full
}
