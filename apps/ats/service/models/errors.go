package models

import "errors"

var (
	ErrNotFound    = errors.New("ats: not found")
	ErrConflict    = errors.New("ats: conflict")
	ErrInvalid     = errors.New("ats: invalid")
	ErrForbidden   = errors.New("ats: forbidden")
	ErrEmptyAvail  = errors.New("ats: empty availability")
	ErrUnavailable = errors.New("ats: service unavailable")
	// ErrRateLimited means the caller exceeded a per-candidate limit.
	ErrRateLimited = errors.New("ats: rate limited")
	// ErrAborted means another execution of the same request took over;
	// nothing was changed and the caller may retry.
	ErrAborted = errors.New("ats: aborted")
	// ErrTenancy is a failure of service-tenancy (creating or removing a
	// workspace partition); it maps to Unavailable.
	ErrTenancy = errors.New("ats: tenancy unavailable")
	// ErrPrecondition means the resource is not in a state that allows the
	// call (posting off, renewing a post too early).
	ErrPrecondition = errors.New("ats: failed precondition")
)
