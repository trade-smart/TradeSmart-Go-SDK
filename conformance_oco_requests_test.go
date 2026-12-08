package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// vectorOcoLeg maps a leg object of the vectors (absent: the zero OcoLeg).
func vectorOcoLeg(a vectorArgs, key string) OcoLeg {
	leg, ok := a.object(key)
	if !ok {
		return OcoLeg{}
	}
	return OcoLeg{
		TriggerValue: leg.price("trigger_value"),
		Price:        leg.price("price"),
		OrderType:    OrderType(leg.text("order_type")),
		TriggerPrice: leg.price("trigger_price"),
	}
}

func vectorPlaceOco(a vectorArgs) PlaceOcoParams {
	return PlaceOcoParams{
		Exchange:        Exchange(a.text("exchange")),
		Tradingsymbol:   a.text("tradingsymbol"),
		TransactionType: TransactionType(a.text("transaction_type")),
		Quantity:        a.quantity("quantity"),
		Product:         Product(a.text("product")),
		StopLoss:        vectorOcoLeg(a, "stop_loss"),
		Target:          vectorOcoLeg(a, "target"),
		Tag:             a.text("tag"),
		Validity:        Validity(a.text("validity")),
		AlertValidity:   GttValidity(a.text("alert_validity")),
	}
}

func vectorModifyOco(a vectorArgs) ModifyOcoParams {
	return ModifyOcoParams(vectorPlaceOco(a))
}

// TestConformanceOcoRequests runs every oco_requests.json case through PlaceOco, ModifyOco or CancelOco: the
// endpoint and the exact body (the jData encoding of the expected object in the file's own key order), or
// the one *RequestValidationError entry with the vector's loc, nothing sent and no outcome line.
func TestConformanceOcoRequests(t *testing.T) {
	vectors := loadVectors(t, "oco_requests.json")
	if len(vectors.Cases) != 46 {
		t.Fatalf("oco_requests.json has %d cases, want 46 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	endpoints := map[string]string{"place_oco": "PlaceOCOOrder", "modify_oco": "ModifyOCOOrder", "cancel_oco": "CancelOCOOrder"}
	replies := map[string]string{
		"place_oco":  fixture(t, "place_oco_success.json"),
		"modify_oco": fixture(t, "modify_oco_success.json"),
		"cancel_oco": fixture(t, "cancel_oco_success.json"),
	}
	for _, tc := range vectors.Cases {
		runVector(t, "oco_requests.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			method := vectorString(t, input, "method")
			endpoint, ok := endpoints[method]
			if !ok {
				t.Fatalf("no Go call for %q", method)
			}
			rawParams, _ := input.Get("params")
			params := newVectorArgs(t, rawParams)
			top := newVectorArgs(t, input)

			mem := newMemTransport(okReply(replies[method]))
			rec := newLogRecorder()
			cfg := memClientConfig()
			c, err := newWithDeps(vectorString(t, input, "uid"),
				&Options{AccessToken: NewSecret(testToken), Config: &cfg, Logger: slog.New(rec)}, mem, testEnv(t))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })

			ctx := context.Background()
			var id string
			switch method {
			case "place_oco":
				id, err = c.PlaceOco(ctx, vectorPlaceOco(params))
			case "modify_oco":
				id, err = c.ModifyOco(ctx, top.text("alert_id"), vectorModifyOco(params))
			case "cancel_oco":
				id, err = c.CancelOco(ctx, top.text("alert_id"))
			}

			if wantErr, isErr := expected.Get("error"); isErr {
				if wantErr != "RequestValidationError" {
					t.Fatalf("unexpected error kind %v in the vector", wantErr)
				}
				loc, _ := expected.Get("loc")
				want := vectorStrings(t, loc)
				var rve *RequestValidationError
				if !errors.As(err, &rve) {
					t.Fatalf("err = %v (%T), want *RequestValidationError", err, err)
				}
				if len(rve.Errors) != 1 {
					t.Fatalf("%d error entries %+v, want exactly one", len(rve.Errors), rve.Errors)
				}
				if got := rve.Errors[0].Loc; !slices.Equal(got, want) {
					t.Errorf("loc = %q, want %q", got, want)
				}
				if n := mem.count(); n != 0 {
					t.Errorf("%d request(s) sent, want none", n)
				}
				if lines := rec.of(logOrders, slog.LevelInfo); len(lines) != 0 {
					t.Errorf("outcome lines %q, want none", lines)
				}
				assertNoValueInError(t, err, argumentValues(params)...)
				return
			}
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if id != "26111800000001" {
				t.Errorf("alert id = %q", id)
			}
			sent := mem.sent()
			if len(sent) != 1 {
				t.Fatalf("%d request(s) sent, want 1", len(sent))
			}
			if got := sent[0].URL[strings.LastIndex(sent[0].URL, "/")+1:]; got != endpoint {
				t.Errorf("endpoint = %q, want %q", got, endpoint)
			}
			payload, _ := expected.Get("payload")
			want, err := encodePayload(vectorValue(t, payload))
			if err != nil {
				t.Fatalf("encode the expected payload: %v", err)
			}
			if got := string(sent[0].Body); got != string(want) {
				t.Errorf("body\n got %s\nwant %s", got, want)
			}
		})
	}
}
