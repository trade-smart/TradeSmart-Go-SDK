package tradesmart

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// fixtureTree reads specifications/test-fixtures/<name> with the SDK's JSON reader.
func fixtureTree(t *testing.T, name string) any {
	t.Helper()
	data, err := os.ReadFile(specPath(t, "test-fixtures/"+name))
	if err != nil {
		t.Fatal(err)
	}
	tree, err := parseJSON(data)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return tree
}

// firstOrderRow returns the first row of order_book_success.json.
func firstOrderRow(t *testing.T) *RawObject {
	t.Helper()
	rows, ok := fixtureTree(t, "order_book_success.json").([]any)
	if !ok || len(rows) == 0 {
		t.Fatal("order_book_success.json is not a non-empty array")
	}
	row, ok := rows[0].(*RawObject)
	if !ok {
		t.Fatal("the first order row is not an object")
	}
	return row
}

// lenientRecorder is a parse context that records the lenient-field and unknown-shape reports.
type lenientRecorder struct {
	pc      *parseContext
	lenient []string
	shapes  []string
}

func newLenientRecorder() *lenientRecorder {
	r := &lenientRecorder{}
	r.pc = newParseContext()
	r.pc.onLenientFields = func(subject string, keys []string) {
		r.lenient = append(r.lenient, subject+":"+strings.Join(keys, ","))
	}
	r.pc.onUnknownShape = func(shape string) { r.shapes = append(r.shapes, shape) }
	return r
}

func TestModelsOrderFromTheFixture(t *testing.T) {
	row := firstOrderRow(t)
	row.set("norenordno", json.Number("260620000042419876543210"))
	row.set("zz_unknown", "kept")
	row.set("zz_null", nil)
	rec := newLenientRecorder()
	o, err := parseOrder(row, rec.pc)
	if err != nil {
		t.Fatalf("parseOrder: %v", err)
	}
	if o.OrderID == nil || *o.OrderID != "260620000042419876543210" {
		t.Fatalf("OrderID = %v", o.OrderID)
	}
	// The field types are checked at compile time.
	price := func(p *decimal.Decimal) *decimal.Decimal { return p }(o.Price)
	if price == nil || price.String() != "1584" || price.Exponent() != -2 {
		t.Fatalf("Price = %v", price)
	}
	qty := func(q *int64) *int64 { return q }(o.Quantity)
	if qty == nil || *qty != 1 {
		t.Fatalf("Quantity = %v", qty)
	}
	if o.Status == nil || *o.Status != OrderStatusRejected || o.Product == nil || *o.Product != ProductBO {
		t.Fatalf("Status = %v, Product = %v", o.Status, o.Product)
	}
	if o.TransactionType == nil || *o.TransactionType != TransactionTypeBuy || o.OrderType == nil || *o.OrderType != OrderTypeSL {
		t.Fatalf("TransactionType = %v, OrderType = %v", o.TransactionType, o.OrderType)
	}
	if o.Ordenttm == nil || !o.Ordenttm.Equal(time.Unix(1781952170, 0)) || o.Ordenttm.Location() != time.UTC {
		t.Fatalf("Ordenttm = %v", o.Ordenttm)
	}
	if o.Norentm == nil || o.Norentm.Location() != IST {
		t.Fatalf("Norentm = %v", o.Norentm)
	}
	if o.C == nil || *o.C != "C" {
		t.Fatalf("C = %v", o.C)
	}
	if v, ok := o.Extra.Get("zz_unknown"); !ok || v != "kept" {
		t.Fatalf("Extra zz_unknown = %#v, %v", v, ok)
	}
	if got := o.Extra.Keys(); !slices.Equal(got, []string{"zz_unknown", "zz_null"}) {
		t.Fatalf("Extra keys = %q", got)
	}
	if got, want := o.Raw.Keys(), row.Keys(); !slices.Equal(got, want) {
		t.Fatalf("Raw keys = %q, want %q", got, want)
	}
	if v, ok := o.Raw.Get("zz_null"); !ok || v != nil {
		t.Fatalf("Raw zz_null = %#v, %v", v, ok)
	}
	if v, _ := o.Raw.Get("prc"); v != "1584.00" {
		t.Fatalf("Raw prc = %#v", v)
	}
	if o.ExchangeOrderID != nil {
		t.Fatalf("absent ExchangeOrderID = %v", *o.ExchangeOrderID)
	}
	if len(rec.lenient) != 0 || len(rec.shapes) != 0 {
		t.Fatalf("unexpected reports %q %q", rec.lenient, rec.shapes)
	}
}

func TestModelsLenientFieldBecomesNilAndIsReportedOnce(t *testing.T) {
	row := firstOrderRow(t)
	row.set("prc", "abc")
	row.set("qty", "1.5")
	rec := newLenientRecorder()
	o, err := parseOrder(row, rec.pc)
	if err != nil {
		t.Fatalf("parseOrder: %v", err)
	}
	if o.Price != nil || o.Quantity != nil {
		t.Fatalf("Price = %v, Quantity = %v", o.Price, o.Quantity)
	}
	if v, _ := o.Raw.Get("prc"); v != "abc" {
		t.Fatalf("Raw keeps the original value: %#v", v)
	}
	if !slices.Equal(rec.lenient, []string{"Order:prc,qty"}) {
		t.Fatalf("lenient reports = %q", rec.lenient)
	}
	rec.pc.endpoint = "OrderBook"
	if _, err := parseOrder(row, rec.pc); err != nil {
		t.Fatal(err)
	}
	if rec.lenient[len(rec.lenient)-1] != "OrderBook:prc,qty" {
		t.Fatalf("the report names the endpoint: %q", rec.lenient)
	}
}

func TestModelsProtectedKeyFailsTheRecord(t *testing.T) {
	for _, key := range []string{"norenordno", "status"} {
		row := firstOrderRow(t)
		row.set(key, true)
		row.set("prc", "abc")
		rec := newLenientRecorder()
		o, err := parseOrder(row, rec.pc)
		var pe *modelParseError
		if o != nil || !errors.As(err, &pe) {
			t.Fatalf("%s: got %v, %v", key, o, err)
		}
		if !pe.protected || !slices.Equal(pe.fields, []string{key}) { // the lenient prc is not a record failure
			t.Fatalf("%s: error = %+v", key, pe)
		}
		if strings.Contains(err.Error(), "true") || strings.Contains(err.Error(), "abc") {
			t.Fatalf("the error holds a value: %v", err)
		}
		if len(rec.lenient) != 0 {
			t.Fatalf("a failed record reports no lenient field: %q", rec.lenient)
		}
	}
}

func TestModelsStrictModelFailsOnABadField(t *testing.T) {
	quote := newRawObject()
	quote.set("stat", "Ok")
	quote.set("lp", "not a price")
	q, err := parseQuote(quote, newParseContext())
	var pe *modelParseError
	if q != nil || !errors.As(err, &pe) || pe.protected || !slices.Equal(pe.fields, []string{"lp"}) {
		t.Fatalf("got %v, %v", q, err)
	}
	if !strings.Contains(err.Error(), "lp") || strings.Contains(err.Error(), "not a price") {
		t.Fatalf("error text = %q", err.Error())
	}
}

func TestModelsNotAnObjectFails(t *testing.T) {
	var nilObject *RawObject
	if _, err := parseOrder(nilObject, newParseContext()); err == nil {
		t.Fatal("a nil object parsed")
	}
	if _, err := decodeOrder([]any{}, newParseContext(), false); err == nil {
		t.Fatal("an array parsed as an object")
	}
}

func TestModelsNestedListAndNestedRaw(t *testing.T) {
	holdings, ok := fixtureTree(t, "holdings_success.json").([]any)
	if !ok || len(holdings) == 0 {
		t.Fatal("holdings_success.json is not a non-empty array")
	}
	row := holdings[0].(*RawObject)
	h, err := parseHolding(row, newParseContext())
	if err != nil {
		t.Fatalf("parseHolding: %v", err)
	}
	if len(h.Instruments) == 0 || h.Instruments[0].Raw.Len() == 0 {
		t.Fatalf("Instruments = %+v", h.Instruments)
	}

	// A bad nested item fails the item as a whole; the lenient owner nulls the field (empty list).
	bad := newRawObject()
	for _, key := range row.Keys() {
		v, _ := row.Get(key)
		bad.set(key, v)
	}
	item := newRawObject()
	item.set("tsym", "X")
	item.set("ls", "1.5")
	bad.set("exch_tsym", []any{item})
	rec := newLenientRecorder()
	h, err = parseHolding(bad, rec.pc)
	if err != nil {
		t.Fatalf("parseHolding: %v", err)
	}
	if h.Instruments == nil || len(h.Instruments) != 0 {
		t.Fatalf("Instruments = %#v", h.Instruments)
	}
	if !slices.Equal(rec.lenient, []string{"Holding:exch_tsym"}) {
		t.Fatalf("lenient = %q", rec.lenient)
	}

	// In a strict owner the nested failure names the path.
	user := newRawObject()
	product := newRawObject()
	product.set("prd", "C")
	product.set("exch", "NSE")
	user.set("prarr", []any{product})
	_, err = parseUserDetails(user, newParseContext())
	var pe *modelParseError
	if !errors.As(err, &pe) || !slices.Equal(pe.fields, []string{"prarr.0.exch"}) {
		t.Fatalf("got %v", err)
	}
}

func TestModelsListsAreNeverNil(t *testing.T) {
	u, err := parseUserDetails(newRawObject(), newParseContext())
	if err != nil {
		t.Fatal(err)
	}
	if u.Exarr == nil || u.Prarr == nil || u.AccessType == nil || u.Raw == nil || u.Extra == nil {
		t.Fatalf("nil list or object: %+v", u)
	}
}

func TestModelsRawIsRedacted(t *testing.T) {
	row := newRawObject()
	inner := newRawObject()
	inner.set("Access_Token", "secret-1")
	inner.set("ok", "v")
	row.set("checksum", "secret-2")
	row.set("nested", inner)
	row.set("list", []any{inner})
	u, err := parseUserDetails(row, newParseContext())
	if err != nil {
		t.Fatal(err)
	}
	text := u.Raw.String()
	if strings.Contains(text, "secret-") {
		t.Fatalf("Raw is not redacted: %s", text)
	}
	if want := `{"checksum":"***","nested":{"Access_Token":"***","ok":"v"},"list":[{"Access_Token":"***","ok":"v"}]}`; text != want {
		t.Fatalf("Raw = %s", text)
	}
	if v, _ := inner.Get("Access_Token"); v != "secret-1" {
		t.Fatal("redaction changed the wire object")
	}
}

func TestModelsUnknownISTShapeIsReported(t *testing.T) {
	user := newRawObject()
	user.set("request_time", "2026/12/03 10:00")
	rec := newLenientRecorder()
	u, err := parseUserDetails(user, rec.pc)
	if err != nil || u.RequestTime != nil {
		t.Fatalf("got %v, %v", u, err)
	}
	if !slices.Equal(rec.shapes, []string{"9999/99/99 99:99"}) {
		t.Fatalf("shapes = %q", rec.shapes)
	}
	// The same shape again is not reported twice by one parse context.
	if _, err := parseUserDetails(user, rec.pc); err != nil {
		t.Fatal(err)
	}
	if len(rec.shapes) != 1 {
		t.Fatalf("shapes = %q", rec.shapes)
	}
}

func TestModelsFieldAliasIsRead(t *testing.T) {
	info := newRawObject()
	info.set("symnam", "INFY")
	s, err := parseSecurityInfo(info, newParseContext())
	if err != nil {
		t.Fatal(err)
	}
	if s.Symname == nil || *s.Symname != "INFY" || s.Extra.Len() != 0 {
		t.Fatalf("Symname = %v, Extra = %v", s.Symname, s.Extra)
	}
}

func TestModelsEnumFieldKeepsAnUnknownValue(t *testing.T) {
	row := firstOrderRow(t)
	row.set("prd", "ZZ")
	row.set("trantype", "  ")
	o, err := parseOrder(row, newParseContext())
	if err != nil {
		t.Fatal(err)
	}
	if o.Product == nil || *o.Product != "ZZ" || o.Product.IsKnown() || o.TransactionType != nil {
		t.Fatalf("Product = %v, TransactionType = %v", o.Product, o.TransactionType)
	}
}

func TestModelsListOfObjectsKeepsTheObjects(t *testing.T) {
	child := newRawObject()
	child.set("norenordno", json.Number("12"))
	row := newRawObject()
	row.set("t", "pm")
	row.set("child_orders", []any{child})
	msg, err := parseStreamMessage(row, newParseContext())
	if err != nil {
		t.Fatal(err)
	}
	u, ok := msg.(*PositionUpdate)
	if !ok || len(u.ChildOrders) != 1 {
		t.Fatalf("got %#v", msg)
	}
	if v, _ := u.ChildOrders[0].Get("norenordno"); v != json.Number("12") {
		t.Fatalf("child = %v", u.ChildOrders[0])
	}
}

var wantStreamTypes = map[string]string{
	"ak": "*tradesmart.ConnectAck", "tk": "*tradesmart.TouchlineAck", "tf": "*tradesmart.TouchlineFeed",
	"dk": "*tradesmart.DepthAck", "df": "*tradesmart.DepthFeed", "om": "*tradesmart.OrderUpdate",
	"pk": "*tradesmart.PositionAck", "pm": "*tradesmart.PositionUpdate", "uk": "*tradesmart.UnsubscribeAck",
	"udk": "*tradesmart.UnsubscribeAck", "uok": "*tradesmart.UnsubscribeAck", "upk": "*tradesmart.UnsubscribeAck",
	"hk": "*tradesmart.HeartbeatAck",
}

func TestModelsEveryFixtureStreamMessageParsesToItsType(t *testing.T) {
	root, ok := fixtureTree(t, "ws_messages.json").(*RawObject)
	if !ok {
		t.Fatal("ws_messages.json is not an object")
	}
	for _, name := range root.Keys() {
		v, _ := root.Get(name)
		wire, ok := v.(*RawObject)
		if !ok {
			t.Fatalf("%s is not an object", name)
		}
		tv, _ := wire.Get("t")
		msg, err := parseStreamMessage(wire, newParseContext())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, want := fmt.Sprintf("%T", msg), wantStreamTypes[tv.(string)]; got != want {
			t.Errorf("%s: type %s, want %s", name, got, want)
		}
		if msg.MessageType() != tv {
			t.Errorf("%s: MessageType() = %q", name, msg.MessageType())
		}
	}
}

func TestModelsStreamMessageUnknownAndFailing(t *testing.T) {
	wire := newRawObject()
	wire.set("t", "zz")
	wire.set("a", "1")
	msg, err := parseStreamMessage(wire, newParseContext())
	u, ok := msg.(*UnknownMessage)
	if err != nil || !ok || u.T != "zz" || u.MessageType() != "zz" || !slices.Equal(u.Extra.Keys(), []string{"a"}) {
		t.Fatalf("got %#v, %v", msg, err)
	}

	noType := newRawObject()
	noType.set("t", json.Number("5"))
	msg, err = parseStreamMessage(noType, newParseContext())
	if u, ok := msg.(*UnknownMessage); err != nil || !ok || u.T != "" {
		t.Fatalf("got %#v, %v", msg, err)
	}

	bad := newRawObject()
	bad.set("t", "tk")
	bad.set("lp", "x")
	msg, err = parseStreamMessage(bad, newParseContext())
	var pe *modelParseError
	if u, ok := msg.(*UnknownMessage); !ok || u.T != "tk" || !errors.As(err, &pe) {
		t.Fatalf("got %#v, %v", msg, err)
	}
}

func TestModelsTreeGuardRefusesUnknownTypes(t *testing.T) {
	row := newRawObject()
	row.set("stat", 1.5) // a float64 is never produced by parseJSON
	if _, err := parseUserDetails(row, newParseContext()); err == nil {
		t.Fatal("an unknown value type was accepted into Raw")
	}
	extra := newRawObject()
	extra.set("zz", struct{}{})
	if _, err := parseUserDetails(extra, newParseContext()); err == nil {
		t.Fatal("an unknown value type was accepted into Extra")
	}
}

func TestModelsRecordTypes(t *testing.T) {
	price := 1.5
	g := greeks.Greeks{Price: &price, Status: "ok", YearsToExpiry: 0.1}
	og := greeks.OptionGreeks{Expiry: time.Now(), SameExpiryFuture: nil}
	row := analytics.ChainRow{Strike: decimal.New(100, 0), OptionType: "CE", Bid: nil}
	snap := analytics.OptionChainSnapshot{Rows: []analytics.ChainRow{row}, Missing: []string{}}
	mp := analytics.MaxPain{Strike: decimal.New(100, 0), Payouts: []analytics.Payout{{Strike: decimal.New(100, 0), Amount: decimal.New(5, 0)}}}
	br := analytics.BuildupReading{State: analytics.BuildupLongBuildup, Basis: "oi"}
	sliced := SlicedOrderResult{RequestedQuantity: 10, SliceQuantities: []int64{5, 5}, OrderIDs: []string{"1"}, Complete: false, Error: nil}
	side := OcoSide{Leg: OcoLegRow{}, TriggerValue: decimal.New(1, 0)}
	if g.Status != "ok" || og.SameExpiryFuture != nil || len(snap.Rows) != 1 || len(mp.Payouts) != 1 || br.State != "long_buildup" || sliced.RequestedQuantity != 10 || side.TriggerValue.IsZero() {
		t.Fatal("record fields")
	}
	if string(StreamStateConnected) != "CONNECTED" || string(analytics.BuildupShortCovering) != "short_covering" {
		t.Fatal("value enums")
	}
}

// fixtureRows returns the records of a success fixture: the items of an array (a JSON string item is
// decoded first, as DailyHistory's rows are), the items of a "values" list, or the object itself.
func fixtureRows(t *testing.T, name string) []*RawObject {
	t.Helper()
	var items []any
	switch tree := fixtureTree(t, name).(type) {
	case []any:
		items = tree
	case *RawObject:
		items = []any{tree}
		if values, ok := tree.Get("values"); ok {
			items, _ = values.([]any)
		}
	}
	rows := make([]*RawObject, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			decoded, err := parseJSON([]byte(text))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			item = decoded
		}
		row, ok := item.(*RawObject)
		if !ok {
			t.Fatalf("%s: a row is not an object", name)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		t.Fatalf("%s: no rows", name)
	}
	return rows
}

// TestModelsEverySuccessFixtureParses parses every record of the REST success fixtures with its model:
// no failure, no lenient field, no unknown timestamp shape.
func TestModelsEverySuccessFixtureParses(t *testing.T) {
	parsers := map[string]func(*RawObject, *parseContext) error{
		"user_details_success.json":  func(w *RawObject, pc *parseContext) error { _, err := parseUserDetails(w, pc); return err },
		"holdings_success.json":      func(w *RawObject, pc *parseContext) error { _, err := parseHolding(w, pc); return err },
		"limits_success.json":        func(w *RawObject, pc *parseContext) error { _, err := parseLimits(w, pc); return err },
		"position_book_success.json": func(w *RawObject, pc *parseContext) error { _, err := parsePosition(w, pc); return err },
		"order_book_success.json":    func(w *RawObject, pc *parseContext) error { _, err := parseOrder(w, pc); return err },
		"single_ord_hist_success.json": func(w *RawObject, pc *parseContext) error {
			_, err := parseOrderHistoryEntry(w, pc)
			return err
		},
		"trade_book_success.json":     func(w *RawObject, pc *parseContext) error { _, err := parseTrade(w, pc); return err },
		"order_margin_success.json":   func(w *RawObject, pc *parseContext) error { _, err := parseOrderMargin(w, pc); return err },
		"place_order_success.json":    func(w *RawObject, pc *parseContext) error { _, err := parseOrderAck(w, pc); return err },
		"cancel_order_success.json":   func(w *RawObject, pc *parseContext) error { _, err := parseOrderAck(w, pc); return err },
		"pending_gtts_success.json":   func(w *RawObject, pc *parseContext) error { _, err := parseGtt(w, pc); return err },
		"triggered_gtts_success.json": func(w *RawObject, pc *parseContext) error { _, err := parseTriggeredGtt(w, pc); return err },
		"search_scrip_success.json":   func(w *RawObject, pc *parseContext) error { _, err := parseScripMatch(w, pc); return err },
		"get_quotes_success.json":     func(w *RawObject, pc *parseContext) error { _, err := parseQuote(w, pc); return err },
		"security_info_success.json":  func(w *RawObject, pc *parseContext) error { _, err := parseSecurityInfo(w, pc); return err },
		"option_chain_success.json":   func(w *RawObject, pc *parseContext) error { _, err := parseOptionContract(w, pc); return err },
		"tpseries_success.json":       func(w *RawObject, pc *parseContext) error { _, err := parseCandle(w, pc); return err },
		"eod_chart_success.json":      func(w *RawObject, pc *parseContext) error { _, err := parseDailyCandle(w, pc); return err },
	}
	for name, parse := range parsers {
		for i, row := range fixtureRows(t, name) {
			rec := newLenientRecorder()
			if err := parse(row, rec.pc); err != nil {
				t.Errorf("%s row %d: %v", name, i, err)
			}
			if len(rec.lenient) != 0 || len(rec.shapes) != 0 {
				t.Errorf("%s row %d: lenient %q, shapes %q", name, i, rec.lenient, rec.shapes)
			}
		}
	}
}

// TestModelsGttLegsAndTriggers parses the nested OCO legs of a GTT row.
func TestModelsGttLegsAndTriggers(t *testing.T) {
	leg := newRawObject()
	leg.set("trantype", "S")
	leg.set("prc", "110.50")
	trigger := newRawObject()
	trigger.set("d", "110.00")
	row := newRawObject()
	row.set("al_id", json.Number("26111800000001"))
	row.set("ai_t", "LMT_BOS_O")
	row.set("place_order_params", leg)
	row.set("oivariable", []any{trigger})
	g, err := parseGtt(row, newParseContext())
	if err != nil {
		t.Fatal(err)
	}
	if g.AlertID == nil || *g.AlertID != "26111800000001" || g.AlertType == nil || *g.AlertType != GttAlertTypeOCOBuy {
		t.Fatalf("AlertID = %v, AlertType = %v", g.AlertID, g.AlertType)
	}
	if g.OcoFirst == nil || g.OcoFirst.Raw.Len() != 2 || len(g.OcoTriggers) != 1 {
		t.Fatalf("legs = %+v, triggers = %+v", g.OcoFirst, g.OcoTriggers)
	}
	// A bad leg fails the leg as a whole: the lenient row nulls it and reports the field.
	bad := newRawObject()
	bad.set("prc", "x")
	row.set("place_order_params", bad)
	rec := newLenientRecorder()
	if g, err = parseGtt(row, rec.pc); err != nil || g.OcoFirst != nil || !slices.Equal(rec.lenient, []string{"Gtt:place_order_params"}) {
		t.Fatalf("got %+v, %v, %q", g, err, rec.lenient)
	}
	// A protected al_id that fails fails the row.
	row.set("al_id", false)
	if _, err := parseGtt(row, newParseContext()); err == nil {
		t.Fatal("a bad al_id parsed")
	}
}

// TestModelsInitialismsAreUpperCase checks Go's initialism naming in generated field names: ui_dev_code is
// UIDevCode, as order_id is OrderID.
func TestModelsInitialismsAreUpperCase(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[Order](), reflect.TypeFor[OrderHistoryEntry]()} {
		if _, ok := typ.FieldByName("UIDevCode"); !ok {
			t.Errorf("%s has no field UIDevCode", typ.Name())
		}
		if _, ok := typ.FieldByName("UiDevCode"); ok {
			t.Errorf("%s still has the field UiDevCode", typ.Name())
		}
	}
}
