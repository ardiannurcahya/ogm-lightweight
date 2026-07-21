package domain

import "fmt"

// ErrorCode is a stable machine-readable application failure category.
type ErrorCode string

const (
	ErrorInvalidArgument     ErrorCode = "invalid_argument"
	ErrorUnauthenticated     ErrorCode = "unauthenticated"
	ErrorPermissionDenied    ErrorCode = "permission_denied"
	ErrorNotFound            ErrorCode = "not_found"
	ErrorConflict            ErrorCode = "conflict"
	ErrorFailedPrecondition  ErrorCode = "failed_precondition"
	ErrorRateLimited         ErrorCode = "rate_limited"
	ErrorResourceExhausted   ErrorCode = "resource_exhausted"
	ErrorProviderUnavailable ErrorCode = "provider_unavailable"
	ErrorInternal            ErrorCode = "internal"
)

// Error wraps a private cause with a stable code. Transports must not expose
// Error() or the wrapped cause directly to clients.
type Error struct {
	code  ErrorCode
	cause error
}

func NewError(code ErrorCode, cause error) *Error {
	return &Error{code: code, cause: cause}
}

func (e *Error) Code() ErrorCode { return e.code }

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %v", e.code, e.cause)
}

func (e *Error) Unwrap() error { return e.cause }
