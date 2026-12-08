package tradesmarttest

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// The broker's state: what the test sets and what the strategy sends, behind one lock. No I/O.

// OfflineOrder is an order the strategy sent, as the broker's order book holds it (a snapshot: changing it
// changes nothing in the broker).
type OfflineOrder struct {
	// ID is the order id (norenordno).
	ID string
	// Exchange and Symbol are the exchange code and the trading symbol.
	Exchange, Symbol string
	// Side is "B" or "S".
	Side string
	// Quantity is the order quantity.
	Quantity int64
	// Price is the limit price (nil for a market order); TriggerPrice the trigger price (nil when none).
	Price, TriggerPrice *decimal.Decimal
	// OrderType and Product are wire codes ("LMT", "C").
	OrderType, Product string
	// Status is one of PENDING, OPEN, TRIGGER_PENDING, COMPLETE, CANCELED, REJECTED.
	Status string
	// FilledQuantity is the quantity filled so far; AveragePrice the average fill price (nil before a fill).
	FilledQuantity int64
	AveragePrice   *decimal.Decimal
	// RejectReason is the rejection reason ("" unless rejected).
	RejectReason string
	// Payload is the request as received (secrets masked).
	Payload map[string]any
	// History holds the SingleOrdHist rows, newest first.
	History []map[string]any
}

// OfflineRequest is one REST call the broker received: the endpoint and its decoded payload (secrets masked).
type OfflineRequest struct {
	// Endpoint is the API endpoint (PlaceOrder, ...).
	Endpoint string
	// Payload is the decoded jData object, every secret masked.
	Payload map[string]any
}

// Order states and the book's rules.
var (
	openStates     = []string{"PENDING", "OPEN", "TRIGGER_PENDING"}
	fillableStates = []string{"OPEN", "TRIGGER_PENDING"}
	placeModes     = []string{"open", "pending", "reject"}
	// exitableProducts are the products ExitSNOOrder applies to: cover and bracket orders (documented).
	exitableProducts = []string{"H", "B"}
	// gttRequired are the documented required fields of PlaceGTTOrder / ModifyGTTOrder besides uid.
	gttRequired = []string{"exch", "tsym", "ai_t", "d", "validity", "remarks", "trantype", "prctyp", "prd", "ret",
		"qty", "prc"}
	// ocoRequired and ocoLegRequired are the required fields of PlaceOCOOrder / ModifyOCOOrder and of each leg.
	ocoRequired    = []string{"exch", "tsym", "ai_t", "validity"}
	ocoLegRequired = []string{"trantype", "prctyp", "prd", "ret", "qty", "prc"}
	ocoAlertTypes  = []string{"LMT_BOS_O", "LMT_SOB_O"}
	ocoLegKeys     = []string{"place_order_params", "place_order_params_leg2"}
	// gttOrderFields are the order fields a triggered GTT places (its order also gets add_ord_id).
	gttOrderFields = []string{"exch", "tsym", "trantype", "prctyp", "prd", "ret", "qty", "prc", "trgprc", "dscqty",
		"remarks"}
)

// alert is a GTT or an OCO the broker holds.
type alert struct {
	id string
	// oco tells an OCO from a GTT; cancelled marks a cancelled OCO (listed as triggered, CANCELLED).
	oco, cancelled bool
	// at is when an OCO was placed, or when a GTT fired.
	at time.Time
	// fields are a GTT's fields (masked payload without uid and al_id), or an OCO's top-level fields.
	fields map[string]any
	// legs and triggers are an OCO's two legs and its x and y trigger values.
	legs     [2]map[string]any
	triggers [2]decimal.Decimal
}

// instrumentKey is an instrument's exchange and token.
type instrumentKey struct{ exchange, token string }

// state is everything the broker knows; the test drives it, the REST routes read and change it.
type state struct {
	mu sync.Mutex

	clientID             string
	defaultPlace         string
	defaultRejectMessage string

	orders      []*OfflineOrder
	requests    []OfflineRequest
	trades      []map[string]any
	positions   []map[string]any
	instruments map[instrumentKey]map[string]any
	instOrder   []instrumentKey
	quotes      map[instrumentKey]map[string]any
	candles     map[instrumentKey][]map[string]any
	funds       map[string]any
	holdings    []map[string]any
	user        map[string]any
	replies     map[string][]byte
	drills      map[string][]Drill

	day         string
	orderSeq    int
	fillSeq     int
	alertSeq    int
	filledValue map[string]decimal.Decimal
	pending     []*alert // GTTs and OCOs, in placement order
	triggered   []*alert // fired GTTs and cancelled OCOs

	// emit gets every stream event (om, pm, tf, df), with mu held, in the order the changes were made; it
	// must only queue the event. Set once, before the broker serves; nil sends nothing.
	emit func(event map[string]any)
}

// publish hands a stream event to emit (lock held).
func (s *state) publish(event map[string]any) {
	if s.emit != nil {
		s.emit(event)
	}
}

// tick updates the quote of an instrument with checked wire fields and publishes them as tf and df.
func (s *state) tick(exchange, token string, wire map[string]any) {
	key := instrumentKey{exchange, token}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quotes[key] == nil {
		s.quotes[key] = map[string]any{}
	}
	maps.Copy(s.quotes[key], wire)
	s.publish(quoteFeed("tf", exchange, token, wire, now))
	s.publish(quoteFeed("df", exchange, token, wire, now))
}

func newState(clientID string) *state {
	return &state{
		clientID: clientID, defaultPlace: "open", defaultRejectMessage: "RMS:Rejected by OfflineBroker",
		instruments: map[instrumentKey]map[string]any{}, quotes: map[instrumentKey]map[string]any{},
		candles: map[instrumentKey][]map[string]any{}, funds: map[string]any{}, user: map[string]any{},
		replies: map[string][]byte{}, drills: map[string][]Drill{}, filledValue: map[string]decimal.Decimal{},
		day: time.Now().In(ist).Format("060102"),
	}
}

// ---- requests and drills ----

// record keeps a REST call (secrets masked).
func (s *state) record(endpoint string, payload map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, OfflineRequest{Endpoint: endpoint, Payload: maskPayload(payload)})
}

// takeDrill removes and returns the next drill armed for endpoint.
func (s *state) takeDrill(endpoint string) (Drill, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	queue := s.drills[endpoint]
	if len(queue) == 0 {
		return Drill{}, false
	}
	s.drills[endpoint] = queue[1:]
	return queue[0], true
}

// ---- setup ----

// findInstrument is the instrument row with this trading symbol, or nil (lock held).
func (s *state) findInstrument(exchange, symbol string) map[string]any {
	for _, key := range s.instOrder {
		if row := s.instruments[key]; key.exchange == exchange && row["tsym"] == symbol {
			return row
		}
	}
	return nil
}

// ---- orders: strategy side ----
// Every change is computed and checked first and applied last, so a failure changes nothing.

// orderPrice is the limit price of an order of this type: none for a market order.
func orderPrice(orderType string, v any) (*decimal.Decimal, error) {
	if orderType == "MKT" || orderType == "SL-MKT" {
		return nil, nil
	}
	return number(v, "prc")
}

// workingStatus is the status of an accepted order: TRIGGER_PENDING for a stop order, else OPEN.
func workingStatus(orderType string) string {
	if strings.HasPrefix(orderType, "SL") {
		return "TRIGGER_PENDING"
	}
	return "OPEN"
}

// book places a new order as defaultPlace says (lock held); the caller answers it.
func (s *state) book(payload map[string]any, now time.Time) (*OfflineOrder, error) {
	if !slices.Contains(placeModes, s.defaultPlace) {
		return nil, invalid("default place must be open, pending or reject")
	}
	orderType := text(payload["prctyp"])
	for _, leg := range []string{"blprc", "bpprc", "trailprc"} {
		if _, err := number(payload[leg], leg); err != nil {
			return nil, err
		}
	}
	quantity, err := whole(payload["qty"], "qty")
	if err != nil {
		return nil, err
	}
	price, err := orderPrice(orderType, payload["prc"])
	if err != nil {
		return nil, err
	}
	trigger, err := number(payload["trgprc"], "trgprc")
	if err != nil {
		return nil, err
	}
	order := &OfflineOrder{
		ID: fmt.Sprintf("%s%08d", s.day, s.orderSeq+1), Exchange: text(payload["exch"]),
		Symbol: text(payload["tsym"]), Side: text(payload["trantype"]), Quantity: quantity, Price: price,
		TriggerPrice: trigger, OrderType: orderType, Product: text(payload["prd"]), Status: "PENDING",
		Payload: maskPayload(payload),
	}
	instrument := s.findInstrument(order.Exchange, order.Symbol)
	steps := []map[string]any{historyRow(order, s.clientID, instrument, now, "NewAck")}
	events := []map[string]any{orderUpdate(order, s.clientID, now, "NewAck", nil)}
	next := *order
	switch s.defaultPlace {
	case "open":
		next.Status = workingStatus(orderType)
		steps = append(steps, historyRow(&next, s.clientID, instrument, now, "New"))
		events = append(events, orderUpdate(&next, s.clientID, now, "New", nil))
	case "reject":
		next.Status, next.RejectReason = "REJECTED", s.defaultRejectMessage
		steps = append(steps, historyRow(&next, s.clientID, instrument, now, "Rejected"))
		events = append(events, orderUpdate(&next, s.clientID, now, "Rejected", nil))
	}
	s.orderSeq++
	slices.Reverse(steps)
	next.History = steps
	*order = next
	s.orders = append(s.orders, order)
	for _, event := range events {
		s.publish(event)
	}
	return order, nil
}

// place books a new order.
func (s *state) place(payload map[string]any) (*OfflineOrder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.book(payload, time.Now())
}

// modify applies a ModifyOrder: the order id, or a refusal; err is an unusable input.
func (s *state) modify(payload map[string]any) (accepted bool, result string, err error) {
	orderID := text(payload["norenordno"])
	s.mu.Lock()
	defer s.mu.Unlock()
	order := s.find(orderID)
	if order == nil {
		return false, "Order not found to Modify", nil
	}
	if !slices.Contains(openStates, order.Status) {
		return false, "order is not open to modify", nil
	}
	next := *order
	if v, ok := payload["prctyp"]; ok {
		next.OrderType = text(v)
	}
	if v, ok := payload["qty"]; ok {
		quantity, err := whole(v, "qty")
		if err != nil {
			return false, "", err
		}
		if quantity <= order.FilledQuantity {
			return false, "quantity must be more than the filled quantity " +
				strconv.FormatInt(order.FilledQuantity, 10), nil
		}
		next.Quantity = quantity
	}
	if _, ok := payload["prc"]; ok || next.OrderType == "MKT" || next.OrderType == "SL-MKT" {
		if next.Price, err = orderPrice(next.OrderType, payload["prc"]); err != nil {
			return false, "", err
		}
	}
	if v, ok := payload["trgprc"]; ok {
		if next.TriggerPrice, err = number(v, "trgprc"); err != nil {
			return false, "", err
		}
	} else if !strings.HasPrefix(next.OrderType, "SL") {
		next.TriggerPrice = nil
	}
	if next.OrderType != order.OrderType && order.Status != "PENDING" {
		next.Status = workingStatus(next.OrderType)
	}
	s.update(order, next, "Replaced")
	return true, orderID, nil
}

// closeRequest applies a CancelOrder or ExitSNOOrder (exit true): the order id, or a refusal.
func (s *state) closeRequest(orderID string, exit bool) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	order := s.find(orderID)
	action := "Cancel"
	if exit {
		action = "Exit"
	}
	if order == nil {
		return false, "Order not found to " + action
	}
	if exit && !slices.Contains(exitableProducts, order.Product) {
		return false, "order is not a cover or bracket order"
	}
	if !slices.Contains(openStates, order.Status) {
		return false, "order is not open to " + strings.ToLower(action)
	}
	next := *order
	next.Status = "CANCELED"
	s.update(order, next, "Canceled")
	return true, orderID
}

// ---- GTTs ----

// missing lists the keys of required that are absent or blank in m.
func missing(m map[string]any, required []string) []string {
	var out []string
	for _, key := range required {
		if strings.TrimSpace(text(m[key])) == "" {
			out = append(out, key)
		}
	}
	return out
}

// gttFields are a GTT's fields from a Place / Modify payload, or an error naming what is unusable.
func gttFields(payload map[string]any) (map[string]any, error) {
	if absent := missing(payload, gttRequired); len(absent) > 0 {
		return nil, invalid("%s required", strings.Join(absent, ", "))
	}
	for _, key := range []string{"d", "prc", "trgprc"} {
		if _, err := number(payload[key], key); err != nil {
			return nil, err
		}
	}
	if _, err := whole(payload["qty"], "qty"); err != nil {
		return nil, err
	}
	fields := maskPayload(payload)
	delete(fields, "uid")
	delete(fields, "al_id")
	return fields, nil
}

// newAlertID is the next alert id (lock held).
func (s *state) newAlertID() string {
	s.alertSeq++
	return fmt.Sprintf("%s%08d", s.day, s.alertSeq)
}

// placeGtt stores a PlaceGTTOrder as a pending GTT and returns its alert id.
func (s *state) placeGtt(payload map[string]any) (string, error) {
	fields, err := gttFields(payload)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := &alert{id: s.newAlertID(), fields: fields}
	s.pending = append(s.pending, a)
	return a.id, nil
}

// modifyGtt applies a ModifyGTTOrder: the alert id, or a refusal.
func (s *state) modifyGtt(payload map[string]any) (bool, string, error) {
	alertID := text(payload["al_id"])
	fields, err := gttFields(payload)
	if err != nil {
		return false, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.pendingAlert(alertID)
	if a == nil || a.oco {
		return false, "GTT not found to Modify", nil
	}
	if text(fields["ai_t"]) != text(a.fields["ai_t"]) { // documented: the alert type cannot be modified
		return false, "ai_t cannot be modified", nil
	}
	a.fields = fields
	return true, alertID, nil
}

// cancelGtt applies a CancelGTTOrder: the alert id, or a refusal.
func (s *state) cancelGtt(alertID string) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.pendingAlert(alertID)
	if a == nil || a.oco {
		return false, "GTT not found to Cancel"
	}
	s.removePending(a)
	return true, alertID
}

// triggerGtt fires a pending GTT: its order is placed as a new order would be (add_ord_id = the alert id)
// and the GTT is listed as triggered; it returns the new order id.
func (s *state) triggerGtt(alertID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.pendingAlert(alertID)
	if a == nil {
		return "", invalid("no pending GTT with alert id %q", alertID)
	}
	if a.oco {
		return "", invalid("OCO alerts are never triggered by the offline broker: no fired OCO has been observed yet")
	}
	payload := map[string]any{}
	for _, key := range gttOrderFields {
		if v, ok := a.fields[key]; ok {
			payload[key] = v
		}
	}
	payload["uid"], payload["actid"], payload["add_ord_id"] = s.clientID, s.clientID, alertID
	now := time.Now()
	order, err := s.book(payload, now) // checks first: a failure changes nothing
	if err != nil {
		return "", err
	}
	s.removePending(a)
	a.at = now
	s.triggered = append(s.triggered, a)
	return order.ID, nil
}

// ---- OCOs (kept with the GTTs, flagged) ----

// ocoAlert is an OCO from a Place / Modify payload (no id yet), or an error naming what is unusable.
func ocoAlert(payload map[string]any) (*alert, error) {
	if absent := missing(payload, ocoRequired); len(absent) > 0 {
		return nil, invalid("%s required", strings.Join(absent, ", "))
	}
	if !slices.Contains(ocoAlertTypes, text(payload["ai_t"])) {
		return nil, invalid("ai_t must be one of %s", strings.Join(ocoAlertTypes, ", "))
	}
	a := &alert{oco: true, fields: map[string]any{}}
	for _, key := range ocoRequired {
		a.fields[key] = payload[key]
	}
	const wantTriggers = "oivariable required: one trigger each for x and y"
	triggers, _ := payload["oivariable"].([]any)
	if len(triggers) != 2 {
		return nil, invalid(wantTriggers)
	}
	seen := map[string]bool{}
	for _, item := range triggers {
		trigger, _ := item.(map[string]any)
		name := text(trigger["var_name"])
		value, err := number(trigger["d"], "d")
		if (name != "x" && name != "y") || seen[name] || err != nil || value == nil {
			return nil, invalid(wantTriggers)
		}
		seen[name] = true
		if name == "x" {
			a.triggers[0] = *value
		} else {
			a.triggers[1] = *value
		}
	}
	for i, key := range ocoLegKeys {
		leg, ok := payload[key].(map[string]any)
		if !ok {
			return nil, invalid("%s required", key)
		}
		if absent := missing(leg, ocoLegRequired); len(absent) > 0 {
			return nil, invalid("%s: %s required", key, strings.Join(absent, ", "))
		}
		for _, field := range []string{"prc", "trgprc"} {
			if _, err := number(leg[field], field); err != nil {
				return nil, err
			}
		}
		if _, err := whole(leg["qty"], "qty"); err != nil {
			return nil, err
		}
		kept := map[string]any{}
		for _, field := range append(slices.Clone(ocoLegRequired), "trgprc", "remarks") {
			if v, ok := leg[field]; ok {
				kept[field] = v
			}
		}
		a.legs[i] = kept
	}
	return a, nil
}

// placeOco stores a PlaceOCOOrder as a pending OCO and returns its alert id.
func (s *state) placeOco(payload map[string]any) (string, error) {
	a, err := ocoAlert(payload)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a.id, a.at = s.newAlertID(), time.Now()
	s.pending = append(s.pending, a)
	return a.id, nil
}

// modifyOco applies a ModifyOCOOrder; false for an unknown or cancelled alert id.
func (s *state) modifyOco(payload map[string]any) (bool, error) {
	a, err := ocoAlert(payload)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.pendingAlert(text(payload["al_id"]))
	if old == nil || !old.oco {
		return false, nil
	}
	old.fields, old.legs, old.triggers = a.fields, a.legs, a.triggers
	return true, nil
}

// cancelOco applies a CancelOCOOrder: the OCO leaves pending and is listed as triggered, CANCELLED.
func (s *state) cancelOco(alertID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.pendingAlert(alertID)
	if a == nil || !a.oco {
		return false
	}
	s.removePending(a)
	a.cancelled = true
	s.triggered = append(s.triggered, a)
	return true
}

// pendingAlert is the pending GTT or OCO with this id, or nil (lock held).
func (s *state) pendingAlert(alertID string) *alert {
	for _, a := range s.pending {
		if a.id == alertID {
			return a
		}
	}
	return nil
}

// removePending drops a from the pending list (lock held).
func (s *state) removePending(a *alert) {
	s.pending = slices.DeleteFunc(s.pending, func(p *alert) bool { return p == a })
}

// ---- orders: test side ----

// require is the order with this id in one of states, or an error naming why not (lock held).
func (s *state) require(orderID string, states []string, action string) (*OfflineOrder, error) {
	order := s.find(orderID)
	if order == nil {
		return nil, invalid("no order with id %q", orderID)
	}
	if !slices.Contains(states, order.Status) {
		return nil, invalid("cannot %s order %s: it is %s, not %s", action, orderID, order.Status,
			strings.Join(states, " or "))
	}
	return order, nil
}

// transition moves an order in one of states to the changed copy change makes, as report.
func (s *state) transition(orderID string, states []string, action, report string, change func(*OfflineOrder)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	order, err := s.require(orderID, states, action)
	if err != nil {
		return err
	}
	next := *order
	change(&next)
	s.update(order, next, report)
	return nil
}

// fill fills quantity (0: all that is open) of an order at price; partials accumulate.
func (s *state) fill(orderID string, price decimal.Decimal, quantity int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	order, err := s.require(orderID, fillableStates, "fill")
	if err != nil {
		return err
	}
	remaining := order.Quantity - order.FilledQuantity
	count := quantity
	if count == 0 {
		count = remaining
	}
	if count < 1 || count > remaining {
		return invalid("fill quantity must be 1 to %d, got %d", remaining, count)
	}
	filled := order.FilledQuantity + count
	value := s.filledValue[order.ID].Add(price.Mul(decimal.NewFromInt(count)))
	avg := value.DivRound(decimal.NewFromInt(filled), 16)
	next := *order
	next.FilledQuantity, next.AveragePrice, next.Status = filled, &avg, "OPEN"
	if filled == order.Quantity {
		next.Status = "COMPLETE"
	}
	now := time.Now()
	f := fill{id: strconv.Itoa(s.fillSeq + 1), quantity: count, price: price}
	instrument := s.findInstrument(order.Exchange, order.Symbol)
	row := historyRow(&next, s.clientID, instrument, now, "Fill")
	trade := tradeRow(&next, s.clientID, instrument, now, f)
	index, position, err := s.positionAfterFill(order, count, price)
	if err != nil {
		return err
	}
	om := orderUpdate(&next, s.clientID, now, "Fill", &f)
	pm := positionUpdate(position)
	// Everything is computed: apply it.
	s.fillSeq++
	s.filledValue[order.ID] = value
	next.History = append([]map[string]any{row}, order.History...)
	*order = next
	s.trades = append(s.trades, trade)
	if index < 0 {
		s.positions = append(s.positions, position)
	} else {
		s.positions[index] = position
	}
	s.publish(om)
	s.publish(pm)
	return nil
}

// ---- helpers (lock held) ----

// find is the order with this id, or nil.
func (s *state) find(orderID string) *OfflineOrder {
	for _, o := range s.orders {
		if o.ID == orderID {
			return o
		}
	}
	return nil
}

// update replaces order by next, adding the history row of report, and publishes its om.
func (s *state) update(order *OfflineOrder, next OfflineOrder, report string) {
	now := time.Now()
	row := historyRow(&next, s.clientID, s.findInstrument(order.Exchange, order.Symbol), now, report)
	om := orderUpdate(&next, s.clientID, now, report, nil)
	next.History = append([]map[string]any{row}, order.History...)
	*order = next
	s.publish(om)
}

// newPosition is a flat position row of the instrument.
func (s *state) newPosition(exchange, symbol, product string) map[string]any {
	return positionRow(s.clientID, exchange, symbol, product, s.findInstrument(exchange, symbol))
}

// positionAfterFill is the index of the order's position row (-1 when new) and its values after the fill;
// nothing is changed.
func (s *state) positionAfterFill(o *OfflineOrder, count int64, price decimal.Decimal) (int, map[string]any, error) {
	index := slices.IndexFunc(s.positions, func(r map[string]any) bool {
		return r["exch"] == o.Exchange && r["tsym"] == o.Symbol && r["prd"] == o.Product
	})
	var row map[string]any
	if index < 0 {
		row = s.newPosition(o.Exchange, o.Symbol, o.Product)
	} else {
		row = maps.Clone(s.positions[index])
	}
	side := "sell"
	if o.Side == "B" {
		side = "buy"
	}
	qtyKey, amountKey := "day"+side+"qty", "day"+side+"amt"
	held, err := whole(row[qtyKey], qtyKey)
	if err != nil {
		return 0, nil, err
	}
	amount, err := number(row[amountKey], amountKey)
	if err != nil {
		return 0, nil, err
	}
	total := price.Mul(decimal.NewFromInt(count))
	if amount != nil {
		total = total.Add(*amount)
	}
	row[qtyKey] = strconv.FormatInt(held+count, 10)
	row[amountKey] = money(total)
	if err := recomputePosition(row); err != nil {
		return 0, nil, err
	}
	return index, row, nil
}

// recomputePosition derives the net, average and realised values of a position from its buy and sell totals.
func recomputePosition(row map[string]any) error {
	var failed error
	qty := func(key string) int64 {
		n, err := whole(row[key], key)
		if err != nil && failed == nil {
			failed = err
		}
		return n
	}
	amount := func(key string) decimal.Decimal {
		d, err := number(row[key], key)
		if err != nil && failed == nil {
			failed = err
		}
		if d == nil {
			return decimal.Zero
		}
		return *d
	}
	avg := func(total decimal.Decimal, count int64) decimal.Decimal {
		if count == 0 {
			return decimal.Zero
		}
		return total.DivRound(decimal.NewFromInt(count), 16)
	}
	buyQty, sellQty := qty("cfbuyqty")+qty("daybuyqty"), qty("cfsellqty")+qty("daysellqty")
	buyAmt, sellAmt := amount("cfbuyamt").Add(amount("daybuyamt")), amount("cfsellamt").Add(amount("daysellamt"))
	buyAvg, sellAvg := avg(buyAmt, buyQty), avg(sellAmt, sellQty)
	net := buyQty - sellQty
	netAvg := decimal.Zero
	switch {
	case net > 0:
		netAvg = buyAvg
	case net < 0:
		netAvg = sellAvg
	}
	values := map[string]any{
		"netqty": strconv.FormatInt(net, 10), "netavgprc": average(netAvg), "dayavgprc": average(netAvg),
		"bep":           average(netAvg),
		"daybuyavgprc":  average(avg(amount("daybuyamt"), qty("daybuyqty"))),
		"daysellavgprc": average(avg(amount("daysellamt"), qty("daysellqty"))),
		"cfbuyavgprc":   average(avg(amount("cfbuyamt"), qty("cfbuyqty"))),
		"cfsellavgprc":  average(avg(amount("cfsellamt"), qty("cfsellqty"))),
		"totbuyamt":     money(buyAmt), "totsellamt": money(sellAmt),
		"totbuyavgprc": average(buyAvg), "totsellavgprc": average(sellAvg),
		"rpnl": money(decimal.NewFromInt(min(buyQty, sellQty)).Mul(sellAvg.Sub(buyAvg))),
	}
	if failed != nil {
		return failed
	}
	maps.Copy(row, values)
	return nil
}

// productCode is the API's product code for a product name the client accepts ("MIS") or a code.
func productCode(v any) (string, error) {
	p := tradesmart.ParseProduct(text(v))
	if !p.IsKnown() {
		return "", invalid("unknown product; use CNC, MIS, NRML, CO, BO, MTF or the API's code")
	}
	return string(p), nil
}

// positionRows checks test-given position rows and builds the book from them: quantities become whole-number
// text, amounts must be numbers, a product name becomes the API's code; a row with only netqty and netavgprc
// is carried forward as a buy or sell.
func (s *state) positionRows(given []map[string]any) ([]map[string]any, error) {
	var rows []map[string]any
	for _, g := range given {
		values, err := wireMap(g)
		if err != nil {
			return nil, err
		}
		if _, ok := values["prd"]; ok {
			if values["prd"], err = productCode(values["prd"]); err != nil {
				return nil, err
			}
		}
		for _, key := range positionQuantities {
			if v, ok := values[key]; ok {
				n, err := whole(v, key)
				if err != nil {
					return nil, err
				}
				values[key] = strconv.FormatInt(n, 10)
			}
		}
		for _, key := range positionAmounts {
			if _, err := number(values[key], key); err != nil {
				return nil, err
			}
		}
		row := s.newPosition(text(values["exch"]), text(values["tsym"]), text(values["prd"]))
		maps.Copy(row, values)
		net, _ := whole(values["netqty"], "netqty")
		carried := false
		for _, key := range []string{"cfbuyqty", "cfsellqty", "daybuyqty", "daysellqty"} {
			_, has := values[key]
			carried = carried || has
		}
		if net != 0 && !carried {
			side := "sell"
			if net > 0 {
				side = "buy"
			}
			price, _ := number(values["netavgprc"], "netavgprc")
			if price == nil {
				zero := decimal.Zero
				price = &zero
			}
			size := max(net, -net)
			row["cf"+side+"qty"] = strconv.FormatInt(size, 10)
			row["cf"+side+"amt"] = money(price.Mul(decimal.NewFromInt(size)))
		}
		if err := recomputePosition(row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// snapshot is a deep copy of an order, so a caller can never change the broker's book.
func snapshot(o *OfflineOrder) OfflineOrder {
	out := *o
	out.Price, out.TriggerPrice, out.AveragePrice = copyDecimal(o.Price), copyDecimal(o.TriggerPrice),
		copyDecimal(o.AveragePrice)
	out.Payload = deepCopy(o.Payload)
	out.History = make([]map[string]any, len(o.History))
	for i, row := range o.History {
		out.History[i] = deepCopy(row)
	}
	return out
}

// deepCopy copies a JSON-like object.
func deepCopy(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	data, err := json.Marshal(m)
	if err != nil {
		return maps.Clone(m)
	}
	out, err := decodeJSON(data)
	if err != nil {
		return maps.Clone(m)
	}
	copied, _ := out.(map[string]any)
	return copied
}

// takeDrillIf removes the next drill armed for endpoint when it is of this kind, and reports whether it did.
func (s *state) takeDrillIf(endpoint string, kind drillKind) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	queue := s.drills[endpoint]
	if len(queue) == 0 || queue[0].kind != kind {
		return false
	}
	s.drills[endpoint] = queue[1:]
	return true
}

// copyDecimal is a new pointer to a copy of d (nil for nil).
func copyDecimal(d *decimal.Decimal) *decimal.Decimal {
	if d == nil {
		return nil
	}
	v := *d
	return &v
}
