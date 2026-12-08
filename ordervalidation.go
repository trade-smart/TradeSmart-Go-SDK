package tradesmart

import (
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// Client-side validation and the wire payloads of the order, GTT and OCO writes and of OrderMargin
// (contract sections 2.4, 2.8 and 2.9). Validation runs in two steps, as the reference implementation's:
// every field is checked on its own and each failure is recorded under its wire key; only when every field
// passed are the rules that span several fields checked, and the first one broken is the error, with no
// field. Nothing is sent on a failure, and no error text holds a value, a price or a symbol.

// checks collects the validation failures of one call.
type checks struct {
	errs []FieldError
}

// fail records a failure at loc (wire keys and list indexes; none for a rule spanning several fields).
func (k *checks) fail(typ, msg string, loc ...string) {
	k.errs = append(k.errs, FieldError{Type: typ, Loc: append([]string{}, loc...), Msg: msg})
}

// failed reports whether a failure was recorded.
func (k *checks) failed() bool { return len(k.errs) > 0 }

// err is the *RequestValidationError of the failures, or nil. Its message names each failing field (a rule
// spanning several fields by its message), sorted and once each.
func (k *checks) err() error {
	if !k.failed() {
		return nil
	}
	var names []string
	for _, e := range k.errs {
		name := strings.Join(e.Loc, ".")
		if name == "" {
			name = e.Msg
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return &RequestValidationError{
		TradeSmartError: TradeSmartError{Message: "Invalid request parameters: " + strings.Join(names, ", ")},
		Errors:          slices.Clone(k.errs),
	}
}

// rule records the failure of a rule spanning several fields.
func (k *checks) rule(msg string) error {
	k.fail("value_error", msg)
	return k.err()
}

// resolveEnum resolves v through parse; an empty or unknown value is recorded at loc.
func resolveEnum[T ~string](k *checks, v T, parse func(string) T, known func(T) bool, what string, loc ...string) (T, bool) {
	if v == "" {
		k.fail("missing", what+" is required", loc...)
		return v, false
	}
	code := parse(string(v))
	if !known(code) {
		k.fail("enum", "unknown "+what, loc...)
		return code, false
	}
	return code, true
}

func (k *checks) exchange(v Exchange) (Exchange, bool) {
	return resolveEnum(k, v, ParseExchange, Exchange.IsKnown, "exchange", "exch")
}

// alertExchange resolves the exchange of a GTT or OCO: NSE, NFO, BSE, BFO or MCX.
func (k *checks) alertExchange(v Exchange) (Exchange, bool) {
	code, ok := k.exchange(v)
	if ok && !slices.Contains([]Exchange{ExchangeNSE, ExchangeNFO, ExchangeBSE, ExchangeBFO, ExchangeMCX}, code) {
		k.fail("value_error", "a GTT or OCO is offered on NSE, NFO, BSE, BFO and MCX only", "exch")
		return code, false
	}
	return code, ok
}

func (k *checks) product(v Product) (Product, bool) {
	return resolveEnum(k, v, ParseProduct, Product.IsKnown, "product", "prd")
}

// alertProduct resolves the product of a GTT or OCO order: CNC, NRML or CO.
func (k *checks) alertProduct(v Product) (Product, bool) {
	code, ok := k.product(v)
	if ok && !slices.Contains([]Product{ProductCNC, ProductNRML, ProductCO}, code) {
		k.fail("value_error", "a GTT or OCO order's product must be CNC, NRML or CO (not MIS, BO or MTF)", "prd")
		return code, false
	}
	return code, ok
}

func (k *checks) transactionType(v TransactionType) (TransactionType, bool) {
	return resolveEnum(k, v, ParseTransactionType, TransactionType.IsKnown, "transaction type", "trantype")
}

// orderType resolves an order type, recorded at the leg key (when given) and prctyp.
func (k *checks) orderType(v OrderType, leg ...string) (OrderType, bool) {
	return resolveEnum(k, v, ParseOrderType, OrderType.IsKnown, "order type", append(slices.Clip(leg), "prctyp")...)
}

// validity resolves a retention; empty is fallback, or a failure when fallback is empty too (a modify).
func (k *checks) validity(v, fallback Validity) (Validity, bool) {
	if v == "" {
		v = fallback
	}
	return resolveEnum(k, v, ParseValidity, Validity.IsKnown, "validity", "ret")
}

// alertValidity resolves the validity of a GTT or OCO alert; empty is fallback, or a failure when fallback
// is empty too (a modify).
func (k *checks) alertValidity(v, fallback GttValidity) (GttValidity, bool) {
	if v == "" {
		v = fallback
	}
	return resolveEnum(k, v, ParseGttValidity, GttValidity.IsKnown, "alert validity", "validity")
}

// quantity checks a quantity of at least 1.
func (k *checks) quantity(q int64) string {
	if q < 1 {
		k.fail("greater_than_equal", "quantity must be at least 1", "qty")
	}
	return strconv.FormatInt(q, 10)
}

// nonBlank checks a required text that must hold a non-whitespace character.
func (k *checks) nonBlank(s, field, what string) {
	if pyStrip(s) == "" {
		k.fail("string_pattern_mismatch", what+" must be a non-blank string", field)
	}
}

// priceBound is the lower bound of a price check.
type priceBound int

const (
	anySign     priceBound = iota // any finite number (a GTT trigger value)
	notNegative                   // at least 0 (every order price field)
	positive                      // above 0 (an OCO trigger value)
)

// checkedPrice is a price that passed its own check: its wire text and value.
type checkedPrice struct {
	text  string
	value decimal.Decimal
}

// price checks a required price at loc; a zero Price is missing.
func (k *checks) price(p Price, bound priceBound, loc ...string) (checkedPrice, bool) {
	if p.IsZero() {
		k.fail("missing", "a price is required", loc...)
		return checkedPrice{}, false
	}
	return k.givenPrice(p, bound, loc...)
}

// optionalPrice checks a price that may be absent (the zero Price): nil when absent or invalid.
func (k *checks) optionalPrice(p Price, bound priceBound, loc ...string) *checkedPrice {
	if p.IsZero() {
		return nil
	}
	if cp, ok := k.givenPrice(p, bound, loc...); ok {
		return &cp
	}
	return nil
}

func (k *checks) givenPrice(p Price, bound priceBound, loc ...string) (checkedPrice, bool) {
	text, problemType, problem := p.wireText()
	if problemType != "" {
		k.fail(problemType, problem, loc...)
		return checkedPrice{}, false
	}
	value, ok := parseDecimalText(text)
	if !ok { // not reached: a wire text is plain decimal text
		k.fail("decimal_parsing", "expected decimal text", loc...)
		return checkedPrice{}, false
	}
	switch {
	case bound == notNegative && value.IsNegative():
		k.fail("greater_than_equal", "must be greater than or equal to 0", loc...)
		return checkedPrice{}, false
	case bound == positive && !value.IsPositive():
		k.fail("greater_than", "must be greater than 0", loc...)
		return checkedPrice{}, false
	}
	return checkedPrice{text: text, value: value}, true
}

// orderPrice checks the price of an order of type orderType (known when typeOK): a MARKET or SL_M order
// without a price is sent with "0"; any other order needs one.
func (k *checks) orderPrice(p Price, orderType OrderType, typeOK bool, loc ...string) (checkedPrice, bool) {
	if p.IsZero() && typeOK && isMarketType(orderType) {
		return checkedPrice{text: "0"}, true
	}
	return k.price(p, notNegative, loc...)
}

// disclosed checks an optional disclosed quantity of at least 0.
func (k *checks) disclosed(q *int64) string {
	if q == nil {
		return ""
	}
	if *q < 0 {
		k.fail("greater_than_equal", "disclosed quantity must be at least 0", "dscqty")
	}
	return strconv.FormatInt(*q, 10)
}

// algoID is the algo_id to send: the call's own (a non-blank string) or else the configured one; "" sends
// none.
func (k *checks) algoID(own *string, configured string) string {
	if own == nil {
		return configured
	}
	if pyStrip(*own) == "" {
		k.fail("string_pattern_mismatch", "algo_id must be a non-blank string", "algo_id")
	}
	return *own
}

func isMarketType(t OrderType) bool { return t == OrderTypeMarket || t == OrderTypeSLM }

func isStopType(t OrderType) bool { return t == OrderTypeSL || t == OrderTypeSLM }

// priceRule is the order price rule spanning the order type, the price and the trigger price ("" when
// kept): above 0 for LIMIT and SL; a trigger above 0 for SL and SL_M.
func priceRule(orderType OrderType, price decimal.Decimal, trigger *checkedPrice) string {
	if !isMarketType(orderType) && !price.IsPositive() {
		return "price must be greater than 0 for " + string(orderType) + " orders"
	}
	if isStopType(orderType) && (trigger == nil || !trigger.value.IsPositive()) {
		return "trigger_price is required and must be greater than 0 for " + string(orderType)
	}
	return ""
}

// triggerTypeRule refuses a trigger price on an order type that has none.
func triggerTypeRule(orderType OrderType, trigger *checkedPrice) string {
	if trigger != nil && !isStopType(orderType) {
		return "trigger_price applies to SL-LMT and SL-MKT orders only"
	}
	return ""
}

// legsRule is the cover and bracket rule: the book prices and the trail only for CO and BO, the book
// profit only for BO.
func legsRule(product Product, bookLoss, bookProfit, trail *checkedPrice) string {
	if product != ProductCO && product != ProductBO && (bookLoss != nil || bookProfit != nil || trail != nil) {
		return "book_loss_price, book_profit_price and trail_price apply to cover/bracket orders only"
	}
	if bookProfit != nil && product != ProductBO {
		return "book_profit_price applies to bracket orders only"
	}
	return ""
}

// firstRule returns the first broken rule, or "".
func firstRule(rules ...string) string {
	for _, r := range rules {
		if r != "" {
			return r
		}
	}
	return ""
}

// ---- wire objects ----

// wireObject builds a payload object in wire key order.
type wireObject struct{ v orderedValue }

func newWireObject() *wireObject {
	return &wireObject{v: orderedValue{kind: orderedObject}}
}

// set appends key with a string value.
func (w *wireObject) set(key, text string) *wireObject {
	return w.setValue(key, orderedValue{text: text})
}

// setIf appends key when text is not empty.
func (w *wireObject) setIf(key, text string) *wireObject {
	if text != "" {
		w.set(key, text)
	}
	return w
}

// setValue appends key with any wire value.
func (w *wireObject) setValue(key string, v orderedValue) *wireObject {
	w.v.keys = append(w.v.keys, key)
	w.v.items = append(w.v.items, v)
	return w
}

// textOf is the wire text of an optional checked price, "" when absent.
func textOf(p *checkedPrice) string {
	if p == nil {
		return ""
	}
	return p.text
}

// ---- orders ----

// placeOrderPayload validates p and builds the PlaceOrder payload of client uid; configuredAlgoID is
// ClientConfig.AlgoID.
func placeOrderPayload(uid, configuredAlgoID string, p PlaceOrderParams) (orderedValue, error) {
	var k checks
	exch, _ := k.exchange(p.Exchange)
	qty := k.quantity(p.Quantity)
	orderType, typeOK := k.orderType(p.OrderType)
	price, _ := k.orderPrice(p.Price, orderType, typeOK, "prc")
	trigger := k.optionalPrice(p.TriggerPrice, notNegative, "trgprc")
	dscqty := k.disclosed(p.DisclosedQuantity)
	product, _ := k.product(p.Product)
	side, _ := k.transactionType(p.TransactionType)
	validity, _ := k.validity(p.Validity, ValidityDay)
	bookLoss := k.optionalPrice(p.BookLossPrice, notNegative, "blprc")
	bookProfit := k.optionalPrice(p.BookProfitPrice, notNegative, "bpprc")
	trail := k.optionalPrice(p.TrailPrice, notNegative, "trailprc")
	protection := k.optionalPrice(p.MarketProtection, notNegative, "mkt_protection")
	algoID := k.algoID(p.AlgoID, configuredAlgoID)
	if k.failed() {
		return orderedValue{}, k.err()
	}
	coverRule := ""
	switch {
	case product == ProductCO && bookLoss == nil:
		coverRule = "book_loss_price is required for cover orders"
	case product == ProductBO && (bookLoss == nil || bookProfit == nil):
		coverRule = "book_loss_price and book_profit_price are required for bracket orders"
	}
	disclosedRule := ""
	if p.DisclosedQuantity != nil && *p.DisclosedQuantity > p.Quantity {
		disclosedRule = "disclosed_quantity cannot exceed quantity"
	}
	mtfRule := ""
	if product == ProductMTF && exch == ExchangeMCX {
		mtfRule = "MTF is not offered for MCX"
	}
	if broken := firstRule(priceRule(orderType, price.value, trigger), disclosedRule, coverRule,
		triggerTypeRule(orderType, trigger), legsRule(product, bookLoss, bookProfit, trail), mtfRule); broken != "" {
		return orderedValue{}, k.rule(broken)
	}
	w := newWireObject().set("uid", uid).set("actid", uid).set("exch", string(exch)).set("tsym", p.Tradingsymbol).
		set("qty", qty).set("prc", price.text).setIf("trgprc", textOf(trigger)).setIf("dscqty", dscqty).
		set("prd", string(product)).set("trantype", string(side)).set("prctyp", string(orderType)).
		set("ret", string(validity)).set("amo", yesNo(p.Amo)).setIf("remarks", p.Tag).set("ordersource", "API").
		setIf("blprc", textOf(bookLoss)).setIf("bpprc", textOf(bookProfit)).setIf("trailprc", textOf(trail)).
		setIf("mkt_protection", textOf(protection)).setIf("algo_id", algoID)
	return w.v, nil
}

// modifyOrderPayload validates p and builds the ModifyOrder payload of order orderID.
func modifyOrderPayload(uid, configuredAlgoID, orderID string, p ModifyOrderParams) (orderedValue, error) {
	var k checks
	exch, _ := k.exchange(p.Exchange)
	k.orderID(orderID)
	qty := k.quantity(p.Quantity)
	orderType, typeOK := k.orderType(p.OrderType)
	price, _ := k.orderPrice(p.Price, orderType, typeOK, "prc")
	product, _ := k.product(p.Product)
	trigger := k.optionalPrice(p.TriggerPrice, notNegative, "trgprc")
	var validity Validity
	if p.Validity != "" {
		validity, _ = k.validity(p.Validity, "")
	}
	bookLoss := k.optionalPrice(p.BookLossPrice, notNegative, "blprc")
	bookProfit := k.optionalPrice(p.BookProfitPrice, notNegative, "bpprc")
	trail := k.optionalPrice(p.TrailPrice, notNegative, "trailprc")
	algoID := k.algoID(p.AlgoID, configuredAlgoID)
	if k.failed() {
		return orderedValue{}, k.err()
	}
	if broken := firstRule(priceRule(orderType, price.value, trigger), triggerTypeRule(orderType, trigger),
		legsRule(product, bookLoss, bookProfit, trail)); broken != "" {
		return orderedValue{}, k.rule(broken)
	}
	w := newWireObject().set("uid", uid).set("actid", uid).set("exch", string(exch)).set("norenordno", orderID).
		set("tsym", p.Tradingsymbol).set("qty", qty).set("prc", price.text).set("prctyp", string(orderType)).
		set("prd", string(product)).setIf("trgprc", textOf(trigger)).setIf("ret", string(validity)).
		setIf("remarks", p.Tag).set("ordersource", "API").setIf("blprc", textOf(bookLoss)).
		setIf("bpprc", textOf(bookProfit)).setIf("trailprc", textOf(trail)).setIf("algo_id", algoID)
	return w.v, nil
}

// orderID checks an order id: a non-empty string.
func (k *checks) orderID(orderID string) {
	if orderID == "" {
		k.fail("string_too_short", "the order id must not be empty", "norenordno")
	}
}

// cancelOrderPayload validates and builds the CancelOrder payload.
func cancelOrderPayload(uid, orderID string) (orderedValue, error) {
	var k checks
	k.orderID(orderID)
	if k.failed() {
		return orderedValue{}, k.err()
	}
	return newWireObject().set("uid", uid).set("norenordno", orderID).v, nil
}

// exitOrderPayload validates and builds the ExitSNOOrder payload: the product is CO or BO.
func exitOrderPayload(uid, orderID string, product Product) (orderedValue, error) {
	var k checks
	k.orderID(orderID)
	code, _ := k.product(product)
	if k.failed() {
		return orderedValue{}, k.err()
	}
	if code != ProductCO && code != ProductBO {
		return orderedValue{}, k.rule("product must be H (cover) or B (bracket)")
	}
	return newWireObject().set("uid", uid).set("norenordno", orderID).set("prd", string(code)).v, nil
}

// orderMarginPayload validates and builds the GetOrderMargin payload.
func orderMarginPayload(uid string, p OrderMarginParams) (orderedValue, error) {
	var k checks
	exch, _ := k.exchange(p.Exchange)
	qty := k.quantity(p.Quantity)
	price, _ := k.price(p.Price, notNegative, "prc")
	product, _ := k.product(p.Product)
	side, _ := k.transactionType(p.TransactionType)
	orderType, _ := k.orderType(p.OrderType)
	trigger := k.optionalPrice(p.TriggerPrice, notNegative, "trgprc")
	bookLoss := k.optionalPrice(p.BookLossPrice, notNegative, "blprc")
	if k.failed() {
		return orderedValue{}, k.err()
	}
	w := newWireObject().set("uid", uid).set("actid", uid).set("exch", string(exch)).set("tsym", p.Tradingsymbol).
		set("qty", qty).set("prc", price.text).set("prd", string(product)).set("trantype", string(side)).
		set("prctyp", string(orderType)).setIf("trgprc", textOf(trigger)).setIf("blprc", textOf(bookLoss)).
		setIf("norenordno", p.OrderID).setIf("snonum", p.SnoNumber)
	return w.v, nil
}

// ---- GTT ----

// alertID checks an alert id: a non-blank string.
func (k *checks) alertID(alertID string) {
	k.nonBlank(alertID, "al_id", "the alert id")
}

// gttPayload validates p and builds the PlaceGTTOrder payload, or the ModifyGTTOrder payload of alertID
// when modify is set (no default validities there).
func gttPayload(uid string, modify bool, alertID string, p PlaceGttParams) (orderedValue, error) {
	var k checks
	if modify {
		k.alertID(alertID)
	}
	exch, _ := k.alertExchange(p.Exchange)
	alertType, ok := resolveEnum(&k, p.AlertType, ParseGttAlertType, GttAlertType.IsKnown, "alert type", "ai_t")
	if ok && isOcoAlertType(alertType) {
		k.fail("value_error", "an OCO is placed and changed with PlaceOco and ModifyOco, not with a GTT", "ai_t")
	}
	trigger, _ := k.price(p.TriggerValue, anySign, "d")
	defaultAlert, defaultRet := GttValidityGTT, ValidityDay
	if modify {
		defaultAlert, defaultRet = "", ""
	}
	alertValidity, _ := k.alertValidity(p.AlertValidity, defaultAlert)
	k.nonBlank(p.Tag, "remarks", "the tag")
	side, _ := k.transactionType(p.TransactionType)
	orderType, typeOK := k.orderType(p.OrderType)
	product, _ := k.alertProduct(p.Product)
	validity, _ := k.validity(p.Validity, defaultRet)
	qty := k.quantity(p.Quantity)
	price, _ := k.orderPrice(p.Price, orderType, typeOK, "prc")
	triggerPrice := k.optionalPrice(p.TriggerPrice, notNegative, "trgprc")
	dscqty := k.disclosed(p.DisclosedQuantity)
	if k.failed() {
		return orderedValue{}, k.err()
	}
	disclosedRule := ""
	if p.DisclosedQuantity != nil && *p.DisclosedQuantity > p.Quantity {
		disclosedRule = "disclosed_quantity cannot exceed quantity"
	}
	if broken := firstRule(priceRule(orderType, price.value, triggerPrice), triggerTypeRule(orderType, triggerPrice),
		disclosedRule); broken != "" {
		return orderedValue{}, k.rule(broken)
	}
	w := newWireObject().set("uid", uid).set("actid", uid)
	if modify {
		w.set("al_id", alertID)
	}
	w.set("exch", string(exch)).set("tsym", p.Tradingsymbol).set("ai_t", string(alertType)).set("d", trigger.text).
		set("validity", string(alertValidity)).set("remarks", p.Tag).set("trantype", string(side)).
		set("prctyp", string(orderType)).set("prd", string(product)).set("ret", string(validity)).set("qty", qty).
		set("prc", price.text).setIf("trgprc", textOf(triggerPrice)).setIf("dscqty", dscqty)
	return w.v, nil
}

// cancelAlertPayload validates and builds the CancelGTTOrder or CancelOCOOrder payload.
func cancelAlertPayload(uid, alertID string) (orderedValue, error) {
	var k checks
	k.alertID(alertID)
	if k.failed() {
		return orderedValue{}, k.err()
	}
	return newWireObject().set("uid", uid).set("al_id", alertID).v, nil
}

// isOcoAlertType reports whether t is one of the two OCO alert codes.
func isOcoAlertType(t GttAlertType) bool {
	return t == GttAlertTypeOCOBuy || t == GttAlertTypeOCOSell
}

// ---- OCO ----

// The leg keys of an OCO body: the stop-loss first, the target second.
const (
	ocoFirstLeg  = "place_order_params"
	ocoSecondLeg = "place_order_params_leg2"
)

// ocoLegOrder is the checked leg-specific part of an OCO leg.
type ocoLegOrder struct {
	orderType OrderType
	price     checkedPrice
	trigger   *checkedPrice
}

// ocoLeg checks the order of one leg under key: the order type (LIMIT when empty), its price and its
// trigger price.
func (k *checks) ocoLeg(leg OcoLeg, key string) ocoLegOrder {
	given := leg.OrderType
	if given == "" {
		given = OrderTypeLimit
	}
	orderType, typeOK := k.orderType(given, key)
	price, priceOK := k.orderPrice(leg.Price, orderType, typeOK, key, "prc")
	if priceOK && typeOK && !isMarketType(orderType) && !price.value.IsPositive() {
		k.fail("value_error", "price must be greater than 0 for "+string(orderType)+" orders", key, "prc")
	}
	if leg.TriggerPrice.IsZero() {
		if typeOK && isStopType(orderType) {
			k.fail("value_error", "trigger_price is required and must be greater than 0 for "+string(orderType), key, "trgprc")
		}
		return ocoLegOrder{orderType: orderType, price: price}
	}
	trigger, ok := k.givenPrice(leg.TriggerPrice, notNegative, key, "trgprc")
	if ok && typeOK {
		switch {
		case isStopType(orderType) && !trigger.value.IsPositive():
			k.fail("value_error", "trigger_price is required and must be greater than 0 for "+string(orderType), key, "trgprc")
		case !isStopType(orderType):
			k.fail("value_error", "trigger_price applies to SL-LMT and SL-MKT orders only", key, "trgprc")
		}
	}
	return ocoLegOrder{orderType: orderType, price: price, trigger: &trigger}
}

// ocoPayload validates p and builds the PlaceOCOOrder payload, or the ModifyOCOOrder payload of alertID when
// modify is set (no default validities there).
func ocoPayload(uid string, modify bool, alertID string, p PlaceOcoParams) (orderedValue, error) {
	var k checks
	if modify {
		k.alertID(alertID)
	}
	exch, _ := k.alertExchange(p.Exchange)
	defaultAlert, defaultRet := GttValidityGTT, ValidityDay
	if modify {
		defaultAlert, defaultRet = "", ""
	}
	alertValidity, _ := k.alertValidity(p.AlertValidity, defaultAlert)
	side, sideOK := k.transactionType(p.TransactionType)
	product, _ := k.alertProduct(p.Product)
	validity, _ := k.validity(p.Validity, defaultRet)
	qty := k.quantity(p.Quantity)
	if p.Tag != "" {
		k.nonBlank(p.Tag, "remarks", "the tag")
	}
	stopTrigger, stopOK := k.price(p.StopLoss.TriggerValue, positive, "oivariable", "0", "d")
	targetTrigger, targetOK := k.price(p.Target.TriggerValue, positive, "oivariable", "1", "d")
	if stopOK && targetOK && sideOK {
		switch {
		case side == TransactionTypeBuy && stopTrigger.value.Cmp(targetTrigger.value) <= 0:
			k.fail("value_error", "a BUY OCO needs the stop-loss trigger above the target trigger", "oivariable")
		case side == TransactionTypeSell && stopTrigger.value.Cmp(targetTrigger.value) >= 0:
			k.fail("value_error", "a SELL OCO needs the stop-loss trigger below the target trigger", "oivariable")
		}
	}
	stopLoss := k.ocoLeg(p.StopLoss, ocoFirstLeg)
	target := k.ocoLeg(p.Target, ocoSecondLeg)
	if k.failed() {
		return orderedValue{}, k.err()
	}
	leg := func(o ocoLegOrder) orderedValue {
		return newWireObject().set("tsym", p.Tradingsymbol).set("exch", string(exch)).set("trantype", string(side)).
			set("prctyp", string(o.orderType)).set("prd", string(product)).set("ret", string(validity)).
			set("actid", uid).set("uid", uid).set("qty", qty).set("prc", o.price.text).set("ordersource", "API").
			setIf("trgprc", textOf(o.trigger)).setIf("remarks", p.Tag).v
	}
	alertType := GttAlertTypeOCOBuy
	if side == TransactionTypeSell {
		alertType = GttAlertTypeOCOSell
	}
	triggers := orderedValue{kind: orderedList, items: []orderedValue{
		newWireObject().set("var_name", "x").set("d", stopTrigger.text).v,
		newWireObject().set("var_name", "y").set("d", targetTrigger.text).v,
	}}
	w := newWireObject().set("uid", uid)
	if modify {
		w.set("al_id", alertID)
	}
	w.set("tsym", p.Tradingsymbol).set("exch", string(exch)).set("validity", string(alertValidity)).
		set("ai_t", string(alertType)).setValue("oivariable", triggers).setValue(ocoFirstLeg, leg(stopLoss)).
		setValue(ocoSecondLeg, leg(target))
	return w.v, nil
}
