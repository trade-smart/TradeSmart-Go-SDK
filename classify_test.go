package tradesmart

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestClassifyKeepsTheServerRequestTime(t *testing.T) {
	got := classify("Limits", 200, []byte(`{"stat":"Not_Ok","emsg":"Bad","request_time":"10:15:30 02-01-2026"}`),
		false, expectObject, false)
	var apiErr *APIError
	if !errors.As(got.err, &apiErr) {
		t.Fatalf("err = %v, want an *APIError", got.err)
	}
	want := time.Date(2026, 1, 2, 10, 15, 30, 0, time.FixedZone("IST", 5*3600+1800))
	if apiErr.RequestTime == nil || !apiErr.RequestTime.Equal(want) {
		t.Errorf("request time = %v, want %v", apiErr.RequestTime, want)
	}

	got = classify("Limits", 200, []byte(`{"stat":"Not_Ok","emsg":"Bad","request_time":5}`), false, expectObject, false)
	if !errors.As(got.err, &apiErr) || apiErr.RequestTime != nil {
		t.Errorf("a request_time that is not text: %v, want an *APIError without a request time", got.err)
	}
}

func TestClassifyKeepsTheRedactedReplyAsRaw(t *testing.T) {
	body := `{"stat":"Not_Ok","emsg":"Bad","susertoken":"SYNTHSECRET1","nested":{"access_token":"SYNTHSECRET2"}}`
	got := classify("Limits", 400, []byte(body), false, expectObject, false)
	var apiErr *APIError
	if !errors.As(got.err, &apiErr) {
		t.Fatalf("err = %v, want an *APIError", got.err)
	}
	if apiErr.Raw == nil {
		t.Fatal("Raw is nil, want the reply")
	}
	if raw := apiErr.Raw.String(); strings.Contains(raw, "SYNTHSECRET") || !strings.Contains(raw, `"emsg":"Bad"`) {
		t.Errorf("Raw = %s, want the reply with its secrets masked", raw)
	}
	assertNoValueInError(t, got.err, "SYNTHSECRET")
}

func TestClassifyUnknownAndParseErrorsHoldNoSecret(t *testing.T) {
	body := `{"stat":"Oi created","al_id":" ","susertoken":"SYNTHSECRET1"}`
	got := classify("PlaceGTTOrder", 200, []byte(body), true, expectObject, false)
	var unknown *OrderStatusUnknownError
	if !errors.As(got.err, &unknown) {
		t.Fatalf("err = %v, want an *OrderStatusUnknownError", got.err)
	}
	if unknown.Endpoint != "PlaceGTTOrder" || unknown.HTTPStatus == nil || *unknown.HTTPStatus != 200 {
		t.Errorf("endpoint/status = %q/%v, want PlaceGTTOrder/200", unknown.Endpoint, unknown.HTTPStatus)
	}
	if !strings.Contains(unknown.Error(), "check pending_gtts() before retrying") {
		t.Errorf("message = %q, want it to point at pending_gtts()", unknown.Error())
	}
	if !strings.Contains(unknown.Body, `"al_id":" "`) {
		t.Errorf("body = %q, want the redacted reply", unknown.Body)
	}
	assertNoValueInError(t, got.err, "SYNTHSECRET")

	got = classify("PlaceOrder", 502, []byte(`<html>susertoken=SYNTHSECRET1</html>`), true, expectObject, false)
	if !errors.As(got.err, &unknown) || !strings.Contains(unknown.Error(), "check orders() before retrying") {
		t.Errorf("err = %v, want an *OrderStatusUnknownError pointing at orders()", got.err)
	}
	assertNoValueInError(t, got.err, "SYNTHSECRET")

	got = classify("Limits", 200, []byte(`{"hello":"world","access_token":"SYNTHSECRET1"}`), false, expectObject, false)
	var parseErr *ResponseParseError
	if !errors.As(got.err, &parseErr) || !strings.Contains(parseErr.Body, "hello") {
		t.Errorf("err = %v, want a *ResponseParseError with the redacted body", got.err)
	}
	assertNoValueInError(t, got.err, "SYNTHSECRET")
}

func TestClassifyStatusClassOnAListKeepsNoRaw(t *testing.T) {
	got := classify("Positions", 503, []byte(`[{"susertoken":"SYNTHSECRET1"}]`), false, expectList, false)
	var serverErr *ServerError
	if !errors.As(got.err, &serverErr) {
		t.Fatalf("err = %v, want a *ServerError", got.err)
	}
	if serverErr.Raw != nil {
		t.Errorf("Raw = %v, want nil (the reply is not an object)", serverErr.Raw)
	}
	assertNoValueInError(t, got.err, "SYNTHSECRET")
}

func TestClassifyTooDeepIsNotJSON(t *testing.T) {
	deep := strings.Repeat("[", 600) + strings.Repeat("]", 600)
	got := classify("PlaceOrder", 200, []byte(deep), true, expectObject, false)
	var unknown *OrderStatusUnknownError
	if !errors.As(got.err, &unknown) {
		t.Fatalf("write: err = %v, want an *OrderStatusUnknownError", got.err)
	}
	got = classify("Positions", 200, []byte(deep), false, expectList, false)
	var parseErr *ResponseParseError
	if !errors.As(got.err, &parseErr) {
		t.Errorf("read: err = %v, want a *ResponseParseError", got.err)
	}
}

func TestClassifyInvalidOiComparesLikeCasefold(t *testing.T) {
	// Python's casefold() turns the dotted capital I into i + U+0307 and keeps the dotless i: neither is
	// the word, so both stay unknown.
	for _, stat := range []string{"\u0130nvalid Oi", "\u0131nvalid oi", "Invalid Oi\u00a0", "Invalid\\tOi"} {
		got := classify("CancelOCOOrder", 200, []byte(`{"stat":"`+stat+`","al_id":"1"}`), true, expectObject, false)
		var unknown *OrderStatusUnknownError
		if !errors.As(got.err, &unknown) {
			t.Errorf("stat %q: err = %v, want an *OrderStatusUnknownError", stat, got.err)
		}
	}
}

func TestClassifyAuthenticationWordsIgnoreCaseLikePython(t *testing.T) {
	// re.IGNORECASE matches the dotted capital I and the dotless i to i, the long s to s, the Kelvin sign
	// to k ("invalid access token" holds a k).
	for _, emsg := range []string{"SESS\u0130ON EXP\u0130RED", "invalid acct \u0131d", "\u017fession expired", "INVALID SESSION",
		"INVALID ACCESS TO\u212aEN"} {
		got := classify("Limits", 200, []byte(`{"stat":"Not_Ok","emsg":"`+emsg+`"}`), false, expectObject, false)
		var authErr *AuthenticationError
		if !errors.As(got.err, &authErr) {
			t.Errorf("emsg %q: err = %T, want an *AuthenticationError", emsg, got.err)
		}
	}
	got := classify("Limits", 200, []byte(`{"stat":"Not_Ok","emsg":"sessionexpired"}`), false, expectObject, false)
	var authErr *AuthenticationError
	if errors.As(got.err, &authErr) {
		t.Errorf("emsg without the words: err = %T, want a plain *APIError", got.err)
	}
}

func TestClassifyNoDataIsASCIICaseInsensitive(t *testing.T) {
	got := classify("OrderBook", 200, []byte(`{"stat":"Not_Ok","emsg":"No Data"}`), false, expectList, true)
	if got.kind != classEmpty || got.err != nil {
		t.Errorf("kind = %v, err = %v, want the empty signal", got.kind, got.err)
	}
	if list, ok := got.body.([]any); !ok || len(list) != 0 {
		t.Errorf("body = %#v, want an empty list", got.body)
	}
	// allow-empty never applies to a write with its own success word.
	got = classify("CancelGTTOrder", 200, []byte(`{"stat":"Not_Ok","emsg":"no data"}`), true, expectObject, true)
	var rejected *OrderRejectedError
	if !errors.As(got.err, &rejected) {
		t.Errorf("err = %v, want an *OrderRejectedError", got.err)
	}
}

func TestClassifyIcebergFalseReason(t *testing.T) {
	// A blank rejreason and no emsg: the blank text is the emsg, and the message says there was none.
	got := classify("PlaceIceBergOrder", 200, []byte(`{"stat":"false","rejreason":" "}`), true, expectObject, false)
	var rejected *OrderRejectedError
	if !errors.As(got.err, &rejected) {
		t.Fatalf("err = %v, want an *OrderRejectedError", got.err)
	}
	if rejected.Emsg != " " || rejected.Error() != "PlaceIceBergOrder failed (no error message from the server)" {
		t.Errorf("emsg/message = %q/%q", rejected.Emsg, rejected.Error())
	}
}
