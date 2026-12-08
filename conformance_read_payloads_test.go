package tradesmart

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// readVectorCall runs one read_payloads.json call on c with the case's arguments.
type readVectorCall struct {
	// reply is a success answer of the endpoint, so the call itself succeeds.
	reply string
	run   func(t *testing.T, c *TradeSmart, args *RawObject) error
}

// vectorTime maps a vector time argument to a TimeInput: {"datetime": ...} and {"date": ...} through
// TimeText (an offset-less date-time is refused there), an integer to Epoch, text through TimeText (refused:
// a time is never read from bare digits).
func vectorTime(t *testing.T, v any) TimeInput {
	t.Helper()
	switch v := v.(type) {
	case *RawObject:
		if text, ok := v.Get("datetime"); ok {
			return TimeText(text.(string))
		}
		if text, ok := v.Get("date"); ok {
			return TimeText(text.(string))
		}
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			t.Fatalf("time argument %s is not an integer (should be a pinned skip)", v)
		}
		return Epoch(n)
	case string:
		return TimeText(v)
	}
	t.Fatalf("unexpected time argument %T", v)
	return TimeInput{}
}

// vectorOptionalTime is vectorTime, or the zero TimeInput when the argument is absent.
func vectorOptionalTime(t *testing.T, args *RawObject, key string) TimeInput {
	t.Helper()
	v, ok := args.Get(key)
	if !ok {
		return TimeInput{}
	}
	return vectorTime(t, v)
}

func readVectorCalls() map[string]readVectorCall {
	const okObject, okList, okValues = `{"stat":"Ok"}`, `[]`, `{"stat":"Ok","values":[]}`
	ctx := context.Background()
	return map[string]readVectorCall{
		"profile": {okObject, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.Profile(ctx)
			return err
		}},
		"margins": {okObject, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.Margins(ctx)
			return err
		}},
		"positions": {okList, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.Positions(ctx)
			return err
		}},
		"holdings": {okList, func(_ *testing.T, c *TradeSmart, args *RawObject) error {
			var opts *HoldingsOptions
			if product, ok := args.Get("product"); ok {
				opts = &HoldingsOptions{Product: Product(product.(string))}
			}
			_, err := c.Holdings(ctx, opts)
			return err
		}},
		"orders": {okList, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.Orders(ctx)
			return err
		}},
		"order_history": {okList, func(t *testing.T, c *TradeSmart, args *RawObject) error {
			_, err := c.OrderHistory(ctx, vectorString(t, args, "order_id"))
			return err
		}},
		"trades": {okList, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.Trades(ctx)
			return err
		}},
		"search_instruments": {okValues, func(t *testing.T, c *TradeSmart, args *RawObject) error {
			_, err := c.SearchInstruments(ctx, vectorString(t, args, "text"))
			return err
		}},
		"quote": {okObject, func(t *testing.T, c *TradeSmart, args *RawObject) error {
			_, err := c.Quote(ctx, Exchange(vectorString(t, args, "exchange")), vectorString(t, args, "token"))
			return err
		}},
		"security_info": {okObject, func(t *testing.T, c *TradeSmart, args *RawObject) error {
			_, err := c.SecurityInfo(ctx, Exchange(vectorString(t, args, "exchange")), vectorString(t, args, "token"))
			return err
		}},
		"option_chain": {okValues, func(t *testing.T, c *TradeSmart, args *RawObject) error {
			_, err := c.OptionChain(ctx, Exchange(vectorString(t, args, "exchange")), vectorString(t, args, "tradingsymbol"),
				PriceText(vectorString(t, args, "strike_price")), vectorInt(t, args, "count"))
			return err
		}},
		"historical_data": {okList, func(t *testing.T, c *TradeSmart, args *RawObject) error {
			opts := &HistoricalDataOptions{
				From: vectorOptionalTime(t, args, "from_date"),
				To:   vectorOptionalTime(t, args, "to_date"),
			}
			if interval, ok := args.Get("interval"); ok {
				opts.Interval = interval.(json.Number).String()
			}
			_, err := c.HistoricalData(ctx, Exchange(vectorString(t, args, "exchange")), vectorString(t, args, "token"), opts)
			return err
		}},
		"daily_history": {okList, func(t *testing.T, c *TradeSmart, args *RawObject) error {
			from, _ := args.Get("from_date")
			to, _ := args.Get("to_date")
			_, err := c.DailyHistory(ctx, Exchange(vectorString(t, args, "exchange")), vectorString(t, args, "tradingsymbol"),
				vectorTime(t, from), vectorTime(t, to))
			return err
		}},
		"pending_gtts": {okList, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.PendingGtts(ctx)
			return err
		}},
		"triggered_gtts": {okList, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.TriggeredGtts(ctx)
			return err
		}},
		"gtt_alert_types": {okObject, func(_ *testing.T, c *TradeSmart, _ *RawObject) error {
			_, err := c.GttAlertTypes(ctx)
			return err
		}},
	}
}

// TestConformanceReadPayloads runs every read_payloads.json case through the typed read method: the
// endpoint and the exact body bytes sent, or the validation error with its fields and nothing sent.
func TestConformanceReadPayloads(t *testing.T) {
	vectors := loadVectors(t, "read_payloads.json")
	calls := readVectorCalls()
	for _, tc := range vectors.Cases {
		runVector(t, "read_payloads.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			callName := vectorString(t, input, "call")
			rawArgs, _ := input.Get("arguments")
			args := rawArgs.(*RawObject)
			vc, ok := calls[callName]
			if !ok {
				t.Fatalf("no Go call for %q", callName)
			}
			c, mem, _ := memClient(t, nil, okReply(vc.reply))
			err := vc.run(t, c, args)

			if wantErr, isErr := expected.Get("error"); isErr {
				if wantErr != "RequestValidationError" {
					t.Fatalf("unexpected error kind %v in the vector", wantErr)
				}
				var rve *RequestValidationError
				if !errors.As(err, &rve) {
					t.Fatalf("err = %v, want *RequestValidationError", err)
				}
				rawFields, _ := expected.Get("fields")
				var want []string
				for _, f := range rawFields.([]any) {
					want = append(want, f.(string))
				}
				var got []string
				for _, fe := range rve.Errors {
					got = append(got, strings.Join(fe.Loc, "."))
				}
				if !slices.Equal(got, want) {
					t.Errorf("fields = %q, want %q", got, want)
				}
				if n := mem.count(); n != 0 {
					t.Errorf("%d request(s) sent, want none", n)
				}
				return
			}
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			sent := mem.sent()
			if len(sent) != 1 {
				t.Fatalf("%d request(s) sent, want 1", len(sent))
			}
			wantEndpoint := vectorString(t, expected, "endpoint")
			if got := sent[0].URL[strings.LastIndex(sent[0].URL, "/")+1:]; got != wantEndpoint {
				t.Errorf("endpoint = %q, want %q", got, wantEndpoint)
			}
			if got, want := string(sent[0].Body), vectorString(t, expected, "body"); got != want {
				t.Errorf("body\n got %s\nwant %s", got, want)
			}
		})
	}
}
