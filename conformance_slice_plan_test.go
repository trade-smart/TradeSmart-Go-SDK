package tradesmart

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// slicePlanInt is an integer vector input; a JSON number with a fraction, or any other type, should be a
// pinned skip.
func slicePlanInt(t *testing.T, input *RawObject, key string) int64 {
	t.Helper()
	v, _ := input.Get(key)
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("input %s is %T, want an integer (should be a pinned skip)", key, v)
	}
	i, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		t.Fatalf("input %s is not an integer (should be a pinned skip)", key)
	}
	return i
}

// slicePlanOptInt is an integer vector input that may be null (nil).
func slicePlanOptInt(t *testing.T, input *RawObject, key string) *int64 {
	t.Helper()
	if v, _ := input.Get(key); v == nil {
		return nil
	}
	i := slicePlanInt(t, input, key)
	return &i
}

func TestConformanceSlicePlan(t *testing.T) {
	vectors := loadVectors(t, "slice_plan.json")
	if len(vectors.Cases) != 41 {
		t.Fatalf("slice_plan.json has %d cases, want 41 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "slice_plan.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			exchange, _ := input.Get("exchange")
			// The exchange (any letter case) must resolve as PlaceSlicedOrder resolves it; it does not change the
			// sizing on any exchange.
			if _, err := exchangeCode(Exchange(exchange.(string))); err != nil {
				t.Fatalf("exchange: %v", err)
			}
			quantity := slicePlanInt(t, input, "quantity")
			lot := slicePlanInt(t, input, "lot_size")
			freeze := slicePlanOptInt(t, input, "freeze_quantity")
			capQty := slicePlanOptInt(t, input, "max_slice_quantity")
			maxSlices := int(slicePlanInt(t, input, "max_slices"))

			got, err := planSlices(quantity, lot, freeze, capQty, maxSlices)

			if expected, isObject := tc.Expected.(*RawObject); isObject {
				if want, _ := expected.Get("error"); want != "ValueError" {
					t.Fatalf("unexpected expected error %v", want)
				}
				var invalid *RequestValidationError
				if !errors.As(err, &invalid) {
					t.Fatalf("planSlices = %v, %v; want a *RequestValidationError", got, err)
				}
				if got != nil {
					t.Errorf("planSlices returned slices %v with its error", got)
				}
				// The message never holds a quantity the caller passed (counts only).
				for _, v := range []int64{quantity, lot} {
					if v >= 100 && strings.Contains(err.Error(), strconv.FormatInt(v, 10)) {
						t.Errorf("message %q holds the input value %d", err.Error(), v)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("planSlices: %v", err)
			}
			var want []int64
			for _, v := range tc.Expected.([]any) {
				n, _ := strconv.ParseInt(string(v.(json.Number)), 10, 64)
				want = append(want, n)
			}
			if !slices.Equal(got, want) {
				t.Errorf("planSlices = %v, want %v", got, want)
			}
		})
	}
}

// The refusal for too many slices gives the number of slices needed and says to pass a larger MaxSlices.
func TestSlicePlanTooManySlicesMessage(t *testing.T) {
	_, err := planSlices(45630, 65, ptr(int64(1801)), nil, 25)
	var invalid *RequestValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want a *RequestValidationError", err)
	}
	for _, want := range []string{"26 slices", "MaxSlices", "25"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q does not say %q", err.Error(), want)
		}
	}
}

// An unknown freeze quantity without MaxSliceQuantity says so.
func TestSlicePlanFreezeUnknownMessage(t *testing.T) {
	_, err := planSlices(65, 65, nil, nil, 25)
	if err == nil || !strings.Contains(err.Error(), "freeze quantity unknown") {
		t.Fatalf("err = %v, want the freeze quantity unknown refusal", err)
	}
}
