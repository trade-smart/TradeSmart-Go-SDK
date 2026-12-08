package tradesmart

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/shopspring/decimal"
)

// mustEncode converts and encodes v, failing the test on an error.
func mustEncode(t *testing.T, v any) string {
	t.Helper()
	body, err := encodePayload(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(body)
}

// assertValueRefused checks that v is refused with one *RequestValidationError entry at loc, the message
// naming the path, and that no rendering of the error holds any of values.
func assertValueRefused(t *testing.T, v any, loc []string, path string, values ...string) {
	t.Helper()
	ordered, err := toOrdered(v)
	var rve *RequestValidationError
	if !errors.As(err, &rve) {
		t.Fatalf("toOrdered = %+v, %v; want *RequestValidationError", ordered, err)
	}
	if len(rve.Errors) != 1 || !slices.Equal(rve.Errors[0].Loc, loc) {
		t.Errorf("errors = %+v, want one entry at %q", rve.Errors, loc)
	}
	if want := "Invalid request parameters: " + path; rve.Error() != want {
		t.Errorf("message = %q, want %q", rve.Error(), want)
	}
	assertNoValueInError(t, err, values...)
}

func TestPayloadMapKeysAreSorted(t *testing.T) {
	got := mustEncode(t, map[string]any{"b": "2", "a": "1", "c": map[string]any{"z": "x", "y": "w"}})
	if want := `jData={"a":"1","b":"2","c":{"y":"w","z":"x"}}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestPayloadKeepsItsOrder(t *testing.T) {
	got := mustEncode(t, Payload{
		{"uid", "U1"},
		{"b", "2"},
		{"a", Payload{{"z", "1"}, {"y", []any{"p", Payload{{"k", "v"}}}}}},
	})
	if want := `jData={"uid":"U1","b":"2","a":{"z":"1","y":["p",{"k":"v"}]}}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestPayloadConvertsValuesToWireStrings(t *testing.T) {
	got := mustEncode(t, Payload{
		{"yes", true},
		{"no", false},
		{"int", 5},
		{"int8", int8(-8)},
		{"uint64", uint64(math.MaxUint64)},
		{"dec", decimal.RequireFromString("101.10")},
		{"price", PriceText("2000.50")},
		{"enum", ExchangeNSE},
		{"text", "M&M"},
		{"fields", []Field{{"k", "v"}}},
	})
	want := `jData={"yes":"Yes","no":"No","int":"5","int8":"-8","uint64":"18446744073709551615",` +
		`"dec":"101.10","price":"2000.50","enum":"NSE","text":"M%26M","fields":{"k":"v"}}`
	if got != want {
		t.Errorf("body\n got %s\nwant %s", got, want)
	}
}

func TestPayloadRefusesAFloat(t *testing.T) {
	type rate float64
	assertValueRefused(t, Payload{{"prc", 101.5}}, []string{"prc"}, "prc", "101.5")
	assertValueRefused(t, map[string]any{"qty": float32(2)}, []string{"qty"}, "qty")
	assertValueRefused(t, Payload{{"r", rate(1.25)}}, []string{"r"}, "r", "1.25")
}

func TestPayloadNamedBoolAndIntegerKinds(t *testing.T) {
	type flag bool
	type count uint8
	if got := mustEncode(t, Payload{{"f", flag(true)}, {"c", count(7)}}); got != `jData={"f":"Yes","c":"7"}` {
		t.Errorf("body = %s", got)
	}
}

func TestPayloadRefusesNilAtDepthTwo(t *testing.T) {
	assertValueRefused(t, Payload{{"uid", "U1"}, {"params", map[string]any{"x": nil}}}, []string{"params", "x"}, "params.x")
	assertValueRefused(t, Payload{{"list", []any{"a", nil}}}, []string{"list", "1"}, "list[1]")
	assertValueRefused(t, Payload{{"list", []any{Payload{{"d", nil}}}}}, []string{"list", "0", "d"}, "list[0].d")
	assertValueRefused(t, Payload{{"top", nil}}, []string{"top"}, "top")
}

func TestPayloadRefusesOtherTypes(t *testing.T) {
	type custom struct{ secret string }
	assertValueRefused(t, Payload{{"x", custom{"hidden"}}}, []string{"x"}, "x", "hidden")
	s := "pointer"
	assertValueRefused(t, Payload{{"p", &s}}, []string{"p"}, "p", "pointer")
	assertValueRefused(t, Payload{{"m", map[string]string{"k": "v"}}}, []string{"m"}, "m")
}

func TestPayloadRefusesAnInvalidPrice(t *testing.T) {
	assertValueRefused(t, Payload{{"legs", []any{Payload{{"prc", PriceText("1_0")}}}}}, []string{"legs", "0", "prc"}, "legs[0].prc", "1_0")
	assertValueRefused(t, Payload{{"prc", Price{}}}, []string{"prc"}, "prc")
}

func TestPayloadRefusesADuplicateKey(t *testing.T) {
	assertValueRefused(t, Payload{{"prc", "1"}, {"qty", "2"}, {"prc", "3"}}, []string{"prc"}, "prc")
}

func TestPayloadRefusesNestingTooDeep(t *testing.T) {
	cyclic := map[string]any{}
	cyclic["self"] = cyclic
	_, err := toOrdered(cyclic)
	var rve *RequestValidationError
	if !errors.As(err, &rve) {
		t.Fatalf("err = %v, want *RequestValidationError", err)
	}
	deep := any("leaf")
	for i := 0; i < maxWireDepth; i++ {
		deep = []any{deep}
	}
	if _, err := toOrdered(Payload{{"ok", deep}}); err != nil {
		t.Errorf("nesting of %d levels refused: %v", maxWireDepth, err)
	}
	if _, err := toOrdered(Payload{{"deep", []any{deep}}}); !errors.As(err, &rve) {
		t.Errorf("nesting deeper than %d levels: err = %v, want *RequestValidationError", maxWireDepth, err)
	}
}

func TestPayloadRefusesANilTopLevel(t *testing.T) {
	_, err := toOrdered(nil)
	var rve *RequestValidationError
	if !errors.As(err, &rve) {
		t.Fatalf("err = %v, want *RequestValidationError", err)
	}
}

func TestPayloadEmptyPayloadAndMap(t *testing.T) {
	for _, v := range []any{Payload{}, Payload(nil), map[string]any{}} {
		if got := mustEncode(t, v); got != "jData={}" {
			t.Errorf("%#v encodes as %s, want jData={}", v, got)
		}
	}
}
