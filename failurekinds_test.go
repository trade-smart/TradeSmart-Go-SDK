package tradesmart

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

// fakeTimeout is a net.Error that timed out, as a dialer or a TLS handshake reports one.
type fakeTimeout struct{}

func (fakeTimeout) Error() string   { return "i/o timeout" }
func (fakeTimeout) Timeout() bool   { return true }
func (fakeTimeout) Temporary() bool { return true }

// syntheticURL is the URL net/http puts into a *url.Error; it holds a value that must never reach an SDK error.
const syntheticURL = "http://127.0.0.1:9/PlaceOrder?code=synthetic-secret-code"

// inURLError wraps err as http.Client.Do returns it.
func inURLError(err error) error {
	return &url.Error{Op: "Post", URL: syntheticURL, Err: err}
}

func dialError(err error) error {
	return inURLError(&net.OpError{Op: "dial", Net: "tcp", Err: err})
}

func TestClassifyFailureTable(t *testing.T) {
	refused := os.NewSyscallError("connect", syscall.ECONNREFUSED)
	resetRead := &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}
	brokenWrite := &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)}
	tests := []struct {
		name       string
		err        error
		phase      sendPhase
		sdkTimeout bool
		want       failureKind
	}{
		// Waiting for a connection permit: nothing was handed to net/http.
		{"pool timeout", &sendError{kind: failurePoolTimeout}, phasePool, false, failurePoolTimeout},
		{"caller cancel while waiting for a permit", context.Canceled, phasePool, false, failureCancelled},
		{"caller deadline while waiting for a permit", context.DeadlineExceeded, phasePool, false, failureCancelled},

		// Before the request head was written: nothing reached the server.
		{"refused (*url.Error, *net.OpError dial)", dialError(refused), phaseConnect, false, failureConnectError},
		{"DNS failure", dialError(&net.DNSError{Err: "no such host", Name: "host.invalid", IsNotFound: true}), phaseConnect, false, failureConnectError},
		{"dial timeout", dialError(fakeTimeout{}), phaseConnect, false, failureConnectTimeout},
		{"TLS handshake timeout", inURLError(fakeTimeout{}), phaseConnect, false, failureConnectTimeout},
		{"TLS record header (not a TLS server)", inURLError(tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), phaseConnect, false, failureConnectError},
		{"TLS certificate", inURLError(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), phaseConnect, false, failureConnectError},
		{"TLS alert", inURLError(tls.AlertError(40)), phaseConnect, false, failureConnectError},
		{"the SDK deadline while connecting", inURLError(context.DeadlineExceeded), phaseConnect, true, failureConnectTimeout},
		{"caller cancel while connecting", dialError(context.Canceled), phaseConnect, false, failureCancelled},
		{"caller deadline while connecting", inURLError(context.DeadlineExceeded), phaseConnect, false, failureCancelled},
		{"other error before the head was written", inURLError(errors.New("synthetic")), phaseConnect, false, failureConnectError},

		// After the request head was written: the request may have been executed.
		{"reset (*net.OpError read ECONNRESET)", inURLError(resetRead), phaseSent, false, failureConnectionReset},
		{"broken pipe (*net.OpError write EPIPE)", inURLError(brokenWrite), phaseSent, false, failureConnectionReset},
		{"bare syscall.ECONNRESET", syscall.ECONNRESET, phaseSent, false, failureConnectionReset},
		{"closed without an answer (io.EOF)", inURLError(io.EOF), phaseSent, false, failureConnectionReset},
		{"body shorter than its length (io.ErrUnexpectedEOF)", io.ErrUnexpectedEOF, phaseSent, false, failureConnectionReset},
		{"closed connection (net.ErrClosed)", inURLError(net.ErrClosed), phaseSent, false, failureConnectionReset},
		{"malformed response", inURLError(errors.New(`net/http: HTTP/1.x transport connection broken: malformed HTTP response "synthetic"`)), phaseSent, false, failureRemoteProtocolError},
		{"malformed header", inURLError(errors.New(`malformed MIME header line: synthetic`)), phaseSent, false, failureRemoteProtocolError},
		{"oversized response head", inURLError(errors.New("net/http: server response headers exceeded 1048576 bytes; aborted")), phaseSent, false, failureRemoteProtocolError},
		{"the SDK deadline after sending", inURLError(context.DeadlineExceeded), phaseSent, true, failureReadTimeout},
		{"caller cancel after sending", inURLError(context.Canceled), phaseSent, false, failureCancelled},
		{"caller deadline after sending", inURLError(context.DeadlineExceeded), phaseSent, false, failureCancelled},
		{"a connect failure after sending (a re-send's connect)", dialError(refused), phaseSent, false, failureNetwork},
		{"TLS after sending", inURLError(tls.AlertError(40)), phaseSent, false, failureNetwork},
		{"another timeout after sending", inURLError(fakeTimeout{}), phaseSent, false, failureReadTimeout},
		{"an SDK error raised while sending", &ServerError{}, phaseSent, false, failureHookSDKError},
		{"an unmapped error after sending", inURLError(errors.New("synthetic")), phaseSent, false, failureNetwork},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyFailure(tt.err, tt.phase, tt.sdkTimeout); got != tt.want {
				t.Fatalf("classifyFailure = %v, want %v", got, tt.want)
			}
		})
	}
}

// An error net/http returns after the request head was written (WroteHeaders) is "maybe sent", even when no
// byte left the client: net/http calls WroteHeaders once the head is in its write buffer, before the flush,
// so a flush that fails at once still counts as sent. For a write that is the safe side.
func TestClassifyFailureAfterHeadersIsNeverNotSent(t *testing.T) {
	for _, err := range []error{
		inURLError(errors.New("synthetic")), inURLError(io.EOF), dialError(fakeTimeout{}), inURLError(fakeTimeout{}),
		dialError(os.NewSyscallError("connect", syscall.ECONNREFUSED)), inURLError(tls.RecordHeaderError{}),
	} {
		if k := classifyFailure(err, phaseSent, false); k.provesNotSent() {
			t.Errorf("%v after WroteHeaders classified as %v, which says nothing was sent", err, k)
		}
		if _, ok := failureError(classifyFailure(err, phaseSent, false), true, "PlaceOrder").(*OrderStatusUnknownError); !ok {
			t.Errorf("%v after WroteHeaders on a write is not *OrderStatusUnknownError", err)
		}
	}
}

func TestProvesNotSent(t *testing.T) {
	for _, k := range allFailureKinds {
		want := k == failurePoolTimeout || k == failureConnectError || k == failureConnectTimeout
		if got := k.provesNotSent(); got != want {
			t.Errorf("%v.provesNotSent() = %v, want %v", k, got, want)
		}
	}
}

// vectorCall maps the vector's call to its endpoint and whether it is state-changing.
var vectorCall = map[string]struct {
	endpoint      string
	stateChanging bool
}{
	"place_order":                       {"PlaceOrder", true},
	"cancel_order":                      {"CancelOrder", true},
	"request_order_book_state_changing": {"OrderBook", true},
	"limits":                            {"Limits", false},
	"place_gtt":                         {"PlaceGTTOrder", true},
	"modify_gtt":                        {"ModifyGTTOrder", true},
	"cancel_gtt":                        {"CancelGTTOrder", true},
}

// contractClass is the contract name of an SDK error's own class (not an ancestor).
func contractClass(err error) string {
	switch err.(type) {
	case *OrderStatusUnknownError:
		return "OrderStatusUnknownError"
	case *NetworkError:
		return "NetworkError"
	case *RequestTimeoutError:
		return "RequestTimeoutError"
	case *ServerError:
		return "ServerError"
	default:
		return fmt.Sprintf("%T", err)
	}
}

// Every row of transport_failures.json: the failure kind becomes the vector's error class, and a read is
// retried exactly for the kinds the vector sends three requests for. (How many requests the client sends
// is the engine's part; this pins the kind and the error.)
func TestTransportFailuresVectorErrors(t *testing.T) {
	vf := loadVectors(t, "transport_failures.json")
	if len(vf.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vf.Cases {
		t.Run(c.Name, func(t *testing.T) {
			input, _ := c.Input.(*RawObject)
			expected, _ := c.Expected.(*RawObject)
			callName, _ := input.Get("call")
			call, ok := vectorCall[callName.(string)]
			if !ok {
				t.Fatalf("unknown call %v", callName)
			}
			kind := failureKindNamed(t, vectorString(t, input, "failure"))
			want := vectorString(t, expected, "error")
			failure := &sendError{kind: kind, sent: !kind.provesNotSent()}
			switch kind {
			case failureHookSDKError:
				status := 500
				failure.cause = &ServerError{APIError: apiErrorOf(call.endpoint+" failed: HTTP 500", call.endpoint, &status, "", nil, nil)}
			case failureCancelled:
				failure.cause = context.Canceled
			}
			err := failure.toError(call.stateChanging, call.endpoint)
			if want == "KeyboardInterrupt" {
				// Go's form of "passes through": the caller's context error, also through an
				// *OrderStatusUnknownError when the request may have been sent.
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error %v does not pass the cancellation through", err)
				}
			} else if got := contractClass(err); got != want {
				t.Fatalf("error class %s, want %s (%v)", got, want, err)
			}
			if failure.cause == nil {
				if again := failureError(kind, call.stateChanging, call.endpoint); contractClass(again) != contractClass(err) {
					t.Fatalf("failureError gives %s, toError %s", contractClass(again), contractClass(err))
				}
			}
			requests, _ := expected.Get("requests")
			if !call.stateChanging {
				if retried := fmt.Sprint(requests) == "3"; kind.retried() != retried {
					t.Fatalf("%v.retried() = %v, the vector sends %v request(s)", kind, kind.retried(), requests)
				}
			}
			if unknown, ok := err.(*OrderStatusUnknownError); ok {
				if unknown.Endpoint != call.endpoint || !strings.Contains(unknown.Error(), "check "+checkHint(call.endpoint)) {
					t.Fatalf("unknown error %q, endpoint %q", unknown.Error(), unknown.Endpoint)
				}
			}
		})
	}
}

func TestFailureErrorMessages(t *testing.T) {
	tests := []struct {
		kind          failureKind
		stateChanging bool
		endpoint      string
		want          string
	}{
		{failurePoolTimeout, true, "PlaceOrder", "PlaceOrder: timed out waiting for a free connection; nothing was sent"},
		{failureConnectTimeout, true, "PlaceOrder", "PlaceOrder: connect timed out"},
		{failureConnectError, true, "PlaceOrder", "PlaceOrder: could not connect (connect_error)"},
		{failureReadTimeout, false, "Limits", "Limits: request timed out"},
		{failureConnectionReset, false, "Limits", "Limits: network error (connection_reset)"},
		{failureHookException, false, "Limits", "Limits: unexpected error (hook_exception)"},
		{failureReadTimeout, true, "PlaceOrder", "PlaceOrder: order status unknown: read_timeout after the request may have been sent; check orders() before retrying"},
		{failureConnectionReset, true, "PlaceGTTOrder", "PlaceGTTOrder: order status unknown: connection_reset after the request may have been sent; check pending_gtts() before retrying"},
		{failureHookException, true, "CancelOrder", "CancelOrder: order status unknown: hook_exception during the request; check orders() before retrying"},
	}
	for _, tt := range tests {
		if got := failureError(tt.kind, tt.stateChanging, tt.endpoint).Error(); got != tt.want {
			t.Errorf("failureError(%v, %v, %s) = %q, want %q", tt.kind, tt.stateChanging, tt.endpoint, got, tt.want)
		}
	}
}

// The kinds that are not send-time failures still give a safe error: unknown on a write, a network error on
// a read. A cancellation passes through.
func TestFailureErrorOtherKinds(t *testing.T) {
	for _, k := range []failureKind{failureOther, failureRateLimit, failureServer, failureNetwork, failureRequestTimeout, failureDecodingError, failureWriteTimeout, failureRemoteProtocolError} {
		if _, ok := failureError(k, true, "PlaceOrder").(*OrderStatusUnknownError); !ok {
			t.Errorf("failureError(%v, write) is not *OrderStatusUnknownError", k)
		}
	}
	for _, k := range []failureKind{failureOther, failureNetwork, failureDecodingError, failureRemoteProtocolError} {
		if _, ok := failureError(k, false, "Limits").(*NetworkError); !ok {
			t.Errorf("failureError(%v, read) is not *NetworkError", k)
		}
	}
	for _, k := range []failureKind{failureRequestTimeout, failureWriteTimeout} {
		if _, ok := failureError(k, false, "Limits").(*RequestTimeoutError); !ok {
			t.Errorf("failureError(%v, read) is not *RequestTimeoutError", k)
		}
	}
	for _, sc := range []bool{false, true} {
		if err := failureError(failureCancelled, sc, "PlaceOrder"); !errors.Is(err, context.Canceled) {
			t.Errorf("failureError(cancelled, %v) = %v, want the cancellation", sc, err)
		}
	}
}

func TestSendErrorToError(t *testing.T) {
	t.Run("cancelled after sending, write", func(t *testing.T) {
		err := (&sendError{kind: failureCancelled, sent: true, cause: context.DeadlineExceeded}).toError(true, "PlaceOrder")
		var unknown *OrderStatusUnknownError
		if !errors.As(err, &unknown) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%v: want *OrderStatusUnknownError unwrapping the context error", err)
		}
		if unknown.Endpoint != "PlaceOrder" || !strings.Contains(err.Error(), "check orders() before retrying") {
			t.Fatalf("message %q", err.Error())
		}
	})
	t.Run("cancelled before sending, write", func(t *testing.T) {
		err := (&sendError{kind: failureCancelled, cause: context.Canceled}).toError(true, "PlaceOrder")
		if err != context.Canceled { //nolint:errorlint // the context error itself, unchanged
			t.Fatalf("%v: want context.Canceled itself", err)
		}
	})
	t.Run("cancelled after sending, read", func(t *testing.T) {
		err := (&sendError{kind: failureCancelled, sent: true, cause: context.Canceled}).toError(false, "Limits")
		if err != context.Canceled { //nolint:errorlint // the context error itself, unchanged
			t.Fatalf("%v: want context.Canceled itself", err)
		}
	})
	t.Run("SDK error on a read passes through", func(t *testing.T) {
		cause := &ServerError{}
		if err := (&sendError{kind: failureHookSDKError, sent: true, cause: cause}).toError(false, "Limits"); err != cause { //nolint:errorlint // the same value
			t.Fatalf("%v: want the SDK error itself", err)
		}
	})
	t.Run("SDK error on a write is unknown", func(t *testing.T) {
		err := (&sendError{kind: failureHookSDKError, sent: true, cause: &ServerError{}}).toError(true, "PlaceOrder")
		unknown, ok := err.(*OrderStatusUnknownError)
		if !ok || unknown.Unwrap() != nil {
			t.Fatalf("%v: want *OrderStatusUnknownError that wraps nothing", err)
		}
	})
	t.Run("transport failures wrap nothing", func(t *testing.T) {
		for _, k := range allFailureKinds {
			if k == failureCancelled || k == failureHookSDKError {
				continue
			}
			for _, sc := range []bool{false, true} {
				err := (&sendError{kind: k, sent: !k.provesNotSent()}).toError(sc, "PlaceOrder")
				if errors.Unwrap(err) != nil {
					t.Errorf("%v (write %v): %v wraps %v", k, sc, err, errors.Unwrap(err))
				}
			}
		}
	})
}

// The send error and every SDK error made from it hold no URL, query value or payload: they are built from
// the kind and the endpoint only.
func TestSendErrorsHoldNoValues(t *testing.T) {
	inputs := []error{
		dialError(os.NewSyscallError("connect", syscall.ECONNREFUSED)),
		inURLError(&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}),
		inURLError(errors.New(`malformed HTTP response "jData={\"price\":\"101.10\"}"`)),
		inURLError(errors.New("synthetic")),
	}
	for _, in := range inputs {
		for _, phase := range []sendPhase{phaseConnect, phaseSent} {
			failure := &sendError{kind: classifyFailure(in, phase, false), sent: phase == phaseSent}
			for _, sc := range []bool{false, true} {
				err := failure.toError(sc, "PlaceOrder")
				for _, format := range []string{"%v", "%+v", "%#v"} {
					for _, e := range []error{failure, err} {
						text := fmt.Sprintf(format, e)
						for _, bad := range []string{"synthetic-secret-code", "127.0.0.1", "101.10", "jData", "synthetic\""} {
							if strings.Contains(text, bad) {
								t.Errorf("%s of %T holds %q: %s", format, e, bad, text)
							}
						}
					}
				}
			}
		}
	}
}

func TestSendErrorText(t *testing.T) {
	if got := (&sendError{kind: failureConnectionReset, sent: true}).Error(); got != "tradesmart: send failed (connection_reset)" {
		t.Fatalf("Error() = %q", got)
	}
}
