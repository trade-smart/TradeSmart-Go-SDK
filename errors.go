package tradesmart

import "time"

// The error classes of contract section 4.1. Each is a pointer type; a class embeds its parent, and its As
// method lets errors.As find every ancestor, so errors.As(err, &apiErr) with apiErr an *APIError also
// matches an *OrderRejectedError (and so does a *PriceBandError, its subtype), and *TradeSmartError matches
// every SDK error. Errors on the REST call path
// never wrap the underlying transport or parse error (it can hold raw values, the body or the request
// headers); the one exception is an *OrderStatusUnknownError from a cancellation after sending, which
// unwraps to the context error.

// TradeSmartError is the base of every SDK error.
type TradeSmartError struct {
	// Message is the error text; it never holds a token, secret key, checksum or auth code.
	Message string
}

// Error returns the message, redacted.
func (e *TradeSmartError) Error() string { return redact(e.Message) }

// ConfigurationError is a bad configuration, missing keys, a closed client or a bad Request name; nothing
// was sent.
type ConfigurationError struct {
	TradeSmartError
}

// As makes errors.As find the contract ancestors of e.
func (e *ConfigurationError) As(target any) bool {
	return e != nil && asTradeSmartError(&e.TradeSmartError, target)
}

// FieldError is one failed check of a RequestValidationError.
type FieldError struct {
	// Type is a short machine-readable kind, for example "value_error" or "greater_than_equal".
	Type string
	// Loc is the path of the failing field as wire keys (for example ["qty"]); empty for a rule that spans
	// several fields.
	Loc []string
	// Msg is an English description; it never holds the value.
	Msg string
}

// RequestValidationError is a parameter that failed client-side validation; nothing was sent.
type RequestValidationError struct {
	TradeSmartError
	// Errors holds one entry per failed check.
	Errors []FieldError
}

// As makes errors.As find the contract ancestors of e.
func (e *RequestValidationError) As(target any) bool {
	return e != nil && asTradeSmartError(&e.TradeSmartError, target)
}

// SubscriptionLimitError is a stream subscription over the limit (1000).
type SubscriptionLimitError struct {
	TradeSmartError
}

// As makes errors.As find the contract ancestors of e.
func (e *SubscriptionLimitError) As(target any) bool {
	return e != nil && asTradeSmartError(&e.TradeSmartError, target)
}

// TransportError is the base of the network-level errors.
type TransportError struct {
	TradeSmartError
}

// As makes errors.As find the contract ancestors of e.
func (e *TransportError) As(target any) bool {
	return e != nil && asTradeSmartError(&e.TradeSmartError, target)
}

// NetworkError is a connection that could not be opened or was lost. On an order it is returned only when
// the connection never opened.
type NetworkError struct {
	TransportError
}

// As makes errors.As find the contract ancestors of e.
func (e *NetworkError) As(target any) bool {
	return e != nil && asTransportError(&e.TransportError, target)
}

// RequestTimeoutError is a timeout. On an order it is returned only for a connect or pool timeout.
type RequestTimeoutError struct {
	TransportError
}

// As makes errors.As find the contract ancestors of e.
func (e *RequestTimeoutError) As(target any) bool {
	return e != nil && asTransportError(&e.TransportError, target)
}

// OrderStatusUnknownError says a state-changing request may or may not have executed. Check Orders (or
// PendingGtts for the GTT and OCO writes) before acting; never resend automatically.
type OrderStatusUnknownError struct {
	TradeSmartError
	// Endpoint is the endpoint name, for example "PlaceOrder".
	Endpoint string
	// HTTPStatus is the HTTP status when a response arrived, else nil.
	HTTPStatus *int
	// Body is the response body, redacted and cut to 2000 characters; empty when none arrived.
	Body string
	// SlicedResult is the partial result of PlaceSlicedOrder when one of its slices had this outcome, else nil.
	SlicedResult *SlicedOrderResult
	// cause is the context error of a cancellation after sending, else nil.
	cause error
}

// As makes errors.As find the contract ancestors of e.
func (e *OrderStatusUnknownError) As(target any) bool {
	return e != nil && asTradeSmartError(&e.TradeSmartError, target)
}

// Unwrap returns the context error when the call was cancelled after the request was sent, else nil.
func (e *OrderStatusUnknownError) Unwrap() error { return e.cause }

// APIError is an error answer from the API.
type APIError struct {
	TradeSmartError
	// Endpoint is the endpoint name, for example "PlaceOrder".
	Endpoint string
	// HTTPStatus is the HTTP status, or nil (a client-side error).
	HTTPStatus *int
	// Emsg is the server's error message (redacted), empty when none.
	Emsg string
	// RequestTime is the server's request_time, or nil.
	RequestTime *time.Time
	// Raw is the response object, redacted, or nil.
	Raw *RawObject
}

// As makes errors.As find the contract ancestors of e.
func (e *APIError) As(target any) bool {
	return e != nil && asTradeSmartError(&e.TradeSmartError, target)
}

// AuthenticationError is a missing, invalid or expired credential.
type AuthenticationError struct {
	APIError
}

// As makes errors.As find the contract ancestors of e.
func (e *AuthenticationError) As(target any) bool {
	return e != nil && asAPIError(&e.APIError, target)
}

// RateLimitError is a server 429 or the client's rate limiter. Endpoint is the endpoint name for the client
// limiter too.
type RateLimitError struct {
	APIError
	// RetryAfter is how long to wait before retrying, or nil when unknown.
	RetryAfter *time.Duration
}

// As makes errors.As find the contract ancestors of e.
func (e *RateLimitError) As(target any) bool {
	return e != nil && asAPIError(&e.APIError, target)
}

// NotFoundError is an HTTP 404.
type NotFoundError struct {
	APIError
}

// As makes errors.As find the contract ancestors of e.
func (e *NotFoundError) As(target any) bool {
	return e != nil && asAPIError(&e.APIError, target)
}

// ServerError is an HTTP 5xx on a read.
type ServerError struct {
	APIError
}

// As makes errors.As find the contract ancestors of e.
func (e *ServerError) As(target any) bool {
	return e != nil && asAPIError(&e.APIError, target)
}

// OrderRejectedError is a Not_Ok answer to a state-changing call: the request was not accepted.
type OrderRejectedError struct {
	APIError
}

// As makes errors.As find the contract ancestors of e.
func (e *OrderRejectedError) As(target any) bool {
	return e != nil && asAPIError(&e.APIError, target)
}

// PriceBandError is an *OrderRejectedError for a price-band refusal of PlaceOrder, PlaceMultiOrder,
// ModifyOrder or ExitSNOOrder: the price is outside the exchange's LPP band or circuit limits (contract
// section 4.2.2; see RejectionKind for the texts). The order was not placed and re-pricing it is the fix.
// It keeps every field of *OrderRejectedError, and errors.As matches it as itself, as an
// *OrderRejectedError, as an *APIError and as a *TradeSmartError, so existing handlers of a rejection still
// catch it. A price-band text on a GTT, OCO or iceberg call or on CancelOrder stays a plain
// *OrderRejectedError.
type PriceBandError struct {
	OrderRejectedError
}

// As makes errors.As find the contract ancestors of e.
func (e *PriceBandError) As(target any) bool {
	return e != nil && asOrderRejectedError(&e.OrderRejectedError, target)
}

// ResponseParseError is a body that is not the expected JSON (on a read).
type ResponseParseError struct {
	TradeSmartError
	// Body is the response body, redacted and cut to 2000 characters.
	Body string
}

// As makes errors.As find the contract ancestors of e.
func (e *ResponseParseError) As(target any) bool {
	return e != nil && asTradeSmartError(&e.TradeSmartError, target)
}

// asTradeSmartError sets target to base when target is a **TradeSmartError.
func asTradeSmartError(base *TradeSmartError, target any) bool {
	if t, ok := target.(**TradeSmartError); ok {
		*t = base
		return true
	}
	return false
}

// asTransportError sets target to the embedded TransportError or its ancestor.
func asTransportError(parent *TransportError, target any) bool {
	if t, ok := target.(**TransportError); ok {
		*t = parent
		return true
	}
	return asTradeSmartError(&parent.TradeSmartError, target)
}

// asOrderRejectedError sets target to the embedded OrderRejectedError or its ancestor.
func asOrderRejectedError(parent *OrderRejectedError, target any) bool {
	if t, ok := target.(**OrderRejectedError); ok {
		*t = parent
		return true
	}
	return asAPIError(&parent.APIError, target)
}

// asAPIError sets target to the embedded APIError or its ancestor.
func asAPIError(parent *APIError, target any) bool {
	if t, ok := target.(**APIError); ok {
		*t = parent
		return true
	}
	return asTradeSmartError(&parent.TradeSmartError, target)
}

// validationError is a RequestValidationError for one failed check. The text names the wire key, or the
// rule's message for a rule that spans several fields (an empty field); it never holds the value.
func validationError(field, typ, msg string) *RequestValidationError {
	loc := []string{}
	name := field
	if field != "" {
		loc = []string{field}
	} else {
		name = msg
	}
	return &RequestValidationError{
		TradeSmartError: TradeSmartError{Message: "Invalid request parameters: " + name},
		Errors:          []FieldError{{Type: typ, Loc: loc, Msg: msg}},
	}
}

// fromFieldInput is the RequestValidationError of a refused request value.
func fromFieldInput(e errFieldInput) *RequestValidationError {
	return validationError(e.field, "value_error", e.reason)
}

// apiErrorOf builds the APIError part of an API error class, redacting the message, emsg and raw object.
func apiErrorOf(message, endpoint string, httpStatus *int, emsg string, requestTime *time.Time, raw *RawObject) APIError {
	return APIError{
		TradeSmartError: TradeSmartError{Message: redact(message)},
		Endpoint:        endpoint,
		HTTPStatus:      httpStatus,
		Emsg:            redact(emsg),
		RequestTime:     requestTime,
		Raw:             redactObject(raw),
	}
}

// unknownError is an OrderStatusUnknownError for endpoint; body is redacted and cut to 2000 characters.
func unknownError(endpoint, message string, httpStatus *int, body string) *OrderStatusUnknownError {
	return &OrderStatusUnknownError{
		TradeSmartError: TradeSmartError{Message: redact(endpoint + ": order status unknown: " + message)},
		Endpoint:        endpoint,
		HTTPStatus:      httpStatus,
		Body:            redactBody(body, bodyLimit),
	}
}

// cancelledUnknownError is the OrderStatusUnknownError of a state-changing call the caller cancelled after
// the request may have been sent: it unwraps to the context error cause, which holds no secret.
func cancelledUnknownError(endpoint string, cause error) *OrderStatusUnknownError {
	err := unknownError(endpoint, "cancelled after the request may have been sent; check "+checkHint(endpoint)+
		" before retrying", nil, "")
	err.cause = cause
	return err
}

// networkError is a NetworkError with a redacted message.
func networkError(message string) *NetworkError {
	return &NetworkError{TransportError{TradeSmartError{Message: redact(message)}}}
}

// requestTimeoutError is a RequestTimeoutError with a redacted message.
func requestTimeoutError(message string) *RequestTimeoutError {
	return &RequestTimeoutError{TransportError{TradeSmartError{Message: redact(message)}}}
}

// parseError is a ResponseParseError; body is redacted and cut to 2000 characters.
func parseError(message, body string) *ResponseParseError {
	return &ResponseParseError{
		TradeSmartError: TradeSmartError{Message: redact(message)},
		Body:            redactBody(body, bodyLimit),
	}
}

// clientRateLimitError is the client-side rate limiter's refusal of endpoint: no HTTP status, nothing
// sent, RetryAfter the wait the limiter needed. The message names the group and the refusing window, for
// example "client-side rate limit for orders (10 per second)".
func clientRateLimitError(message, endpoint string, retryAfter time.Duration) *RateLimitError {
	return &RateLimitError{
		APIError:   apiErrorOf(message, endpoint, nil, "", nil, nil),
		RetryAfter: &retryAfter,
	}
}
