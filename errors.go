// errors.go — typed errors for the CyborgDB Go SDK.

package cyborgdb

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cyborginc/cyborgdb-go/internal"
)

// Error is satisfied by every typed error this SDK returns. Callers who want
// to catch any CyborgDB failure — rather than one specific kind — use it with
// errors.As:
//
//	var cerr cyborgdb.Error
//	if errors.As(err, &cerr) && cerr.Retryable() {
//	    // back off and try again
//	}
type Error interface {
	error
	// StatusCode is the HTTP status, or 0 when no response reached the client
	// (transport failures) or the call never left it (pre-flight validation).
	StatusCode() int
	// RequestID is the service's correlation id, or "" when the service did
	// not supply one.
	RequestID() string
	// Detail is the service's own message, or "" when there was no response.
	Detail() string
	// RetryAfter is the Retry-After value in seconds, or 0 when absent.
	RetryAfter() float64
	// Retryable reports whether backing off and retrying can succeed. It is
	// fixed per error type — retry loops branch on this rather than
	// re-deriving a status table.
	Retryable() bool
	// Kind says what went wrong, for branching where a status is shared. One
	// of the Kind constants below; treat an unknown one like KindInternal.
	Kind() string
	// FieldErrors is the service's per-field rejections, or nil when the
	// request didn't fail field validation.
	FieldErrors() []FieldError
	// Unwrap exposes the originating error, so errors.Is and errors.As reach
	// the generated client's types and the package's sentinel errors.
	Unwrap() error
}

// The kinds a CyborgDB error can carry: the service's error taxonomy plus the
// client-only KindRateLimited and KindTransport.
const (
	KindInvalidArgument    = "invalid_argument"
	KindNotFound           = "not_found"
	KindAlreadyExists      = "already_exists"
	KindPermissionDenied   = "permission_denied"
	KindWrongKey           = "wrong_key"
	KindUnauthenticated    = "unauthenticated"
	KindUnavailable        = "unavailable"
	KindQuotaExceeded      = "quota_exceeded"
	KindFailedPrecondition = "failed_precondition"
	KindDataLoss           = "data_loss"
	KindInternal           = "internal"
	KindRateLimited        = "rate_limited"
	KindTransport          = "transport"
)

// FieldError is one request field the service rejected.
type FieldError struct {
	Field   string `json:"field"`   // dotted path, e.g. "body.items.0.vector"
	Message string `json:"message"` // what is wrong with it
	Type    string `json:"type"`    // machine-readable slug, e.g. "missing"
}

// baseError carries the fields shared by every typed error. Concrete types
// embed it and add Retryable.
type baseError struct {
	label       string
	kind        string
	statusCode  int
	requestID   string
	detail      string
	retryAfter  float64
	fieldErrors []FieldError
	err         error
}

func (e *baseError) Error() string {
	msg := e.label
	if e.statusCode != 0 {
		msg = fmt.Sprintf("%s (HTTP %d)", msg, e.statusCode)
	}
	switch {
	case e.detail != "":
		msg = fmt.Sprintf("%s: %s", msg, e.detail)
	case e.err != nil:
		msg = fmt.Sprintf("%s: %s", msg, e.err.Error())
	}
	if e.requestID != "" {
		msg = fmt.Sprintf("%s [request_id=%s]", msg, e.requestID)
	}
	return msg
}

func (e *baseError) Unwrap() error             { return e.err }
func (e *baseError) StatusCode() int           { return e.statusCode }
func (e *baseError) RequestID() string         { return e.requestID }
func (e *baseError) Detail() string            { return e.detail }
func (e *baseError) RetryAfter() float64       { return e.retryAfter }
func (e *baseError) Kind() string              { return e.kind }
func (e *baseError) FieldErrors() []FieldError { return e.fieldErrors }

// ValidationError is returned for HTTP 400 and 422, and for arguments this SDK
// rejects before sending the request. The package's client-side sentinels
// (ErrInvalidURL, ErrEmptyIDs, ErrInconsistentDimension, …) are wrapped inside
// it, so errors.Is keeps working alongside errors.As.
type ValidationError struct{ baseError }

// Retryable reports false: the request is malformed, so resending it fails again.
func (e *ValidationError) Retryable() bool { return false }

// AuthenticationError is returned for HTTP 401 and 403. Check the API key,
// the encryption key and permissions. Inspect Kind to tell the cases apart:
// KindUnauthenticated (API key missing or rejected), KindWrongKey (the encryption
// key doesn't decrypt the collection), KindPermissionDenied or KindQuotaExceeded.
type AuthenticationError struct{ baseError }

// Retryable reports false: credentials do not fix themselves.
func (e *AuthenticationError) Retryable() bool { return false }

// NotFoundError is returned for HTTP 404 — the collection or item does not exist.
type NotFoundError struct{ baseError }

// Retryable reports false.
func (e *NotFoundError) Retryable() bool { return false }

// ConflictError is returned for HTTP 409 — a state conflict, such as
// requesting training while training is already in progress.
type ConflictError struct{ baseError }

// Retryable reports false: poll for the terminal state instead. A backoff loop
// must not retry a 409.
func (e *ConflictError) Retryable() bool { return false }

// RateLimitError is returned for HTTP 429. Honor RetryAfter when it is set.
//
// The service does not rate-limit yet (cyborgdb-core#2386); this type is
// defined so callers can write the handler once.
type RateLimitError struct{ baseError }

// Retryable reports true.
func (e *RateLimitError) Retryable() bool { return true }

// ServiceError is returned for any 5xx. Not "ServiceUnavailable": a 500 is a
// server bug, not unavailability.
type ServiceError struct{ baseError }

// Retryable reports true.
func (e *ServiceError) Retryable() bool { return true }

// TransportError is returned when no HTTP response reached the client — DNS
// failure, connection refused, TLS failure, or timeout. StatusCode is 0.
//
// Timeouts land here too: a timeout and a refused connection have the same
// caller action, and the difference is diagnostic — read Detail.
type TransportError struct{ baseError }

// Retryable reports true, for idempotent calls.
func (e *TransportError) Retryable() bool { return true }

// APIError is returned for HTTP statuses the other types do not name (405,
// 413, and any other 4xx or 3xx), matching the base CyborgDBError that the
// Python and JS SDKs raise for them. Inspect StatusCode for the status.
type APIError struct{ baseError }

// Retryable reports false: an unrecognized status gives no reason to expect a
// retry to succeed.
func (e *APIError) Retryable() bool { return false }

// compile-time check that every typed error satisfies Error.
//
//nolint:errcheck // interface satisfaction assertions, not unchecked error returns
var (
	_ Error = (*ValidationError)(nil)
	_ Error = (*AuthenticationError)(nil)
	_ Error = (*NotFoundError)(nil)
	_ Error = (*ConflictError)(nil)
	_ Error = (*RateLimitError)(nil)
	_ Error = (*ServiceError)(nil)
	_ Error = (*TransportError)(nil)
	_ Error = (*APIError)(nil)
)

// newValidationError builds a pre-flight ValidationError around one of the
// package's sentinel errors, so callers can match with either errors.Is on the
// sentinel or errors.As on the type.
func newValidationError(err error) *ValidationError {
	return &ValidationError{baseError{label: "validation error", kind: KindInvalidArgument, err: err}}
}

// translateHTTPError converts a generated-client error into a typed error.
// It returns nil when err is nil, and an *APIError for statuses the taxonomy
// does not name (other 4xx, and 3xx). A 2xx that still produced an error — a
// body that failed to decode — is returned unchanged.
//
// The generated client returns the raw *http.Response alongside the error;
// internal.APIResponse is not used on this path.
func translateHTTPError(resp *http.Response, err error) error {
	if err == nil {
		return nil
	}
	// The generated client checks parameters (a collection name's length, say)
	// before sending; those failures never reach the network, so they are not
	// retryable transport errors. Everything http.Client.Do returns is a
	// *url.Error.
	var urlErr *url.Error
	if resp == nil && !errors.As(err, &urlErr) {
		return newValidationError(err)
	}
	// No response reached us: DNS, connection refused, TLS, timeout.
	if resp == nil {
		return &TransportError{baseError{label: "transport error", kind: KindTransport, err: err}}
	}

	body := errorBodyFrom(err)
	kind := body.Kind
	if kind == "" {
		kind = kindForStatus(resp.StatusCode)
	}
	base := baseError{
		kind:        kind,
		statusCode:  resp.StatusCode,
		requestID:   resp.Header.Get("X-Request-Id"),
		detail:      body.Detail,
		retryAfter:  retryAfterFrom(resp),
		fieldErrors: body.Errors,
		err:         err,
	}

	switch code := resp.StatusCode; {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		base.label = "authentication error"
		return &AuthenticationError{base}
	case code == http.StatusNotFound:
		base.label = "not found"
		return &NotFoundError{base}
	case code == http.StatusConflict:
		base.label = "conflict"
		return &ConflictError{base}
	case code == http.StatusTooManyRequests:
		base.label = "rate limited"
		return &RateLimitError{base}
	case code == http.StatusBadRequest || code == http.StatusUnprocessableEntity:
		base.label = "validation error"
		return &ValidationError{base}
	case code >= http.StatusInternalServerError:
		base.label = "service error"
		return &ServiceError{base}
	case code >= http.StatusMultipleChoices:
		base.label = "api error"
		return &APIError{base}
	default:
		// A 2xx whose body failed to decode: not an HTTP failure, so hand the
		// generated client's error back unchanged.
		return err
	}
}

// statusKinds derives a kind for services that predate kinds.
var statusKinds = map[int]string{
	http.StatusBadRequest:          KindInvalidArgument,
	http.StatusUnauthorized:        KindUnauthenticated,
	http.StatusForbidden:           KindPermissionDenied,
	http.StatusNotFound:            KindNotFound,
	http.StatusConflict:            KindAlreadyExists,
	http.StatusUnprocessableEntity: KindInvalidArgument,
	http.StatusTooManyRequests:     KindRateLimited,
	http.StatusBadGateway:          KindUnavailable,
	http.StatusServiceUnavailable:  KindUnavailable,
	http.StatusGatewayTimeout:      KindUnavailable,
}

func kindForStatus(status int) string {
	if kind, ok := statusKinds[status]; ok {
		return kind
	}
	if status >= 400 && status < 500 {
		return KindInvalidArgument
	}
	return KindInternal
}

// errorBody is the service's decoded error response.
type errorBody struct {
	Detail string
	Kind   string
	Errors []FieldError
}

// errorBodyFrom pulls {"detail", "kind", "errors"} out of the generated
// client's error. The fields are decoded independently, so one field in an
// unexpected shape doesn't discard the others; a body that is not a JSON
// object becomes the Detail alone.
func errorBodyFrom(err error) errorBody {
	var apiErr *internal.GenericOpenAPIError
	if !errors.As(err, &apiErr) {
		return errorBody{}
	}
	body := apiErr.Body()
	if len(body) == 0 {
		return errorBody{}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return errorBody{Detail: string(body)}
	}
	var decoded errorBody
	if raw := fields["detail"]; len(raw) != 0 {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			decoded.Detail = s
		} else {
			decoded.Detail = string(raw)
		}
	}
	if raw := fields["kind"]; len(raw) != 0 {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			decoded.Kind = s
		}
	}
	if raw := fields["errors"]; len(raw) != 0 {
		var fe []FieldError
		if json.Unmarshal(raw, &fe) == nil {
			decoded.Errors = fe
		}
	}
	return decoded
}

// retryAfterFrom reads the Retry-After header, seconds form only. The
// HTTP-date form is not used by the service and is reported as absent.
func retryAfterFrom(resp *http.Response) float64 {
	if resp == nil {
		return 0
	}
	v := resp.Header.Get("Retry-After")
	if v == "" {
		return 0
	}
	secs, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0
	}
	return secs
}
