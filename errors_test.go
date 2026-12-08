package tradesmart

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// errorClass is one row of the contract's error table: an instance, its name and a function that tries
// errors.As of an error into a pointer of the class.
type errorClass struct {
	name   string
	parent string
	make   func() error
	as     func(error) bool
}

func asInto[T any, P interface {
	*T
	error
}](err error) bool {
	var target P
	return errors.As(err, &target) && target != nil
}

func errorClasses() []errorClass {
	return []errorClass{
		{"TradeSmartError", "", func() error { return &TradeSmartError{Message: "m"} }, asInto[TradeSmartError]},
		{"ConfigurationError", "TradeSmartError", func() error { return &ConfigurationError{} }, asInto[ConfigurationError]},
		{"RequestValidationError", "TradeSmartError", func() error { return &RequestValidationError{} }, asInto[RequestValidationError]},
		{"SubscriptionLimitError", "TradeSmartError", func() error { return &SubscriptionLimitError{} }, asInto[SubscriptionLimitError]},
		{"TransportError", "TradeSmartError", func() error { return &TransportError{} }, asInto[TransportError]},
		{"NetworkError", "TransportError", func() error { return &NetworkError{} }, asInto[NetworkError]},
		{"RequestTimeoutError", "TransportError", func() error { return &RequestTimeoutError{} }, asInto[RequestTimeoutError]},
		{"OrderStatusUnknownError", "TradeSmartError", func() error { return &OrderStatusUnknownError{} }, asInto[OrderStatusUnknownError]},
		{"APIError", "TradeSmartError", func() error { return &APIError{} }, asInto[APIError]},
		{"AuthenticationError", "APIError", func() error { return &AuthenticationError{} }, asInto[AuthenticationError]},
		{"RateLimitError", "APIError", func() error { return &RateLimitError{} }, asInto[RateLimitError]},
		{"NotFoundError", "APIError", func() error { return &NotFoundError{} }, asInto[NotFoundError]},
		{"ServerError", "APIError", func() error { return &ServerError{} }, asInto[ServerError]},
		{"OrderRejectedError", "APIError", func() error { return &OrderRejectedError{} }, asInto[OrderRejectedError]},
		{"PriceBandError", "OrderRejectedError", func() error { return &PriceBandError{} }, asInto[PriceBandError]},
		{"ResponseParseError", "TradeSmartError", func() error { return &ResponseParseError{} }, asInto[ResponseParseError]},
	}
}

// TestErrorTaxonomyAncestors walks every pair of classes: errors.As into a class succeeds exactly when it is the
// error's own class or one of its contract ancestors (so never from an ancestor into a child, nor between siblings).
func TestErrorTaxonomyAncestors(t *testing.T) {
	classes := errorClasses()
	parent := map[string]string{}
	for _, c := range classes {
		parent[c.name] = c.parent
	}
	isAncestorOrSelf := func(child, ancestor string) bool {
		for n := child; n != ""; n = parent[n] {
			if n == ancestor {
				return true
			}
		}
		return false
	}
	for _, from := range classes {
		for _, into := range classes {
			want := isAncestorOrSelf(from.name, into.name)
			if got := into.as(from.make()); got != want {
				t.Errorf("errors.As(*%s, **%s) = %v, want %v", from.name, into.name, got, want)
			}
			// The same through a wrapping error, as a caller may wrap it.
			wrapped := fmt.Errorf("context: %w", from.make())
			if got := into.as(wrapped); got != want {
				t.Errorf("errors.As(wrapped *%s, **%s) = %v, want %v", from.name, into.name, got, want)
			}
		}
	}
}

func TestErrorsAsGivesTheEmbeddedAncestor(t *testing.T) {
	status := 400
	rejected := &OrderRejectedError{APIError: APIError{
		TradeSmartError: TradeSmartError{Message: "PlaceOrder: rejected"},
		Endpoint:        "PlaceOrder",
		HTTPStatus:      &status,
		Emsg:            "Session Expired",
	}}
	var apiErr *APIError
	if !errors.As(error(rejected), &apiErr) {
		t.Fatal("errors.As(*OrderRejectedError, **APIError) failed")
	}
	if apiErr != &rejected.APIError {
		t.Error("errors.As did not give the embedded APIError")
	}
	if apiErr.Endpoint != "PlaceOrder" || apiErr.Emsg != "Session Expired" || *apiErr.HTTPStatus != 400 {
		t.Errorf("embedded APIError = %+v", apiErr)
	}
	var base *TradeSmartError
	if !errors.As(error(rejected), &base) || base != &rejected.TradeSmartError {
		t.Error("errors.As did not give the embedded TradeSmartError")
	}

	timeout := &RequestTimeoutError{TransportError{TradeSmartError{Message: "read timed out"}}}
	var transport *TransportError
	if !errors.As(error(timeout), &transport) || transport != &timeout.TransportError {
		t.Error("errors.As(*RequestTimeoutError, **TransportError) did not give the embedded TransportError")
	}
	if !errors.As(error(timeout), &base) || base != &timeout.TradeSmartError {
		t.Error("errors.As(*RequestTimeoutError, **TradeSmartError) did not give the embedded TradeSmartError")
	}
}

func TestErrorTextIsTheMessage(t *testing.T) {
	retry := 2 * time.Second
	errs := map[string]error{
		"TradeSmartError":     &TradeSmartError{Message: "m1"},
		"ConfigurationError":  &ConfigurationError{TradeSmartError{Message: "client is closed"}},
		"NetworkError":        &NetworkError{TransportError{TradeSmartError{Message: "connection refused"}}},
		"RateLimitError":      &RateLimitError{APIError: APIError{TradeSmartError: TradeSmartError{Message: "too many"}}, RetryAfter: &retry},
		"ResponseParseError":  &ResponseParseError{TradeSmartError: TradeSmartError{Message: "not JSON"}},
		"SubscriptionLimitEr": &SubscriptionLimitError{TradeSmartError{Message: "over 1000"}},
	}
	want := map[string]string{
		"TradeSmartError": "m1", "ConfigurationError": "client is closed", "NetworkError": "connection refused",
		"RateLimitError": "too many", "ResponseParseError": "not JSON", "SubscriptionLimitEr": "over 1000",
	}
	for name, err := range errs {
		if err.Error() != want[name] {
			t.Errorf("%s: Error() = %q, want %q", name, err.Error(), want[name])
		}
	}
}

func TestOrderStatusUnknownUnwrap(t *testing.T) {
	err := unknownError("PlaceOrder", "read timed out after sending", nil, "")
	if errors.Unwrap(err) != nil {
		t.Errorf("Unwrap of an OrderStatusUnknownError without a cause = %v, want nil", errors.Unwrap(err))
	}
	if errors.Is(err, context.Canceled) {
		t.Error("an OrderStatusUnknownError without a cause matched context.Canceled")
	}
	// Set only by a cancellation after sending: both checks hold.
	err.cause = context.Canceled
	var unknown *OrderStatusUnknownError
	if !errors.As(error(err), &unknown) || !errors.Is(err, context.Canceled) {
		t.Error("a cancelled OrderStatusUnknownError is not both unknown and context.Canceled")
	}
	if !strings.HasPrefix(err.Error(), "PlaceOrder: order status unknown: ") {
		t.Errorf("Error() = %q", err.Error())
	}
	if err.Endpoint != "PlaceOrder" || err.SlicedResult != nil {
		t.Errorf("fields = %+v", err)
	}
}

func TestRESTPathErrorsDoNotUnwrap(t *testing.T) {
	for _, c := range errorClasses() {
		if c.name == "OrderStatusUnknownError" {
			continue
		}
		if inner := errors.Unwrap(c.make()); inner != nil {
			t.Errorf("%s unwraps to %v", c.name, inner)
		}
	}
}

func TestAPIErrorTextHasNoSecret(t *testing.T) {
	tree, err := parseJSON([]byte(`{"stat":"Not_Ok","emsg":"bad susertoken=abc","susertoken":"abc","nested":{"note":"Bearer abc"}}`))
	if err != nil {
		t.Fatal(err)
	}
	obj := tree.(*RawObject)
	status := 401
	requestTime := time.Date(2026, 12, 3, 9, 0, 0, 0, IST)
	e := &AuthenticationError{apiErrorOf("Session expired: susertoken=abc", "Limits", &status, "bad susertoken=abc", &requestTime, obj)}
	text := fmt.Sprintf("%v %+v %s", e, e, e.Error())
	if strings.Contains(text, "abc") {
		t.Errorf("error text holds the token: %s", text)
	}
	raw := e.Raw.String()
	if strings.Contains(raw, "abc") {
		t.Errorf("Raw holds the token: %s", raw)
	}
	if e.Emsg != "bad susertoken=***" {
		t.Errorf("Emsg = %q", e.Emsg)
	}
	if v, _ := obj.Get("susertoken"); v != "abc" {
		t.Error("building the error changed the caller's object")
	}
	if e.Endpoint != "Limits" || *e.HTTPStatus != 401 || !e.RequestTime.Equal(requestTime) {
		t.Errorf("fields = %+v", e.APIError)
	}
}

func TestBodiesAreRedactedAndCut(t *testing.T) {
	body := `{"susertoken":"abc"}` + strings.Repeat("x", 3000)
	unknown := unknownError("PlaceOrder", "not JSON", nil, body)
	parse := parseError("Limits: response is not JSON", body)
	for name, got := range map[string]string{"unknown": unknown.Body, "parse": parse.Body} {
		if strings.Contains(got, "abc") {
			t.Errorf("%s body holds the token", name)
		}
		if n := len([]rune(got)); n != 2000 {
			t.Errorf("%s body has %d characters, want 2000", name, n)
		}
	}
	// Characters, not bytes: a multi-byte character is never cut in half.
	accented := string(rune(0xe9))
	cut := redactBody(strings.Repeat(accented, 2500), 2000)
	if len([]rune(cut)) != 2000 || cut != strings.Repeat(accented, 2000) {
		t.Errorf("cut by characters failed: %d runes", len([]rune(cut)))
	}
}

func TestValidationError(t *testing.T) {
	e := validationError("qty", "greater_than_equal", "must be at least 1")
	if e.Error() != "Invalid request parameters: qty" {
		t.Errorf("Error() = %q", e.Error())
	}
	if len(e.Errors) != 1 {
		t.Fatalf("Errors = %+v", e.Errors)
	}
	fe := e.Errors[0]
	if fe.Type != "greater_than_equal" || len(fe.Loc) != 1 || fe.Loc[0] != "qty" || fe.Msg != "must be at least 1" {
		t.Errorf("FieldError = %+v", fe)
	}
	var base *TradeSmartError
	if !errors.As(error(e), &base) {
		t.Error("not a TradeSmartError")
	}

	// A rule that spans several fields has an empty loc, and its message names the rule.
	cross := validationError("", "value_error", "MTF is not offered for MCX")
	if cross.Error() != "Invalid request parameters: MTF is not offered for MCX" {
		t.Errorf("Error() = %q", cross.Error())
	}
	if cross.Errors[0].Loc == nil || len(cross.Errors[0].Loc) != 0 {
		t.Errorf("Loc = %#v, want an empty list", cross.Errors[0].Loc)
	}
}

func TestFromFieldInput(t *testing.T) {
	e := fromFieldInput(errFieldInput{field: "time", reason: "the date does not exist"})
	if e.Error() != "Invalid request parameters: time" {
		t.Errorf("Error() = %q", e.Error())
	}
	fe := e.Errors[0]
	if fe.Type != "value_error" || len(fe.Loc) != 1 || fe.Loc[0] != "time" || fe.Msg != "the date does not exist" {
		t.Errorf("FieldError = %+v", fe)
	}
}

func TestNilErrorReceiversDoNotPanic(t *testing.T) {
	var rejected *OrderRejectedError
	var apiErr *APIError
	if rejected.As(&apiErr) {
		t.Error("a nil *OrderRejectedError matched")
	}
}
