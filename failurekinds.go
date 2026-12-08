package tradesmart

// Go error and phase -> failure kind (contract sections 5.1 and 5.2; vector transport_failures.json, whose
// failure words are failureKind.String). The error is what http.Client.Do or the response body read returns
// (usually a *url.Error around the cause), or the connection permits' own failure. The phase is where the
// transport was: phasePool (waiting for a connection permit, nothing handed to net/http), phaseConnect
// (handed over, the request head not yet written) or phaseSent (net/http reported WroteHeaders). Before the
// transport calls classifyFailure it checks the caller's ctx: when that is done, the kind is failureCancelled
// whatever the error says (a caller's deadline that ends a dial looks like a dial timeout). Rows are tried
// in order; the first match wins.
//
//	#  | Error                                                     | Phase   | Kind                  | Sent?
//	---+-----------------------------------------------------------+---------+-----------------------+------
//	 1 | *sendError (already classified: the permits' timeout)     | any     | its kind              | no
//	 2 | the caller's context error                                | Pool    | keyboard_interrupt    | no
//	 3 | anything else while waiting for a permit                  | Pool    | pool_timeout          | no
//	 4 | the SDK's own deadline (context.Cause is errSDKTimeout)   | Connect | connect_timeout       | no
//	 5 | the SDK's own deadline: it covers writing the request,    | Sent    | read_timeout          | maybe
//	   | the headers and the body, so a write timeout is one too   |         |                       |
//	 6 | an SDK error (*TradeSmartError and below) in the chain    | any     | hook_sdk_error        | maybe
//	 7 | context.Canceled (the caller's)                           | Connect | keyboard_interrupt    | no
//	   |                                                           | Sent    | keyboard_interrupt    | maybe
//	 8 | a connect failure: *net.OpError with Op "dial" or         | Connect | connect_error, or     | no
//	   | "proxyconnect", *net.DNSError, a TLS failure              |         | connect_timeout when  |
//	   | (tls.RecordHeaderError, *tls.CertificateVerificationError,|         | it timed out          |
//	   | tls.AlertError, x509 errors)                              | Sent    | network (a re-send's  | maybe
//	   |                                                           |         | connect)              |
//	 9 | context.DeadlineExceeded (the caller's deadline; a dial   | Connect | keyboard_interrupt    | no
//	   | timeout is row 8)                                         | Sent    | keyboard_interrupt    | maybe
//	10 | any other timeout (Timeout() true, e.g. the TLS handshake | Connect | connect_timeout       | no
//	   | timeout)                                                  | Sent    | read_timeout          | maybe
//	11 | any other error before the head was written               | Connect | connect_error         | no
//	12 | a malformed response (net/http gives these no type: its   | Sent    | remote_protocol_error | maybe
//	   | text says "malformed HTTP", "malformed MIME", "server     |         |                       |
//	   | response headers exceeded", "Content-Length", "transfer   |         |                       |
//	   | encoding"; the text is read, never kept)                  |         |                       |
//	13 | a lost connection: io.EOF (closed without an answer),     | Sent    | connection_reset      | maybe
//	   | io.ErrUnexpectedEOF (a body shorter than its length),     |         |                       |
//	   | syscall.ECONNRESET, EPIPE, ECONNABORTED, net.ErrClosed,   |         |                       |
//	   | *net.OpError "read" or "write"                            |         |                       |
//	14 | any other error after the head was written                | Sent    | network               | maybe
//	 - | (none: net/http never decodes, DisableCompression is set) |         | decoding_error (kept for the vector)
//	 - | (none: the SDK takes no caller hook or HTTP client)       |         | hook_exception (kept for the vector)
//	 - | (none: the read deadline covers writing, row 5)           |         | write_timeout (kept for the vector)
//
// Why phaseConnect proves nothing was executed: over HTTP/1.1 net/http writes no request byte before the
// connect, a proxy tunnel and the TLS handshake have finished, and it reports WroteHeaders once the whole
// head is in its write buffer, before the body and before the flush. A failure before WroteHeaders can at
// most leave part of the head on the wire (a head longer than the write buffer), which the server cannot
// execute. The other way round is deliberate: a failure after WroteHeaders counts as "maybe sent" even when
// the flush failed before a byte left (a dead pooled connection), because the transport cannot tell the two
// apart; for a write that is the safe side (*OrderStatusUnknownError). Everything that cannot be told apart
// gets the safer outcome.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"syscall"
)

// sendPhase is where a send was when it failed.
type sendPhase int

const (
	// phasePool is the wait for a connection permit: nothing was handed to net/http.
	phasePool sendPhase = iota
	// phaseConnect is handed to net/http, the request head not yet written: nothing was executed.
	phaseConnect
	// phaseSent is after net/http reported the request head written: the request may have been executed.
	phaseSent
)

// sendError is a failed send as the transport returns it: the failure kind, whether the request may have
// reached the server, and, only for a cancellation or an SDK error raised while sending, that error. It
// never keeps the net/http error, whose text can hold the URL, the request or a raw body. The engine turns
// it into the caller's error with toError and decides retries on kind (never on the resulting error).
type sendError struct {
	// kind is what went wrong.
	kind failureKind
	// sent is whether the request may have reached the server (net/http reported the head written).
	sent bool
	// cause is the caller's context error for failureCancelled, the SDK error for failureHookSDKError, else nil.
	cause error
	// tooLarge is the body limit a response passed (kind failureNetwork, sent), else 0.
	tooLarge int64
}

// retryable reports whether a read may be retried after this failure as its kind says: not after a body
// over the limit, which the same request would get again.
func (e *sendError) retryable() bool { return e.tooLarge == 0 }

// Error names the kind only.
func (e *sendError) Error() string { return "tradesmart: send failed (" + e.kind.String() + ")" }

// toError is the error the caller gets for this failure of a call to endpoint (contract sections 5.1, 5.2
// and the Go cancellation rules): a cancellation is the caller's context error, or, on a state-changing call
// that may have been sent, an *OrderStatusUnknownError that unwraps to it; an SDK error raised while sending
// passes through on a read; everything else is failureError.
func (e *sendError) toError(stateChanging bool, endpoint string) error {
	if e.tooLarge > 0 {
		what := "the response is longer than " + strconv.FormatInt(e.tooLarge, 10) + " bytes"
		if stateChanging {
			return unknownError(endpoint, what+"; the request may have been executed, check "+checkHint(endpoint)+
				" before retrying", nil, "")
		}
		return networkError(endpoint + ": " + what)
	}
	switch e.kind {
	case failureCancelled:
		cause := e.cause
		if cause == nil {
			cause = context.Canceled
		}
		if e.sent && stateChanging {
			return cancelledUnknownError(endpoint, cause)
		}
		return cause
	case failureHookSDKError:
		if !stateChanging && e.cause != nil {
			return e.cause
		}
	}
	return failureError(e.kind, stateChanging, endpoint)
}

// provesNotSent reports whether a failure of kind k proves that nothing reached the server: definitive
// even for a state-changing call.
func (k failureKind) provesNotSent() bool {
	return k == failurePoolTimeout || k == failureConnectError || k == failureConnectTimeout
}

// classifyFailure is the kind of err seen in phase, by the table at the top of this file. sdkTimeout tells
// that the SDK's own per-attempt deadline ended the attempt (context.Cause is errSDKTimeout). The caller's
// own cancellation is checked by the transport first; here a context error that is not the SDK's deadline
// counts as the caller's.
func classifyFailure(err error, phase sendPhase, sdkTimeout bool) failureKind {
	var failure *sendError
	if errors.As(err, &failure) {
		return failure.kind // row 1
	}
	switch phase {
	case phasePool:
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return failureCancelled // row 2
		}
		return failurePoolTimeout // row 3
	case phaseConnect:
		return classifyBeforeHead(err, sdkTimeout)
	default:
		return classifyAfterHead(err, sdkTimeout)
	}
}

// classifyBeforeHead is rows 4 to 11: nothing was executed.
func classifyBeforeHead(err error, sdkTimeout bool) failureKind {
	switch {
	case sdkTimeout:
		return failureConnectTimeout // row 4
	case sdkErrorIn(err) != nil:
		return failureHookSDKError // row 6
	case errors.Is(err, context.Canceled):
		return failureCancelled // row 7
	case isConnectFailure(err):
		if isTimeout(err) {
			return failureConnectTimeout // row 8
		}
		return failureConnectError // row 8
	case errors.Is(err, context.DeadlineExceeded):
		return failureCancelled // row 9
	case isTimeout(err):
		return failureConnectTimeout // row 10
	default:
		return failureConnectError // row 11
	}
}

// classifyAfterHead is rows 5 to 14: the request may have been executed.
func classifyAfterHead(err error, sdkTimeout bool) failureKind {
	switch {
	case sdkTimeout:
		return failureReadTimeout // row 5
	case sdkErrorIn(err) != nil:
		return failureHookSDKError // row 6
	case errors.Is(err, context.Canceled):
		return failureCancelled // row 7
	case isConnectFailure(err):
		return failureNetwork // row 8
	case errors.Is(err, context.DeadlineExceeded):
		return failureCancelled // row 9
	case isTimeout(err):
		return failureReadTimeout // row 10
	case isProtocolFailure(err):
		return failureRemoteProtocolError // row 12
	case isConnectionLost(err):
		return failureConnectionReset // row 13
	default:
		return failureNetwork // row 14
	}
}

// sdkErrorIn returns the SDK error in err's chain, or nil.
func sdkErrorIn(err error) error {
	for e := err; e != nil; e = errors.Unwrap(e) {
		var base *TradeSmartError
		if !errors.As(e, &base) {
			return nil
		}
		if inner := errors.Unwrap(e); inner == nil || !errors.As(inner, &base) {
			return e
		}
	}
	return nil
}

// isConnectFailure reports a failure to open a connection: a dial or proxy connect, a name lookup or TLS.
func isConnectFailure(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect") {
		return true
	}
	var dns *net.DNSError
	var record tls.RecordHeaderError
	var verify *tls.CertificateVerificationError
	var alert tls.AlertError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	return errors.As(err, &dns) || errors.As(err, &record) || errors.As(err, &verify) || errors.As(err, &alert) ||
		errors.As(err, &authority) || errors.As(err, &hostname) || errors.As(err, &invalid)
}

// isTimeout reports whether any error in err's chain says it timed out.
func isTimeout(err error) bool {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if t, ok := e.(interface{ Timeout() bool }); ok && t.Timeout() {
			return true
		}
	}
	return false
}

// protocolFailureTexts are pieces of the texts net/http gives a response that breaks HTTP/1.1.
var protocolFailureTexts = []string{
	"malformed HTTP", "malformed MIME", "server response headers exceeded", "Content-Length", "transfer encoding",
	"too many 1xx",
}

// isProtocolFailure reports a response that broke HTTP/1.1 (row 12). The text is only searched.
func isProtocolFailure(err error) bool {
	text := err.Error()
	for _, piece := range protocolFailureTexts {
		if strings.Contains(text, piece) {
			return true
		}
	}
	return false
}

// isConnectionLost reports a connection closed or reset under the request (row 13).
func isConnectionLost(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var op *net.OpError
	return errors.As(err, &op) && (op.Op == "read" || op.Op == "write")
}

// failureError is the SDK error for a send failure of kind on a call to endpoint (contract sections 5.1
// and 5.2; transport_failures.json). Messages name the endpoint and the kind only; nothing is wrapped.
// Nothing-sent kinds are definitive; on a state-changing call every other kind is *OrderStatusUnknownError;
// on a read the timeouts are *RequestTimeoutError and the rest *NetworkError. A cancellation is returned as
// context.Canceled: the caller's own context error and whether the request was sent are carried by
// sendError.toError, which the transport's callers use.
func failureError(kind failureKind, stateChanging bool, endpoint string) error {
	word := kind.String()
	hint := checkHint(endpoint)
	switch kind {
	case failureCancelled:
		return context.Canceled
	case failurePoolTimeout:
		return requestTimeoutError(endpoint + ": timed out waiting for a free connection; nothing was sent")
	case failureConnectTimeout:
		return requestTimeoutError(endpoint + ": connect timed out")
	case failureConnectError:
		return networkError(endpoint + ": could not connect (" + word + ")")
	case failureHookException, failureHookSDKError:
		if stateChanging {
			return unknownError(endpoint, word+" during the request; check "+hint+" before retrying", nil, "")
		}
		return networkError(endpoint + ": unexpected error (" + word + ")")
	}
	if stateChanging {
		return unknownError(endpoint, word+" after the request may have been sent; check "+hint+" before retrying", nil, "")
	}
	switch kind {
	case failureReadTimeout, failureWriteTimeout, failureRequestTimeout:
		return requestTimeoutError(endpoint + ": request timed out")
	default:
		return networkError(endpoint + ": network error (" + word + ")")
	}
}

// failureKind is what one attempt of a call failed with, as far as the read-retry decision (contract
// section 5.1) and the send-time error mapping (section 5.2) are concerned. The first group is the
// failure kinds of transport_failures.json (String returns the vector's name); the second is the error
// classes of retry_schedule.json for a failure that is not a send-time failure, such as a classified
// response (see errorKind). The zero value, failureOther, is any other failure and is never retried.
type failureKind int

const (
	// failureOther is any failure not listed below (an API error, a parse error, the client-side rate
	// limiter's refusal, ...): never retried.
	failureOther failureKind = iota

	// failureConnectError is a refused connection, a DNS or a TLS failure before sending: nothing reached
	// the server.
	failureConnectError
	// failureConnectTimeout is a connect that timed out: nothing reached the server.
	failureConnectTimeout
	// failurePoolTimeout is a connection slot that did not come free in time: nothing was sent.
	failurePoolTimeout
	// failureReadTimeout is a response that did not arrive in time: the request may have been executed.
	failureReadTimeout
	// failureWriteTimeout is a request that could not be written in time: it may have been executed.
	failureWriteTimeout
	// failureConnectionReset is a connection reset by the peer: the request may have been executed.
	failureConnectionReset
	// failureRemoteProtocolError is a server that broke the HTTP protocol: the request may have been
	// executed.
	failureRemoteProtocolError
	// failureDecodingError is a response body that could not be decoded: the request may have been
	// executed.
	failureDecodingError
	// failureHookException is a non-SDK error from the caller's own hook or transport: deterministic,
	// never retried.
	failureHookException
	// failureHookSDKError is an SDK error from the caller's own hook or transport: never retried.
	failureHookSDKError
	// failureCancelled is the caller's cancellation of ctx, the vectors' keyboard_interrupt: it passes
	// through and is never retried.
	failureCancelled

	// failureNetwork is a *NetworkError not classified more precisely: retried on a read.
	failureNetwork
	// failureRequestTimeout is a *RequestTimeoutError not classified more precisely: retried on a read.
	failureRequestTimeout
	// failureRateLimit is a server HTTP 429 *RateLimitError: retried on a read. The client-side limiter's
	// refusal is failureOther: it happens before the attempt and is not retried (contract section 3.4).
	failureRateLimit
	// failureServer is a *ServerError from the response: retried on a read.
	failureServer
)

// String returns the transport_failures.json name of a send-time kind, the retry_schedule.json error
// class of the others, and "other" for failureOther.
func (k failureKind) String() string {
	switch k {
	case failureConnectError:
		return "connect_error"
	case failureConnectTimeout:
		return "connect_timeout"
	case failurePoolTimeout:
		return "pool_timeout"
	case failureReadTimeout:
		return "read_timeout"
	case failureWriteTimeout:
		return "write_timeout"
	case failureConnectionReset:
		return "connection_reset"
	case failureRemoteProtocolError:
		return "remote_protocol_error"
	case failureDecodingError:
		return "decoding_error"
	case failureHookException:
		return "hook_exception"
	case failureHookSDKError:
		return "hook_sdk_error"
	case failureCancelled:
		return "keyboard_interrupt"
	case failureNetwork:
		return "NetworkError"
	case failureRequestTimeout:
		return "RequestTimeoutError"
	case failureRateLimit:
		return "RateLimitError"
	case failureServer:
		return "ServerError"
	default:
		return "other"
	}
}

// retried reports whether a read that failed with k may be retried (attempts permitting): the transport
// failures that map to *NetworkError or *RequestTimeoutError on a read, a server 429 and a *ServerError.
// The caller's own hook errors and cancellations are deterministic and never retried.
func (k failureKind) retried() bool {
	switch k {
	case failureConnectError, failureConnectTimeout, failurePoolTimeout, failureReadTimeout, failureWriteTimeout,
		failureConnectionReset, failureRemoteProtocolError, failureDecodingError,
		failureNetwork, failureRequestTimeout, failureRateLimit, failureServer:
		return true
	default:
		return false
	}
}
