package tradesmart

import (
	"errors"
	"slices"
	"testing"
)

func TestJDataEscapesExactly(t *testing.T) {
	// Built from byte escapes so no editor turns them into other characters.
	cases := []struct{ in, want string }{
		{"a\"b\\c", `a\"b\\c`},
		{"\x08\x09\x0a\x0c\x0d", `\b\t\n\f\r`},
		{"\x00\x01\x0b\x1f", `\u0000\u0001\u000b\u001f`},
		{"\x7f", "\x7f"},
		{"\xe2\x80\xa8\xe2\x80\xa9", "\xe2\x80\xa8\xe2\x80\xa9"},
		{"<>&'", "<>%26'"},
		{"%&+", "%25%26%2B"},
		{"%26", "%2526"},
		{"= /?#", "= /?#"},
		{"\xf0\x9f\x98\x80", "\xf0\x9f\x98\x80"},
	}
	for _, tc := range cases {
		got := mustEncode(t, Payload{{"k", tc.in}})
		if want := `jData={"k":"` + tc.want + `"}`; got != want {
			t.Errorf("%q encodes as %q, want %q", tc.in, got, want)
		}
	}
}

func TestJDataKeysAreEscapedAndEncoded(t *testing.T) {
	got := mustEncode(t, Payload{{"a&b\"", "1"}})
	if want := `jData={"a%26b\"":"1"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestJDataRefusesInvalidUTF8PerTopLevelKey(t *testing.T) {
	payload := Payload{
		{"uid", "SYNTH1"},
		{"remarks", "bad\xffvalue"},
		{"legs", []any{Payload{{"d", "ok"}}, Payload{{"tsym", "\xed\xbf\xbf"}}}},
		{"params", Payload{{"k\xc3", "fine"}}},
		{"good", "fine"},
	}
	body, err := encodePayload(payload)
	var rve *RequestValidationError
	if !errors.As(err, &rve) {
		t.Fatalf("err = %v, want *RequestValidationError", err)
	}
	if body != nil {
		t.Errorf("body = %q, want nothing", body)
	}
	var fields []string
	for _, fe := range rve.Errors {
		if fe.Type != "string_unicode" {
			t.Errorf("type = %q, want string_unicode", fe.Type)
		}
		fields = append(fields, fe.Loc...)
	}
	if want := []string{"legs", "params", "remarks"}; !slices.Equal(fields, want) {
		t.Errorf("fields = %q, want %q", fields, want)
	}
	if want := "Invalid request parameters: legs, params, remarks (text is not valid UTF-8)"; rve.Error() != want {
		t.Errorf("message = %q, want %q", rve.Error(), want)
	}
	assertNoValueInError(t, err, "SYNTH1", "bad", "value", "\xff", "\xed", "\xc3", "fine")
}

func TestJDataRefusesAnInvalidTopLevelKey(t *testing.T) {
	_, err := encodePayload(Payload{{"bad\xffkey", "v"}})
	var rve *RequestValidationError
	if !errors.As(err, &rve) || len(rve.Errors) != 1 {
		t.Fatalf("err = %v, want one *RequestValidationError entry", err)
	}
	if loc := rve.Errors[0].Loc; len(loc) != 1 || loc[0] != "bad\xef\xbf\xbdkey" {
		t.Errorf("loc = %q, want the key with the invalid byte replaced", loc)
	}
	assertNoValueInError(t, err, "\xff")
}

func TestJDataTopLevelString(t *testing.T) {
	ordered, err := toOrdered("plain")
	if err != nil {
		t.Fatal(err)
	}
	body, err := encodeJData(ordered)
	if err != nil || string(body) != `jData="plain"` {
		t.Errorf("body = %q, %v", body, err)
	}
	ordered, _ = toOrdered("bad\xff")
	if _, err := encodeJData(ordered); err == nil {
		t.Error("invalid UTF-8 in a top-level string was encoded")
	}
}
