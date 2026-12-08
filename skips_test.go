package tradesmart

import (
	"sync"
	"testing"
)

// pinnedSkips is the one list of conformance cases this SDK skips, per vector file, each with its reason.
// A case may be skipped only when its input cannot be written in Go at all (specifications/conformance,
// "Inexpressible cases"); the contract rule itself is unchanged. Every skip goes through runVector, which
// reads this list: a listed name that no longer exists in its file fails TestPinnedSkipsExist, and a case
// skipped without being listed fails in runVector.
var pinnedSkips = map[string]map[string]string{ //nolint:gosec // skip reasons, no credential
	"scrip_keys.json": {
		"pair_with_non_string_token": "not expressible in Go's type system: a ScripKey's Token is a string, " +
			"so a pair with a number token cannot be built",
	},
	"read_payloads.json": {
		"error_order_history_integer_id":   "not expressible in Go's type system: an order id is a string parameter",
		"error_quote_integer_token":        "not expressible in Go's type system: a token is a string parameter",
		"error_historical_data_float_time": "not expressible in Go's type system: Epoch takes integer seconds, no float time input exists",
	},
	"order_validation.json": {
		"error_integer_algo_id":       "not expressible in Go's type system: AlgoID is a *string",
		"error_boolean_algo_id":       "not expressible in Go's type system: AlgoID is a *string",
		"error_boolean_quantity":      "not expressible in Go's type system: Quantity is an int64",
		"gtt_error_place_integer_tag": "not expressible in Go's type system: Tag is a string",
		"gtt_error_place_boolean_trigger_value": "not expressible in Go's type system: TriggerValue is a Price " +
			"(PriceOf, PriceText, PriceInt or PriceFloat), never a bool",
		"gtt_error_modify_integer_alert_id": "not expressible in Go's type system: an alert id is a string parameter",
		"gtt_error_cancel_integer_alert_id": "not expressible in Go's type system: an alert id is a string parameter",
	},
	"oco_requests.json": {
		"error_place_boolean_quantity": "not expressible in Go's type system: Quantity is an int64",
		"error_place_boolean_trigger_value": "not expressible in Go's type system: OcoLeg.TriggerValue is a Price " +
			"(PriceOf, PriceText, PriceInt or PriceFloat), never a bool",
		"error_cancel_integer_alert_id": "not expressible in Go's type system: an alert id is a string parameter",
	},
	"slice_plan.json": {
		"quantity_fraction_is_an_error":  "not expressible in Go's type system: Quantity is an int64",
		"quantity_boolean_is_an_error":   "not expressible in Go's type system: Quantity is an int64",
		"max_slices_boolean_is_an_error": "not expressible in Go's type system: MaxSlices is an int",
	},
}

// vectorRuns records every conformance case that runVector started (run or skipped through pinnedSkips),
// per vector file, so the completeness check after the whole run can name a case no test reached.
var vectorRuns = struct {
	sync.Mutex
	cases map[string]map[string]bool
}{cases: map[string]map[string]bool{}}

// recordVectorCase marks case name of file as reached.
func recordVectorCase(file, name string) {
	vectorRuns.Lock()
	defer vectorRuns.Unlock()
	if vectorRuns.cases[file] == nil {
		vectorRuns.cases[file] = map[string]bool{}
	}
	vectorRuns.cases[file][name] = true
}

// recordedVectorCases returns a copy of the cases reached so far.
func recordedVectorCases() map[string]map[string]bool {
	vectorRuns.Lock()
	defer vectorRuns.Unlock()
	out := make(map[string]map[string]bool, len(vectorRuns.cases))
	for file, names := range vectorRuns.cases {
		out[file] = make(map[string]bool, len(names))
		for name := range names {
			out[file][name] = true
		}
	}
	return out
}

// runVector runs case name of the vector file as a subtest: it records the case, skips it with its reason
// when it is in pinnedSkips, and fails a case that body skipped without being listed there.
func runVector(t *testing.T, file, name string, body func(t *testing.T)) bool {
	t.Helper()
	return t.Run(name, func(t *testing.T) {
		recordVectorCase(file, name)
		if reason, skip := pinnedSkips[file][name]; skip {
			t.Skip(reason)
		}
		defer func() {
			if t.Skipped() {
				t.Errorf("case %q of %s was skipped without being in pinnedSkips", name, file)
			}
		}()
		body(t)
	})
}
