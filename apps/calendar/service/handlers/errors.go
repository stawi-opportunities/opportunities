package handlers

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
)

// errInternal is the only text an unexpected failure shows a caller: the
// cause (often a database error with SQL in it) is logged, never returned.
var errInternal = errors.New("calendar: internal error")

func mapConnectErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, models.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	case errors.Is(err, models.ErrConflict):
		return connect.NewError(connect.CodeAlreadyExists, err.Error()).WithCause(err)
	case data.ErrorIsDuplicateKey(err):
		return connect.NewError(connect.CodeAlreadyExists, "calendar: already exists").WithCause(err)
	case errors.Is(err, models.ErrForbidden):
		return connect.NewError(connect.CodePermissionDenied, err.Error()).WithCause(err)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, "calendar: request canceled").WithCause(err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, "calendar: request timed out").WithCause(err)
	default:
		util.Log(ctx).WithError(err).Error("calendar: request failed")
		return connect.NewError(connect.CodeInternal, errInternal.Error()).WithCause(errInternal)
	}
}
