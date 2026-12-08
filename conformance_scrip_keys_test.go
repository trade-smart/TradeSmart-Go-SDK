package tradesmart

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// scripKeyInputs maps a vector input to the ScripKeys a Go caller passes: a string through ParseScripKey's
// parsing (numbered by its place in the list), an [exchange, token] pair as a ScripKey literal. It returns the
// parse error of the first string that fails.
func scripKeyInputs(t *testing.T, input any) ([]ScripKey, error) {
	t.Helper()
	items, isList := input.([]any)
	if !isList {
		items = []any{input}
	}
	keys := make([]ScripKey, 0, len(items))
	for i, item := range items {
		switch v := item.(type) {
		case string:
			key, err := scripKeyFromText(v, i)
			if err != nil {
				return nil, err
			}
			keys = append(keys, key)
		case []any:
			exchange, ok1 := v[0].(string)
			token, ok2 := v[1].(string)
			if len(v) != 2 || !ok1 || !ok2 {
				t.Fatalf("item %d is not a pair of strings", i)
			}
			keys = append(keys, ScripKey{Exchange: exchange, Token: token})
		default:
			t.Fatalf("item %d has an unexpected type %T", i, item)
		}
	}
	return keys, nil
}

func TestConformanceScripKeys(t *testing.T) {
	vectors := loadVectors(t, "scrip_keys.json")
	if len(vectors.Cases) != 16 {
		t.Fatalf("scrip_keys.json has %d cases, want 16 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "scrip_keys.json", tc.Name, func(t *testing.T) {
			input, _ := tc.Input.(*RawObject).Get("instruments")
			expected := tc.Expected.(*RawObject)
			keys, err := scripKeyInputs(t, input)
			var wire []string
			if err == nil {
				wire, err = normaliseScripKeys(keys)
			}
			if want, isError := expected.Get("error"); isError {
				if want != "RequestValidationError" {
					t.Fatalf("unexpected expected error %v", want)
				}
				var invalid *RequestValidationError
				if !errors.As(err, &invalid) {
					t.Fatalf("keys = %q, err = %v; want a *RequestValidationError", wire, err)
				}
				if len(invalid.Errors) != 1 || len(invalid.Errors[0].Loc) != 2 || invalid.Errors[0].Loc[0] != "instruments" ||
					invalid.Errors[0].Type != "value_error" {
					t.Errorf("errors = %+v, want one value_error at instruments.<index>", invalid.Errors)
				}
				return
			}
			if err != nil {
				t.Fatalf("normaliseScripKeys: %v", err)
			}
			wantRaw, _ := expected.Get("keys")
			want := []string{}
			for _, k := range wantRaw.([]any) {
				want = append(want, k.(string))
			}
			if !slices.Equal(wire, want) {
				t.Errorf("keys = %q, want %q", wire, want)
			}
		})
	}
}

func TestParseScripKeyNormalisesTheExchange(t *testing.T) {
	key, err := ParseScripKey(" nse |22")
	if err != nil {
		t.Fatal(err)
	}
	if key != (ScripKey{Exchange: "NSE", Token: "22"}) || key.String() != "NSE|22" {
		t.Fatalf("ParseScripKey = %#v (%s), want NSE|22", key, key)
	}
}

func TestParseScripKeyErrorsNameTheItemNeverTheValue(t *testing.T) {
	cases := map[string]string{
		"NSE22":     "expected EXCH|TOKEN",
		"XYZ|22":    "unknown exchange",
		"NSE|":      "invalid token",
		"NSE|2 2":   "invalid token",
		"NSE|22#23": "invalid token",
		"NSE|22|23": "invalid token",
		"NSE|2\t2":  "invalid token",
	}
	for text, reason := range cases {
		_, err := ParseScripKey(text)
		var invalid *RequestValidationError
		if !errors.As(err, &invalid) {
			t.Fatalf("ParseScripKey(%q) = %v, want a *RequestValidationError", text, err)
		}
		want := "Invalid request parameters: instruments.0 (" + reason + ")"
		if err.Error() != want {
			t.Errorf("ParseScripKey(%q): %q, want %q", text, err.Error(), want)
		}
		if !slices.Equal(invalid.Errors[0].Loc, []string{"instruments", "0"}) || invalid.Errors[0].Msg != reason {
			t.Errorf("ParseScripKey(%q): errors %+v", text, invalid.Errors)
		}
	}
}

func TestNormaliseScripKeysNamesTheFailingIndex(t *testing.T) {
	_, err := normaliseScripKeys([]ScripKey{{"NSE", "22"}, {"nse", "23"}, {"NSE", "2 4"}})
	if err == nil || !strings.Contains(err.Error(), "instruments."+strconv.Itoa(2)+" (invalid token)") {
		t.Fatalf("err = %v, want the third item named", err)
	}
	_, err = normaliseScripKeys([]ScripKey{{}})
	if err == nil || err.Error() != "Invalid request parameters: instruments.0 (unknown exchange)" {
		t.Fatalf("zero ScripKey: err = %v", err)
	}
}
