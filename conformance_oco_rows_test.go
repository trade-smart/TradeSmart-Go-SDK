package tradesmart

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"
)

// ocoRow is what the oco_rows.json checks read from a Gtt or a TriggeredGtt.
type ocoRow struct {
	alertID          *string
	first, second    *OcoLegRow
	triggers         []OcoTrigger
	isOco            bool
	stopLoss, target *OcoSide
}

// vectorDecimal checks a decimal against a vector value: null is nil, text and numbers compare as decimal
// numbers ("1430.00" equals "1430").
func vectorDecimal(t *testing.T, what string, got *decimal.Decimal, want any) {
	t.Helper()
	var text string
	switch want := want.(type) {
	case nil:
		if got != nil {
			t.Errorf("%s = %v, want null", what, got)
		}
		return
	case string:
		text = want
	case json.Number:
		text = string(want)
	default:
		t.Fatalf("%s: vector value %T", what, want)
	}
	if got == nil || !got.Equal(decimal.RequireFromString(text)) {
		t.Errorf("%s = %v, want %s", what, got, text)
	}
}

// checkOcoLeg checks one leg against {quantity, price, trigger_price} or null.
func checkOcoLeg(t *testing.T, what string, got *OcoLegRow, want any) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Errorf("%s = %+v, want null", what, got)
		}
		return
	}
	o := want.(*RawObject)
	if got == nil {
		t.Fatalf("%s is nil, want a leg", what)
	}
	q, _ := o.Get("quantity")
	switch q := q.(type) {
	case nil:
		if got.Quantity != nil {
			t.Errorf("%s quantity = %d, want null", what, *got.Quantity)
		}
	case json.Number:
		n, _ := q.Int64()
		if got.Quantity == nil || *got.Quantity != n {
			t.Errorf("%s quantity = %v, want %d", what, got.Quantity, n)
		}
	}
	price, _ := o.Get("price")
	vectorDecimal(t, what+" price", got.Price, price)
	trigger, _ := o.Get("trigger_price")
	vectorDecimal(t, what+" trigger_price", got.TriggerPrice, trigger)
}

// checkOcoSide checks stop_loss or target against {leg: first|second, trigger_value} or null.
func checkOcoSide(t *testing.T, what string, row ocoRow, got *OcoSide, want any) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Errorf("%s = %+v, want null", what, got)
		}
		return
	}
	o := want.(*RawObject)
	if got == nil {
		t.Fatalf("%s is nil, want a side", what)
	}
	leg := vectorString(t, o, "leg")
	wantLeg := row.first
	if leg == "second" {
		wantLeg = row.second
	}
	if wantLeg == nil || got.Leg.Raw != wantLeg.Raw {
		t.Errorf("%s leg is not the %s leg", what, leg)
	}
	value, _ := o.Get("trigger_value")
	tv := got.TriggerValue
	vectorDecimal(t, what+" trigger_value", &tv, value)
}

// TestConformanceOcoRows parses every oco_rows.json row as a list item of its read (a Gtt of
// GetPendingGTTOrder or a TriggeredGtt of GetTrgOi) and checks the legs, the triggers and the readers
// IsOco, StopLoss and Target.
func TestConformanceOcoRows(t *testing.T) {
	vectors := loadVectors(t, "oco_rows.json")
	if len(vectors.Cases) != 9 {
		t.Fatalf("oco_rows.json has %d cases, want 9 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	c, _, _ := memClient(t, nil)
	for _, tc := range vectors.Cases {
		runVector(t, "oco_rows.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			wire, _ := input.Get("row")
			var row ocoRow
			switch list := vectorString(t, input, "list"); list {
			case "pending":
				g, err := decodeGtt(wire, c.parseContext("GetPendingGTTOrder"), false)
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				row = ocoRow{g.AlertID, g.OcoFirst, g.OcoSecond, g.OcoTriggers, g.IsOco(), g.StopLoss(), g.Target()}
			case "triggered":
				g, err := decodeTriggeredGtt(wire, c.parseContext("GetTrgOi"), false)
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				row = ocoRow{g.AlertID, g.OcoFirst, g.OcoSecond, g.OcoTriggers, g.IsOco(), g.StopLoss(), g.Target()}
			default:
				t.Fatalf("unknown list %q", list)
			}

			eqString(t, "alert_id", row.alertID, vectorString(t, expected, "alert_id"))
			if want := vectorBool(t, expected, "is_oco"); row.isOco != want {
				t.Errorf("is_oco = %v, want %v", row.isOco, want)
			}
			first, _ := expected.Get("oco_first")
			checkOcoLeg(t, "oco_first", row.first, first)
			second, _ := expected.Get("oco_second")
			checkOcoLeg(t, "oco_second", row.second, second)

			triggers, _ := expected.Get("oco_triggers")
			if triggers == nil {
				// A Go list field is never nil: the vector's null list (absent, or a failing item) is empty.
				if row.triggers == nil || len(row.triggers) != 0 {
					t.Errorf("oco_triggers = %#v, want an empty list (null)", row.triggers)
				}
			} else {
				items := triggers.([]any)
				if len(row.triggers) != len(items) {
					t.Fatalf("%d triggers, want %d", len(row.triggers), len(items))
				}
				for i, item := range items {
					o := item.(*RawObject)
					eqString(t, "var_name", row.triggers[i].VarName, vectorString(t, o, "var_name"))
					value, _ := o.Get("trigger_value")
					vectorDecimal(t, "trigger_value", row.triggers[i].TriggerValue, value)
				}
			}

			stopLoss, _ := expected.Get("stop_loss")
			checkOcoSide(t, "stop_loss", row, row.stopLoss, stopLoss)
			target, _ := expected.Get("target")
			checkOcoSide(t, "target", row, row.target, target)
		})
	}
}

// TestOcoReadersEdgeCases covers the reader rules the vectors leave out: a plain GTT row, equal triggers,
// a doubled var_name and a missing trigger give no side, and the slots are matched by var_name, never by
// list position.
func TestOcoReadersEdgeCases(t *testing.T) {
	c, _, _ := memClient(t, nil)
	leg := func(prc string) string {
		return `{"trantype":"B","prctyp":"LMT","qty":1,"prc":"` + prc + `","prd":"C"}`
	}
	row := func(aiT, triggers string) *Gtt {
		t.Helper()
		tree, err := parseJSON([]byte(`{"stat":"Ok","al_id":"26111800000009","ai_t":"` + aiT + `","oivariable":` + triggers +
			`,"place_order_params":` + leg("1440") + `,"place_order_params_leg2":` + leg("1160") + `}`))
		if err != nil {
			t.Fatal(err)
		}
		g, err := decodeGtt(tree, c.parseContext("GetPendingGTTOrder"), false)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	none := func(name string, g *Gtt, isOco bool) {
		t.Helper()
		if g.IsOco() != isOco || g.StopLoss() != nil || g.Target() != nil {
			t.Errorf("%s: IsOco %v, StopLoss %+v, Target %+v; want IsOco %v and no sides", name, g.IsOco(),
				g.StopLoss(), g.Target(), isOco)
		}
	}
	none("plain GTT", row("LTP_B_O", `[{"var_name":"x","d":"1430"},{"var_name":"y","d":"1170"}]`), false)
	none("equal triggers", row("LMT_BOS_O", `[{"var_name":"x","d":"1430.00"},{"var_name":"y","d":"1430"}]`), true)
	none("doubled x", row("LMT_BOS_O", `[{"var_name":"x","d":"1430"},{"var_name":"x","d":"1170"},{"var_name":"y","d":"1170"}]`), true)
	none("missing y", row("LMT_BOS_O", `[{"var_name":"x","d":"1430"}]`), true)
	none("null trigger", row("LMT_BOS_O", `[{"var_name":"x","d":"1430"},{"var_name":"y","d":null}]`), true)

	// y listed first: the sides still pair by var_name.
	g := row("LMT_SOB_O", `[{"var_name":"y","d":"1430"},{"var_name":"x","d":"1170"}]`)
	sl, tg := g.StopLoss(), g.Target()
	if sl == nil || tg == nil || sl.Leg.Raw != g.OcoFirst.Raw || tg.Leg.Raw != g.OcoSecond.Raw ||
		!sl.TriggerValue.Equal(decimal.RequireFromString("1170")) || !tg.TriggerValue.Equal(decimal.RequireFromString("1430")) {
		t.Errorf("SELL sides by var_name: stop-loss %+v, target %+v", sl, tg)
	}
	var nilRow *Gtt
	if nilRow.IsOco() || nilRow.StopLoss() != nil || nilRow.Target() != nil {
		t.Error("a nil row has no OCO sides")
	}
}

func TestOcoReadersOfATriggeredRowAndNil(t *testing.T) {
	var nilRow *TriggeredGtt
	if nilRow.IsOco() || nilRow.StopLoss() != nil || nilRow.Target() != nil {
		t.Error("a nil triggered row has no OCO sides")
	}
}
