package tradesmarttest

import (
	"encoding/json"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Reply builders: wire objects with the documented field names, built from the shapes of
// specifications/test-fixtures/ (every reply must parse with the SDK's models). Server side, so encoding/json
// writes them and no exact-text rule applies.

// ist is India Standard Time, the zone of every wire time.
var ist = time.FixedZone("IST", 5*3600+1800)

// productAlias is the product name (s_prdt_ali) of each product code.
var productAlias = map[string]string{"C": "CNC", "I": "MIS", "M": "NRML", "H": "CO", "B": "BO", "F": "MTF"}

// ---- values ----

// decimalText is d as plain text keeping its exponent ("1.50" stays "1.50").
func decimalText(d decimal.Decimal) string {
	if exp := d.Exponent(); exp < 0 {
		return d.StringFixed(-exp)
	}
	return d.String()
}

// priceText is a price with at least two decimals (101.5 is "101.50"); empty for nil.
func priceText(d *decimal.Decimal, empty string) string {
	if d == nil {
		return empty
	}
	if d.Exponent() < -2 {
		return decimalText(*d)
	}
	return d.StringFixed(2)
}

// averageText is an average price rounded half up to two decimals, as the API shows averages; empty for nil.
func averageText(d *decimal.Decimal, empty string) string {
	if d == nil {
		return empty
	}
	return d.Round(2).StringFixed(2)
}

// money is priceText of a value.
func money(d decimal.Decimal) string { return priceText(&d, "") }

// average is averageText of a value.
func average(d decimal.Decimal) string { return averageText(&d, "") }

// requestTime is HH:MM:SS dd-mm-YYYY in IST (request_time, norentm).
func requestTime(t time.Time) string { return t.In(ist).Format("15:04:05 02-01-2006") }

// fillTime is dd-mm-YYYY HH:MM:SS in IST (fltm, exch_tm).
func fillTime(t time.Time) string { return t.In(ist).Format("02-01-2006 15:04:05") }

// epochText is t in epoch seconds.
func epochText(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

// text is a wire value as text: a string as is, a number by its text, nil as "".
func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return string(x)
	case bool:
		return strconv.FormatBool(x)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(out)
}

// wireValue is a value the test set as wire data: text, json.Number, decimal.Decimal and integers become
// text; nil, lists and objects stay as they are (after a JSON round trip, so they are plain JSON values);
// anything else (a float, a struct) is refused, so a test never sends a value it did not mean.
func wireValue(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		return x, nil
	case json.Number:
		return string(x), nil
	case bool:
		return strconv.FormatBool(x), nil
	case decimal.Decimal:
		return decimalText(x), nil
	case *decimal.Decimal:
		if x == nil {
			return nil, nil
		}
		return decimalText(*x), nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr:
		return integerText(x), nil
	case []any, map[string]any, []map[string]any, []string, map[string]string:
		data, err := json.Marshal(x)
		if err != nil {
			return nil, invalid("a value cannot be written as JSON")
		}
		return decodeJSON(data)
	}
	return nil, invalid("unsupported value type %T; use text, decimal.Decimal or an integer", v)
}

// decodeJSON reads data with numbers kept as json.Number.
func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	var out any
	if err := decoder.Decode(&out); err != nil {
		return nil, invalid("a value is not JSON")
	}
	return out, nil
}

// wireMap is wireValue of every value of fields.
func wireMap(fields map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(fields))
	for key, value := range fields {
		wire, err := wireValue(value)
		if err != nil {
			return nil, invalid("field %q: %v", key, unwrapInvalid(err))
		}
		out[key] = wire
	}
	return out, nil
}

// unwrapInvalid is the message of an invalid error without its sentinel prefix.
func unwrapInvalid(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": ")
}

// number is v as a finite decimal (nil when absent or blank); an error wrapping ErrInvalidInput that names
// name (never the value) when it is not a number.
func number(v any, name string) (*decimal.Decimal, error) {
	t := strings.TrimSpace(text(v))
	if v == nil || t == "" {
		return nil, nil
	}
	switch v.(type) {
	case string, json.Number:
	default:
		return nil, invalid("%s must be a number", name)
	}
	d, err := decimal.NewFromString(t)
	if err != nil {
		return nil, invalid("%s must be a number", name)
	}
	return &d, nil
}

// whole is v as a whole number (0 when absent); whole-number text such as "10.0" is accepted.
func whole(v any, name string) (int64, error) {
	d, err := number(v, name)
	if err != nil || d == nil {
		return 0, err
	}
	if !d.IsInteger() {
		return 0, invalid("%s must be a whole number", name)
	}
	return d.IntPart(), nil
}

// ---- field checks of the setters ----

// fieldTable maps the friendly names a setter accepts to wire keys, and every accepted wire key to whether
// its value must be a number.
type fieldTable struct {
	what     string
	friendly []string
	wireKey  map[string]string
	numeric  map[string]bool
}

// check returns fields with friendly names mapped to wire keys and values as wire text; an unknown name or
// a value that must be a number and is not is an error wrapping ErrInvalidInput, so a typo fails at once.
func (t fieldTable) check(fields map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(fields))
	for name, value := range fields {
		key := name
		if wire, ok := t.wireKey[name]; ok {
			key = wire
		}
		numeric, known := t.numeric[key]
		if !known {
			return nil, invalid("unknown %s field %q; use %s or the API's names", t.what, name,
				strings.Join(t.friendly, ", "))
		}
		wire, err := wireValue(value)
		if err != nil {
			return nil, invalid("%s field %q: %s", t.what, name, unwrapInvalid(err))
		}
		if numeric {
			if _, err := number(wire, name); err != nil {
				return nil, err
			}
		}
		out[key] = wire
	}
	return out, nil
}

// newFieldTable builds a fieldTable from friendly name/wire key pairs and the numeric and text wire keys.
func newFieldTable(what string, friendly [][2]string, numericKeys, textKeys []string) fieldTable {
	t := fieldTable{what: what, wireKey: map[string]string{}, numeric: map[string]bool{}}
	for _, key := range textKeys {
		t.numeric[key] = false
	}
	for _, key := range numericKeys {
		t.numeric[key] = true
	}
	for _, pair := range friendly {
		t.friendly = append(t.friendly, pair[0])
		t.wireKey[pair[0]] = pair[1]
		t.numeric[pair[1]] = true
	}
	return t
}

// levels returns prefix1 .. prefix5 for each prefix.
func levels(prefixes ...string) []string {
	var out []string
	for _, p := range prefixes {
		for i := 1; i <= 5; i++ {
			out = append(out, p+strconv.Itoa(i))
		}
	}
	return out
}

// quoteFields are the fields SetQuote accepts: the friendly names and the wire keys of the Quote and depth
// feed models (never the message identity t, e, tk or ssboe).
var quoteFields = newFieldTable("quote",
	[][2]string{{"last_price", "lp"}, {"open", "o"}, {"high", "h"}, {"low", "l"}, {"close", "c"},
		{"volume", "v"}, {"oi", "oi"}, {"change_percent", "pc"}, {"bid", "bp1"}, {"ask", "sp1"},
		{"bid_qty", "bq1"}, {"ask_qty", "sq1"}},
	append([]string{"pp", "ls", "ti", "sptprc", "lut", "lp", "uc", "lc", "ulpp", "llpp", "wk52_h", "wk52_l", "oi",
		"toi", "strprc", "nav", "o", "c", "h", "l", "v", "ap", "ltq", "tbq", "tsq", "scrip_base_prc", "issuecap",
		"poi", "ft", "cp", "ue", "le", "52h", "52l"}, levels("bp", "sp", "bq", "sq", "bo", "so")...),
	[]string{"stat", "request_time", "exch", "tsym", "token", "mult", "cname", "symname", "seg", "exd", "instname",
		"optt", "isin", "prcftr_d", "ltt", "ltd", "und_exch", "und_tk", "ord_msg", "e_date", "cutof_all", "ts"})

// candleFields are the fields SetCandles accepts besides time: the friendly names and the wire keys of the
// Candle and DailyCandle models.
var candleFields = newFieldTable("candle",
	[][2]string{{"open", "into"}, {"high", "inth"}, {"low", "intl"}, {"close", "intc"}, {"volume", "intv"},
		{"oi", "intoi"}, {"vwap", "intvwap"}},
	[]string{"ssboe", "into", "inth", "intl", "intc", "intvwap", "intv", "v", "intoi", "oi"},
	[]string{"stat"})

// ---- shared record parts ----

// base is the instrument fields every record repeats, with defaults for an instrument never added.
func base(instrument map[string]any) map[string]any {
	get := func(key, fallback string) any {
		if v, ok := instrument[key]; ok {
			return v
		}
		return fallback
	}
	return map[string]any{
		"token": get("token", ""), "pp": get("pp", "2"), "ls": get("ls", "1"), "ti": get("ti", "0.05"),
		"instname": get("instname", ""), "symname": get("symname", ""), "cname": get("cname", ""),
		"dname": get("dname", ""), "mult": "1", "prcftr": "1.000000",
	}
}

// notOK is a Not_Ok reply.
func notOK(message string, now time.Time) map[string]any {
	return map[string]any{"stat": "Not_Ok", "request_time": requestTime(now), "emsg": message}
}

// ---- instruments and market data ----

// optionChainRow is one GetOptionChain contract.
func optionChainRow(instrument map[string]any) map[string]any {
	row := map[string]any{}
	for _, key := range []string{"exch", "token", "tsym", "optt", "pp", "ls", "ti", "strprc", "instname", "cname", "dname"} {
		row[key] = text(instrument[key])
	}
	return row
}

// securityInfo is the GetSecurityInfo reply (values the test did not set are empty).
func securityInfo(instrument map[string]any, now time.Time) map[string]any {
	reply := map[string]any{
		"request_time": requestTime(now), "stat": "Ok", "isin": "", "issue_d": "", "listing_d": "", "uc": "",
		"lc": "", "prcftr_d": "(1 / 1 ) * (1 / 1)", "frzqty": "",
	}
	maps.Copy(reply, base(instrument))
	maps.Copy(reply, instrument)
	return reply
}

// quoteReply is the GetQuotes reply: the instrument, zero defaults, then the fields the test set.
func quoteReply(exchange, token string, instrument, fields map[string]any, now time.Time) map[string]any {
	at := now.In(ist)
	reply := map[string]any{
		"request_time": requestTime(now), "stat": "Ok", "exch": exchange, "tsym": text(instrument["tsym"]),
		"seg": segments[exchange], "isin": "", "lut": epochText(now), "uc": "", "lc": "", "ulpp": "", "llpp": "",
		"wk52_h": "", "wk52_l": "", "toi": "0", "issuecap": "", "cutof_all": "false",
		"prcftr_d": "(1 / 1 ) * (1 / 1)", "ltq": "0", "ltt": at.Format("15:04:05"), "ltd": at.Format("02-01-2006"),
		"tbq": "0", "tsq": "0",
	}
	maps.Copy(reply, base(instrument))
	delete(reply, "prcftr")
	delete(reply, "dname")
	reply["token"] = token
	for _, key := range append([]string{"lp", "c", "h", "l", "ap", "o"}, levels("bp", "sp")...) {
		reply[key] = "0.00"
	}
	for _, key := range append([]string{"v", "oi"}, levels("bq", "sq", "bo", "so")...) {
		reply[key] = "0"
	}
	maps.Copy(reply, fields)
	return reply
}

// candleRow is one TPSeries candle from friendly names or wire keys; a time.Time time is written in IST with
// its epoch seconds.
func candleRow(candle map[string]any) map[string]any {
	row := map[string]any{"stat": "Ok", "intvwap": "0.00", "intv": "0", "intoi": "0"}
	for key, value := range candle {
		if key == "time" {
			continue
		}
		if wire, ok := candleFields.wireKey[key]; ok {
			key = wire
		}
		row[key] = value
	}
	if stamp, ok := candle["time"].(time.Time); ok {
		row["time"] = fillTime(stamp)
		row["ssboe"] = epochText(stamp)
	} else {
		row["time"] = text(candle["time"])
		if _, set := row["ssboe"]; !set {
			row["ssboe"] = "0"
		}
	}
	if _, set := row["v"]; !set {
		row["v"] = row["intv"]
	}
	if _, set := row["oi"]; !set {
		row["oi"] = row["intoi"]
	}
	return row
}

// eodRecord is one EODChartData candle before encoding; a time.Time time is its own calendar day, whose
// ssboe is 00:00 UTC of that day.
func eodRecord(candle map[string]any) map[string]any {
	row := map[string]any{}
	for key, value := range candle {
		if key == "time" {
			continue
		}
		if wire, ok := candleFields.wireKey[key]; ok {
			key = wire
		}
		row[key] = value
	}
	if stamp, ok := candle["time"].(time.Time); ok {
		y, m, d := stamp.Date()
		day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		row["time"] = strings.ToUpper(day.Format("02-Jan-2006"))
		row["ssboe"] = epochText(day)
	} else {
		row["time"] = text(candle["time"])
		if _, set := row["ssboe"]; !set {
			row["ssboe"] = "0"
		}
	}
	return row
}

// ---- account ----

// limitsReply is the Limits reply: zero defaults, then the values the test set.
func limitsReply(funds map[string]any, now time.Time) map[string]any {
	reply := map[string]any{"request_time": requestTime(now), "stat": "Ok", "prfname": "OFFLINE", "remarks_text": ""}
	for _, key := range []string{"cash", "payin", "payout", "brkcollamt", "unclearedcash", "aux_daycash",
		"aux_brkcollamt", "aux_unclearedcash", "daycash", "turnoverlmt", "pendordvallmt", "remarks_amt", "blk_amt",
		"cac_daycash"} {
		reply[key] = "0.00"
	}
	maps.Copy(reply, funds)
	return reply
}

// holdingRow is one Holdings record: zero defaults, then the test's wire fields.
func holdingRow(row map[string]any) map[string]any {
	record := map[string]any{"stat": "Ok", "exch_tsym": []any{}, "upldprc": "0.00"}
	for _, key := range []string{"holdqty", "dpqty", "npoadqty", "brkcolqty", "colqty", "benqty", "unplgdqty",
		"btstqty", "btstcolqty", "usedqty"} {
		record[key] = "0"
	}
	maps.Copy(record, row)
	return record
}

// userDetails is the UserDetails reply for the synthetic account, then the fields the test set.
func userDetails(clientID string, user map[string]any, now time.Time) map[string]any {
	exchanges := []any{"NSE", "NFO", "CDS", "MCX", "BSE", "BFO", "BCD"}
	var products []any
	for _, prd := range []string{"C", "I", "M", "H", "B"} {
		products = append(products, map[string]any{"prd": prd, "s_prdt_ali": productAlias[prd], "exch": exchanges})
	}
	reply := map[string]any{
		"request_time": requestTime(now), "uname": "Offline User", "m_num": "",
		"email": "offline.user@example.invalid", "access_type": []any{"API"}, "exarr": exchanges, "prarr": products,
		"orarr": []any{"MKT", "LMT", "SL-LMT", "SL-MKT"}, "brkname": "OFFLINE", "uid": clientID, "brnchid": "HO",
		"actid": clientID, "uprev": "INVESTOR", "stat": "Ok",
	}
	maps.Copy(reply, user)
	return reply
}

// ---- orders ----

// placeAck is the PlaceOrder acknowledgement.
func placeAck(orderID string, now time.Time) map[string]any {
	return map[string]any{"request_time": requestTime(now), "stat": "Ok", "norenordno": orderID}
}

// orderAck is the ModifyOrder / CancelOrder acknowledgement (live shape).
func orderAck(orderID string, now time.Time) map[string]any {
	return map[string]any{"stat": "Ok", "request_time": requestTime(now), "result": orderID}
}

// exitAck is the ExitSNOOrder acknowledgement (the documented success example).
func exitAck(now time.Time) map[string]any {
	return map[string]any{"request_time": requestTime(now), "stat": "Ok", "dmsg": "success"}
}

// exchangeOrderID is a synthetic exchange order number derived from the order id.
func exchangeOrderID(o *OfflineOrder) string { return "11" + o.ID }

// payloadText is the text of a payload field, or fallback when it is absent.
func payloadText(o *OfflineOrder, key, fallback string) string {
	if v, ok := o.Payload[key]; ok && v != nil {
		return text(v)
	}
	return fallback
}

// orderRow is one OrderBook record of the order as it is now; now is its last change.
func orderRow(o *OfflineOrder, clientID string, instrument map[string]any, now time.Time) map[string]any {
	placed := epochText(now)
	if n := len(o.History); n > 0 {
		placed = text(o.History[n-1]["ordenttm"])
	}
	rejectedBy := ""
	if o.Status == "REJECTED" {
		rejectedBy = "RMS"
	}
	alias, ok := productAlias[o.Product]
	if !ok {
		alias = o.Product
	}
	row := map[string]any{
		"stat": "Ok", "norenordno": o.ID, "kidid": "1", "uid": clientID, "actid": clientID, "exch": o.Exchange,
		"tsym": o.Symbol, "rejby": rejectedBy, "src_uid": "", "qty": strconv.FormatInt(o.Quantity, 10),
		"ipaddr": "127.0.0.1", "ordenttm": placed, "trantype": o.Side, "prctyp": o.OrderType,
		"ret": payloadText(o, "ret", "DAY"), "rejreason": o.RejectReason, "ordersource": "API",
		"prc": priceText(o.Price, "0.00"), "dscqty": payloadText(o, "dscqty", "0"), "rprc": "0.00", "brnchid": "HO",
		"C": "C", "s_prdt_ali": alias, "prd": o.Product, "status": o.Status, "st_intrn": o.Status,
		"norentm": requestTime(now), "remarks": payloadText(o, "remarks", ""), "rqty": "0",
		"ui_dev_code": clientID + "_API",
	}
	maps.Copy(row, base(instrument))
	for _, key := range []string{"blprc", "bpprc", "trailprc"} { // bracket and cover order legs, only when sent
		if leg, err := number(o.Payload[key], key); err == nil && leg != nil {
			row[key] = priceText(leg, "")
		}
	}
	if o.TriggerPrice != nil {
		row["trgprc"] = priceText(o.TriggerPrice, "")
	}
	if o.Status != "PENDING" && o.Status != "REJECTED" {
		row["exchordid"] = exchangeOrderID(o)
	}
	if o.FilledQuantity > 0 {
		row["fillshares"] = strconv.FormatInt(o.FilledQuantity, 10)
		row["avgprc"] = averageText(o.AveragePrice, "0.00")
	}
	if alert := payloadText(o, "add_ord_id", ""); alert != "" { // an order a triggered GTT placed
		row["add_ord_id"] = alert
	}
	if o.Status == "CANCELED" {
		row["cancelqty"] = strconv.FormatInt(o.Quantity-o.FilledQuantity, 10)
	}
	return row
}

// historyRow is one SingleOrdHist record: the order as it is now, plus the report type.
func historyRow(o *OfflineOrder, clientID string, instrument map[string]any, now time.Time, report string) map[string]any {
	row := orderRow(o, clientID, instrument, now)
	row["rpt"] = report
	row["pan"] = ""
	row["introp_exch"] = segments[o.Exchange]
	return row
}

// orderBookRow is the OrderBook record of an order: its latest history row without the history-only keys.
func orderBookRow(o *OfflineOrder) map[string]any {
	row := maps.Clone(o.History[0])
	for _, key := range []string{"rpt", "pan", "introp_exch"} {
		delete(row, key)
	}
	return row
}

// fill is one fill of an order: its id, quantity and price.
type fill struct {
	id       string
	quantity int64
	price    decimal.Decimal
}

// tradeRow is one TradeBook record for one fill of the order (the order as it is after the fill).
func tradeRow(o *OfflineOrder, clientID string, instrument map[string]any, now time.Time, f fill) map[string]any {
	alias, ok := productAlias[o.Product]
	if !ok {
		alias = o.Product
	}
	row := map[string]any{
		"stat": "Ok", "uid": clientID, "actid": clientID, "exch": o.Exchange, "tsym": o.Symbol, "norenordno": o.ID,
		"qty": strconv.FormatInt(o.Quantity, 10), "prd": o.Product, "s_prdt_ali": alias, "trantype": o.Side,
		"prctyp": o.OrderType, "fillshares": strconv.FormatInt(o.FilledQuantity, 10),
		"avgprc": averageText(o.AveragePrice, "0.00"), "exchordid": exchangeOrderID(o),
		"remarks": payloadText(o, "remarks", ""), "ret": payloadText(o, "ret", "DAY"), "cstFrm": "C",
		"fltm": fillTime(now), "flid": f.id, "flqty": strconv.FormatInt(f.quantity, 10), "flprc": money(f.price),
		"ordersource": "API", "norentm": requestTime(now), "exch_tm": fillTime(now), "prc": priceText(o.Price, "0.00"),
	}
	b := base(instrument)
	for _, key := range []string{"token", "pp", "ti", "ls", "mult"} {
		row[key] = b[key]
	}
	return row
}

// ---- positions ----

// positionQuantities and positionAmounts are the quantity and amount keys of a PositionBook record.
var (
	positionQuantities = []string{"netqty", "daybuyqty", "daysellqty", "cfbuyqty", "cfsellqty", "openbuyqty",
		"opensellqty"}
	positionAmounts = []string{"netavgprc", "dayavgprc", "daybuyavgprc", "daysellavgprc", "daybuyamt",
		"daysellamt", "cforgavgprc", "cfbuyavgprc", "cfsellavgprc", "cfbuyamt", "cfsellamt", "totbuyamt",
		"totsellamt", "totbuyavgprc", "totsellavgprc", "lp", "rpnl", "bep", "openbuyamt", "opensellamt",
		"openbuyavgprc", "opensellavgprc", "upldprc", "netupldprc"}
)

// positionRow is a flat PositionBook record (all quantities and amounts zero).
func positionRow(clientID, exchange, symbol, product string, instrument map[string]any) map[string]any {
	b := base(instrument)
	alias, ok := productAlias[product]
	if !ok {
		alias = product
	}
	row := map[string]any{
		"stat": "Ok", "exch": exchange, "tsym": symbol, "token": b["token"], "uid": clientID, "actid": clientID,
		"prd": product, "s_prdt_ali": alias,
	}
	for _, key := range positionQuantities {
		row[key] = "0"
	}
	for _, key := range positionAmounts {
		row[key] = "0.00"
	}
	for _, key := range []string{"mult", "pp", "prcftr", "ti", "ls", "instname", "dname", "cname"} {
		row[key] = b[key]
	}
	return row
}

// ---- GTT and OCO ----

// gttAlertFamilies are the alert families GetEnabledGTTs answers (the documented example).
var gttAlertFamilies = []string{"ATP", "LTP"}

// gttAck is the acknowledgement of the GTT and OCO writes (documented).
func gttAck(word, alertID string, now time.Time) map[string]any {
	return map[string]any{"request_time": requestTime(now), "stat": word, "al_id": alertID}
}

// enabledGtts is the GetEnabledGTTs reply (documented; request_time as DDMMYYYYHHMMSS).
func enabledGtts(now time.Time) map[string]any {
	var families []any
	for _, family := range gttAlertFamilies {
		families = append(families, map[string]any{"ai_t": family})
	}
	return map[string]any{"stat": "Ok", "request_time": now.In(ist).Format("02012006150405"), "ai_ts": families}
}

// wholeOf is a checked whole number of a stored alert (checked when it was stored).
func wholeOf(v any) int64 {
	n, _ := whole(v, "qty")
	return n
}

// priceOf is the price text of a stored alert value (checked when it was stored).
func priceOf(v any) string {
	d, _ := number(v, "prc")
	return priceText(d, "")
}

// gttRow is one GetPendingGTTOrder record (the documented example's keys; qty a number).
func gttRow(g *alert, clientID string, instrument map[string]any) map[string]any {
	if g.oco {
		return ocoRow(g, clientID, instrument)
	}
	f := g.fields
	b := base(instrument)
	product := text(f["prd"])
	alias, ok := productAlias[product]
	if !ok {
		alias = product
	}
	row := map[string]any{
		"stat": "Ok", "ai_t": f["ai_t"], "al_id": g.id, "tsym": f["tsym"], "exch": f["exch"], "token": b["token"],
		"remarks": f["remarks"], "validity": f["validity"], "pp": b["pp"], "ls": b["ls"], "actid": clientID,
		"trantype": f["trantype"], "prctyp": f["prctyp"], "qty": wholeOf(f["qty"]), "prc": priceOf(f["prc"]),
		"prd": product, "s_prdt_ali": alias, "ret": f["ret"], "ordersource": "API", "d": priceOf(f["d"]),
	}
	if strings.TrimSpace(text(f["trgprc"])) != "" {
		row["trgprc"] = priceOf(f["trgprc"])
	}
	return row
}

// triggeredGttRow is one GetTrgOi record: the pending record plus the trigger time and the flags; an OCO
// (only ever a cancelled one) is its OCO row.
func triggeredGttRow(g *alert, clientID string, instrument map[string]any) map[string]any {
	if g.oco {
		return ocoRow(g, clientID, instrument)
	}
	row := gttRow(g, clientID, instrument)
	row["norentm"] = requestTime(g.at)
	row["sms_flag"], row["email_flag"], row["push_flag"] = "0", "0", "0"
	return row
}

// ocoLegRow is one leg of an OCO record; the first leg also carries the product name.
func ocoLegRow(leg map[string]any, clientID string, alias bool) map[string]any {
	product := text(leg["prd"])
	row := map[string]any{
		"actid": clientID, "trantype": leg["trantype"], "prctyp": leg["prctyp"], "qty": wholeOf(leg["qty"]),
		"prc": priceOf(leg["prc"]), "C": "0", "prd": product, "ordersource": "API",
	}
	if strings.TrimSpace(text(leg["trgprc"])) != "" {
		row["trgprc"] = priceOf(leg["trgprc"])
	}
	if alias {
		name, ok := productAlias[product]
		if !ok {
			name = product
		}
		row["s_prdt_ali"] = name
	}
	return row
}

// ocoRow is one OCO record of GetPendingGTTOrder / GetTrgOi (the fixture rows' shape: the first leg's order
// fields repeated at the top, d the x trigger, qty a number, the account id and the empty remarks only inside
// and besides the legs).
func ocoRow(g *alert, clientID string, instrument map[string]any) map[string]any {
	f := g.fields
	b := base(instrument)
	first := ocoLegRow(g.legs[0], clientID, true)
	second := ocoLegRow(g.legs[1], clientID, false)
	placed := requestTime(g.at)
	stat := "Ok"
	if g.cancelled {
		stat = "CANCELLED"
	}
	x, y := g.triggers[0], g.triggers[1]
	return map[string]any{
		"stat": stat, "ai_t": f["ai_t"], "al_id": g.id, "tsym": f["tsym"], "exch": f["exch"], "token": b["token"],
		"remarks": "", "validity": f["validity"], "pp": b["pp"], "ls": b["ls"], "ti": b["ti"], "norentm": placed,
		"upd_tm": placed, "d": money(x), "trantype": first["trantype"], "prctyp": first["prctyp"],
		"qty": first["qty"], "prc": first["prc"], "prd": first["prd"], "ordersource": "API", "C": "0",
		"place_order_params": first, "place_order_params_leg2": second,
		"oivariable": []any{
			map[string]any{"var_name": "x", "d": money(x)},
			map[string]any{"var_name": "y", "d": money(y)},
		},
	}
}

// integerText is the decimal text of a value of any integer kind.
func integerText(v any) string {
	r := reflect.ValueOf(v)
	if r.CanInt() {
		return strconv.FormatInt(r.Int(), 10)
	}
	return strconv.FormatUint(r.Uint(), 10)
}
