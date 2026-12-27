package handlers

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// errInternal is the only text an unexpected failure shows a caller: the
// cause (often a database error with SQL in it) is logged, never returned.
var errInternal = errors.New("ats: internal error")

func mapConnectErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var similar *repository.SimilarPostError
	switch {
	case errors.As(err, &similar):
		return connect.NewError(connect.CodeAlreadyExists, similar.Error()).WithCause(err)
	case errors.Is(err, models.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrConflict):
		return connect.NewError(connect.CodeAlreadyExists, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrAborted):
		return connect.NewError(connect.CodeAborted, err.Error()).WithCause(err)
	case data.ErrorIsDuplicateKey(err):
		// A unique index caught a race the domain checks missed (23505).
		return connect.NewError(connect.CodeAlreadyExists, "ats: already exists").WithCause(err)
	case errors.Is(err, models.ErrInvalid), errors.Is(err, models.ErrEmptyAvail):
		return connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrForbidden):
		return connect.NewError(connect.CodePermissionDenied, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrPrecondition):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrRateLimited):
		return connect.NewError(connect.CodeResourceExhausted, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrTenancy):
		// Tenancy's reason names partitions and grants: log it, never return it.
		util.Log(ctx).WithError(err).Error("ats: tenancy failed")
		return connect.NewError(connect.CodeUnavailable, "ats: workspace setup is unavailable; try again later").WithCause(models.ErrTenancy)
	case errors.Is(err, models.ErrUnavailable):
		// A peer's reason (service-profile, calendar, notification) may name
		// internals: log the whole error, return a generic message.
		util.Log(ctx).WithError(err).Warn("ats: dependency unavailable")
		return connect.NewError(connect.CodeUnavailable, "ats: a dependent service is unavailable; try again later").WithCause(models.ErrUnavailable)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, "ats: request canceled").WithCause(err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, "ats: request timed out").WithCause(err)
	default:
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeUnavailable {
			// A peer (calendar, matching) is down: say so, without its text.
			util.Log(ctx).WithError(err).Warn("ats: peer unavailable")
			return connect.NewError(connect.CodeUnavailable, "ats: a dependent service is unavailable").WithCause(models.ErrUnavailable)
		}
		util.Log(ctx).WithError(err).Error("ats: request failed")
		return connect.NewError(connect.CodeInternal, errInternal.Error()).WithCause(errInternal)
	}
}
