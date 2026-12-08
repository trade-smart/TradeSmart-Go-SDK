package tradesmarttest

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

// The broker's REST side: POST {base}/{Endpoint} with a jData body, and GET /{EXCH}_symbols.txt.zip (the
// script master built from the added instruments).

// restPath is the path of the REST base URL; every endpoint is a POST to restPath + "/" + endpoint.
const restPath = "/NorenWClientAPIv2"

// zipSuffix ends the path of a script master.
const zipSuffix = "_symbols.txt.zip"

const (
	noData         = `Error Occurred : 5 "no data"`
	sessionExpired = "Session Expired :  Invalid Session Key" // documented text (two spaces)
	// maxBody is the largest request body the broker reads.
	maxBody = 1 << 20
)

// scriptMasterColumns are the script-master columns (the layout the SDK's instrument helpers read) and the
// instrument-row key of each; the BFO file names StrikePrice Strike.
var scriptMasterColumns = [][2]string{
	{"Exchange", "exch"}, {"Token", "token"}, {"LotSize", "ls"}, {"Symbol", "symname"},
	{"TradingSymbol", "tsym"}, {"Expiry", "exd"}, {"Instrument", "instname"}, {"OptionType", "optt"},
	{"StrikePrice", "strprc"}, {"TickSize", "ti"},
}

// exchanges are the exchange codes a script master is served for.
var exchanges = []string{"NSE", "NFO", "CDS", "MCX", "BSE", "BFO", "BCD"}

// reply is one HTTP answer; cut means "reset the connection instead of answering", hold "keep the request
// unanswered until the client gives up (or the broker closes), then reset the connection".
type reply struct {
	status      int
	contentType string
	body        []byte
	header      map[string]string
	cut         bool
	hold        bool
}

// jsonReply is body as JSON with this status.
func jsonReply(body any, status int) reply {
	data, err := json.Marshal(body)
	if err != nil {
		return reply{status: http.StatusInternalServerError, contentType: "text/plain", body: []byte("bad reply")}
	}
	return reply{status: status, contentType: "application/json", body: data}
}

// ok is body as JSON with HTTP 200.
func ok(body any) reply { return jsonReply(body, http.StatusOK) }

// notOKReply is a Not_Ok reply with this status.
func notOKReply(message string, now time.Time, status int) reply {
	return jsonReply(notOK(message, now), status)
}

// gatewayPage is an HTML error page, as a gateway or proxy sends it (not JSON).
func gatewayPage(status int, title string) reply {
	return reply{status: status, contentType: "text/html",
		body: []byte("<html><body><h1>" + title + "</h1></body></html>")}
}

// rest serves the broker's HTTP requests.
type rest struct {
	s      *state
	routes map[string]func(map[string]any, time.Time) reply
	// closing is closed when the broker closes: a held request (DrillTimeoutAfterSend) stops waiting.
	closing   chan struct{}
	closeOnce sync.Once
}

// rest is the HTTP handler of the broker's server.
var _ http.Handler = (*rest)(nil)

func newRest(s *state) *rest {
	r := &rest{s: s, closing: make(chan struct{})}
	r.routes = map[string]func(map[string]any, time.Time) reply{
		"GenAcsTok": r.genAcsTok, "UserDetails": r.userDetails, "Limits": r.limits, "Holdings": r.holdings,
		"PositionBook": r.positions, "OrderBook": r.orderBook, "SingleOrdHist": r.orderHistory,
		"TradeBook": r.tradeBook, "PlaceOrder": r.place, "ModifyOrder": r.modify, "CancelOrder": r.cancel,
		"ExitSNOOrder": r.exit, "PlaceGTTOrder": r.placeGtt, "ModifyGTTOrder": r.modifyGtt,
		"CancelGTTOrder": r.cancelGtt, "PlaceOCOOrder": r.placeOco, "ModifyOCOOrder": r.modifyOco,
		"CancelOCOOrder": r.cancelOco, "GetPendingGTTOrder": r.pendingGtts, "GetTrgOi": r.triggeredGtts,
		"GetEnabledGTTs": r.enabledGtts, "GetQuotes": r.quote, "SearchScrip": r.search,
		"GetSecurityInfo": r.securityInfo, "GetOptionChain": r.optionChain, "TPSeries": r.tpSeries,
		"EODChartData": r.eod,
	}
	return r
}

// ServeHTTP answers one request.
func (r *rest) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	var out reply
	switch {
	case req.Method == http.MethodPost && strings.HasPrefix(path, restPath+"/"):
		endpoint := strings.TrimPrefix(path, restPath+"/")
		if r.s.takeDrillIf(endpoint, drillConnectError) {
			cutConnection(w) // before the body is read: nothing recorded, nothing applied
			return
		}
		body, err := io.ReadAll(io.LimitReader(req.Body, maxBody))
		if err != nil {
			cutConnection(w)
			return
		}
		out = r.rest(endpoint, body)
	case req.Method == http.MethodGet && strings.HasSuffix(path, zipSuffix) && len(path) > len(zipSuffix)+1:
		out = r.scriptMaster(strings.TrimSuffix(strings.TrimPrefix(path, "/"), zipSuffix))
	default:
		out = reply{status: http.StatusNotFound, contentType: "text/plain", body: []byte("Not Found")}
	}
	if out.hold {
		select { // the client's read timeout ends its request; Close ends the wait too
		case <-req.Context().Done():
		case <-r.closing:
		}
		cutConnection(w)
		return
	}
	if out.cut {
		cutConnection(w)
		return
	}
	w.Header().Set("Content-Type", out.contentType)
	for key, value := range out.header {
		w.Header().Set(key, value)
	}
	w.WriteHeader(out.status)
	_, _ = w.Write(out.body)
}

// cutConnection resets the connection without an answer (a reset, not a graceful close).
func cutConnection(w http.ResponseWriter) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		return
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	_ = conn.Close()
}

// rest answers one REST call: the drill armed for it, else its route.
func (r *rest) rest(endpoint string, body []byte) reply {
	now := time.Now()
	payload, decoded := decodeJData(body)
	if !decoded { // the SDK never sends this; an armed drill stays armed
		r.s.record(endpoint, map[string]any{})
		return notOKReply("Invalid Input : jData is not a JSON object", now, http.StatusOK)
	}
	drill, armed := r.s.takeDrill(endpoint)
	r.s.record(endpoint, payload)
	if !armed {
		return r.dispatch(endpoint, payload, now)
	}
	switch drill.kind {
	case drillTimeoutAfterSend:
		r.dispatch(endpoint, payload, now) // the call takes effect; the reply never comes
		return reply{hold: true}
	case drillReject:
		message := drill.message
		if message == "" {
			message = "Rejected by OfflineBroker"
		}
		return notOKReply(message, now, http.StatusOK)
	case drillRateLimit:
		out := notOKReply("Too many requests", now, http.StatusTooManyRequests)
		if drill.retryAfter != nil {
			out.header = map[string]string{"Retry-After": retryAfterSeconds(*drill.retryAfter)}
		}
		return out
	case drillServerError:
		if drill.json {
			return notOKReply("Internal Server Error", now, drill.status)
		}
		return gatewayPage(drill.status, strconv.Itoa(drill.status)+" "+http.StatusText(drill.status))
	case drillBadBody:
		return gatewayPage(http.StatusOK, "502 Bad Gateway")
	default: // drillSessionExpired (a connect error never gets here)
		return notOKReply(sessionExpired, now, http.StatusUnauthorized)
	}
}

// dispatch answers a call by the reply the test set for its endpoint, else its route.
func (r *rest) dispatch(endpoint string, payload map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	fixed, set := r.s.replies[endpoint]
	r.s.mu.Unlock()
	if set {
		return reply{status: http.StatusOK, contentType: "application/json", body: slices.Clone(fixed)}
	}
	route, known := r.routes[endpoint]
	if !known {
		return notOKReply("OfflineBroker does not model "+endpoint+"; set a reply with broker.SetReply(...)", now,
			http.StatusOK)
	}
	return route(payload, now)
}

// rows is a book reply: the rows, or the documented "no data" Not_Ok when empty.
func rows(list []map[string]any, now time.Time) reply {
	if len(list) == 0 {
		return notOKReply(noData, now, http.StatusOK)
	}
	return ok(list)
}

// invalidInput is the Not_Ok of an unusable request.
func invalidInput(err error, now time.Time) reply {
	return notOKReply("Invalid Input : "+unwrapInvalid(err), now, http.StatusOK)
}

// ---- login and account ----

// randomHex is n random bytes as hex.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// syntheticToken is a new synthetic access token.
func syntheticToken() string { return "offline-token-" + randomHex(16) }

// nextExpiry is the first 06:00 IST strictly after t (the normal expiry of a login, contract section 6.3).
func nextExpiry(t time.Time) time.Time {
	at := t.In(ist)
	expiry := time.Date(at.Year(), at.Month(), at.Day(), 6, 0, 0, 0, ist)
	if !expiry.After(at) {
		expiry = expiry.AddDate(0, 0, 1)
	}
	return expiry
}

func (r *rest) genAcsTok(_ map[string]any, now time.Time) reply {
	uid := r.s.clientID
	r.s.mu.Lock()
	uname := "Offline User"
	if v, set := r.s.user["uname"]; set {
		uname = text(v)
	}
	r.s.mu.Unlock()
	token := syntheticToken()
	return ok(map[string]any{
		"USERID": uid, "access_token": token, "expires_in": epochText(nextExpiry(now)),
		"refresh_token": "offline-refresh-" + randomHex(16), "scope": "0", "actid": uid, "uname": uname,
		"prarr": []any{}, "exch_prd": []any{}, "stat": "Ok", "susertoken": token, "uid": uid, "brnchid": "HO",
		"totp_set": "1", "orarr": []any{}, "exarr": exchanges, "values": []any{}, "mws": map[string]any{},
		"brkname": "OFFLINE", "lastaccesstime": epochText(now), "lastpwdtime": "0",
	})
}

func (r *rest) userDetails(_ map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return ok(userDetails(r.s.clientID, r.s.user, now))
}

func (r *rest) limits(_ map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return ok(limitsReply(r.s.funds, now))
}

func (r *rest) holdings(_ map[string]any, _ time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	out := []map[string]any{} // empty: [] (observed live)
	for _, row := range r.s.holdings {
		out = append(out, holdingRow(row))
	}
	return ok(out)
}

func (r *rest) positions(_ map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return rows(r.s.positions, now)
}

// ---- orders ----

func (r *rest) orderBook(_ map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var out []map[string]any
	for i := len(r.s.orders) - 1; i >= 0; i-- { // newest first
		out = append(out, orderBookRow(r.s.orders[i]))
	}
	return rows(out, now)
}

func (r *rest) orderHistory(payload map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var out []map[string]any
	if order := r.s.find(text(payload["norenordno"])); order != nil {
		out = order.History
	}
	return rows(out, now)
}

func (r *rest) tradeBook(_ map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return rows(r.s.trades, now)
}

func (r *rest) place(payload map[string]any, now time.Time) reply {
	order, err := r.s.place(payload)
	if err != nil {
		return invalidInput(err, now)
	}
	return ok(placeAck(order.ID, now))
}

func (r *rest) modify(payload map[string]any, now time.Time) reply {
	accepted, result, err := r.s.modify(payload)
	switch {
	case err != nil:
		return invalidInput(err, now)
	case !accepted:
		return notOKReply(result, now, http.StatusOK)
	}
	return ok(orderAck(result, now))
}

func (r *rest) cancel(payload map[string]any, now time.Time) reply {
	accepted, result := r.s.closeRequest(text(payload["norenordno"]), false)
	if !accepted {
		return notOKReply(result, now, http.StatusOK)
	}
	return ok(orderAck(result, now))
}

func (r *rest) exit(payload map[string]any, now time.Time) reply {
	accepted, result := r.s.closeRequest(text(payload["norenordno"]), true)
	if !accepted {
		return notOKReply(result, now, http.StatusOK)
	}
	return ok(exitAck(now))
}

// ---- GTT and OCO ----

func (r *rest) placeGtt(payload map[string]any, now time.Time) reply {
	alertID, err := r.s.placeGtt(payload)
	if err != nil {
		return invalidInput(err, now)
	}
	return ok(gttAck("Oi created", alertID, now))
}

func (r *rest) modifyGtt(payload map[string]any, now time.Time) reply {
	accepted, result, err := r.s.modifyGtt(payload)
	switch {
	case err != nil:
		return invalidInput(err, now)
	case !accepted:
		return notOKReply(result, now, http.StatusOK)
	}
	return ok(gttAck("Oi replaced", result, now))
}

func (r *rest) cancelGtt(payload map[string]any, now time.Time) reply {
	accepted, result := r.s.cancelGtt(text(payload["al_id"]))
	if !accepted {
		return notOKReply(result, now, http.StatusOK)
	}
	return ok(gttAck("OI deleted", result, now)) // the cancel word of the test environment
}

func (r *rest) placeOco(payload map[string]any, now time.Time) reply {
	alertID, err := r.s.placeOco(payload)
	if err != nil {
		return invalidInput(err, now)
	}
	return ok(gttAck("OI created", alertID, now))
}

func (r *rest) modifyOco(payload map[string]any, now time.Time) reply {
	accepted, err := r.s.modifyOco(payload)
	if err != nil {
		return invalidInput(err, now)
	}
	word := "OI replaced"
	if !accepted {
		word = "Invalid Oi" // the observed answer: an al_id and no emsg
	}
	return ok(gttAck(word, text(payload["al_id"]), now))
}

func (r *rest) cancelOco(payload map[string]any, now time.Time) reply {
	alertID := text(payload["al_id"])
	word := "OI deleted"
	if !r.s.cancelOco(alertID) {
		word = "Invalid Oi"
	}
	return ok(gttAck(word, alertID, now))
}

// alertRows builds the rows of alerts with build (lock held).
func (r *rest) alertRows(list []*alert, build func(*alert, string, map[string]any) map[string]any) []map[string]any {
	var out []map[string]any
	for _, a := range list {
		out = append(out, build(a, r.s.clientID, r.s.findInstrument(text(a.fields["exch"]), text(a.fields["tsym"]))))
	}
	return out
}

func (r *rest) pendingGtts(_ map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return rows(r.alertRows(r.s.pending, gttRow), now)
}

func (r *rest) triggeredGtts(_ map[string]any, now time.Time) reply {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return rows(r.alertRows(r.s.triggered, triggeredGttRow), now)
}

func (r *rest) enabledGtts(_ map[string]any, now time.Time) reply { return ok(enabledGtts(now)) }

// ---- market data ----

func (r *rest) quote(payload map[string]any, now time.Time) reply {
	key := instrumentKey{text(payload["exch"]), text(payload["token"])}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	fields, set := r.s.quotes[key]
	if !set {
		return notOKReply(noData, now, http.StatusOK)
	}
	return ok(quoteReply(key.exchange, key.token, r.s.instruments[key], fields, now))
}

func (r *rest) search(payload map[string]any, now time.Time) reply {
	needle := strings.ToLower(text(payload["stext"]))
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var matches []any
	for _, key := range r.s.instOrder {
		if row := r.s.instruments[key]; strings.Contains(strings.ToLower(text(row["tsym"])), needle) {
			matches = append(matches, maps.Clone(row))
		}
	}
	if len(matches) == 0 {
		return notOKReply("No Data :   ", now, http.StatusNotFound) // documented: no match is HTTP 404
	}
	return ok(map[string]any{"stat": "Ok", "values": matches})
}

func (r *rest) securityInfo(payload map[string]any, now time.Time) reply {
	key := instrumentKey{text(payload["exch"]), text(payload["token"])}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	row, known := r.s.instruments[key]
	if !known {
		return notOKReply("Invalid Input :  Invalid Scrip token/exch", now, http.StatusBadRequest)
	}
	return ok(securityInfo(row, now))
}

// optionChain answers cnt strikes below the mid strike and cnt at or above it, CE and PE, of the underlying
// and expiry of tsym.
func (r *rest) optionChain(payload map[string]any, now time.Time) reply {
	exchange := text(payload["exch"])
	mid, errMid := decimal.NewFromString(strings.TrimSpace(text(payload["strprc"])))
	count, errCount := strconv.Atoi(strings.TrimSpace(text(payload["cnt"])))
	if errMid != nil || errCount != nil {
		return notOKReply("Invalid Input : strprc and cnt must be numbers", now, http.StatusOK)
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	anchor := r.s.findInstrument(exchange, text(payload["tsym"]))
	if anchor == nil {
		return notOKReply(noData, now, http.StatusOK)
	}
	type option struct {
		strike decimal.Decimal
		row    map[string]any
	}
	var options []option
	for _, key := range r.s.instOrder {
		row := r.s.instruments[key]
		optt := text(row["optt"])
		if key.exchange != exchange || (optt != "CE" && optt != "PE") || row["symname"] != anchor["symname"] ||
			row["exd"] != anchor["exd"] {
			continue
		}
		strike, err := decimal.NewFromString(text(row["strprc"]))
		if err != nil {
			continue
		}
		options = append(options, option{strike, row})
	}
	var strikes []decimal.Decimal
	for _, o := range options {
		if !slices.ContainsFunc(strikes, o.strike.Equal) {
			strikes = append(strikes, o.strike)
		}
	}
	sort.Slice(strikes, func(i, j int) bool { return strikes[i].LessThan(strikes[j]) })
	count = max(count, 0)
	var below, above []decimal.Decimal
	for _, strike := range strikes {
		if strike.LessThan(mid) {
			below = append(below, strike)
		} else {
			above = append(above, strike)
		}
	}
	chosen := slices.Concat(below[max(len(below)-count, 0):], above[:min(count, len(above))])
	var picked []option
	for _, o := range options {
		if slices.ContainsFunc(chosen, o.strike.Equal) {
			picked = append(picked, o)
		}
	}
	sort.SliceStable(picked, func(i, j int) bool {
		if c := picked[i].strike.Cmp(picked[j].strike); c != 0 {
			return c < 0
		}
		return text(picked[i].row["optt"]) < text(picked[j].row["optt"])
	})
	if len(picked) == 0 {
		return notOKReply(noData, now, http.StatusOK)
	}
	var values []any
	for _, o := range picked {
		values = append(values, optionChainRow(o.row))
	}
	return ok(map[string]any{"stat": "Ok", "values": values})
}

// bound is a range bound in epoch seconds; ok false when present and not a number.
func bound(v any) (seconds *int64, ok bool) {
	t := strings.TrimSpace(text(v))
	if t == "" {
		return nil, true
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return nil, false
	}
	return &n, true
}

// candleEpoch is a row's ssboe in epoch seconds, or nil when it has none (blank or 0).
func candleEpoch(row map[string]any) *int64 {
	d, err := number(row["ssboe"], "ssboe")
	if err != nil || d == nil || d.IsZero() {
		return nil
	}
	n := d.IntPart()
	return &n
}

// newestFirst returns the rows whose moment is within first..last (both included; nil is open), newest
// first; rows without a moment are kept, after the others, in order.
func newestFirst(list []map[string]any, first, last *int64, moment func(map[string]any) *int64) []map[string]any {
	type timed struct {
		at  int64
		row map[string]any
	}
	var dated []timed
	var undated []map[string]any
	for _, row := range list {
		at := moment(row)
		switch {
		case at == nil:
			undated = append(undated, row)
		case (first == nil || *at >= *first) && (last == nil || *at <= *last):
			dated = append(dated, timed{*at, row})
		}
	}
	sort.SliceStable(dated, func(i, j int) bool { return dated[i].at > dated[j].at })
	out := make([]map[string]any, 0, len(dated)+len(undated))
	for _, d := range dated {
		out = append(out, d.row)
	}
	return append(out, undated...)
}

// candlesOf is a copy of the candles set for an instrument (lock held).
func (r *rest) candlesOf(key instrumentKey) []map[string]any {
	var out []map[string]any
	for _, c := range r.s.candles[key] {
		out = append(out, maps.Clone(c))
	}
	return out
}

// tpSeries answers the candles from st to et (both included; all when absent), newest first.
func (r *rest) tpSeries(payload map[string]any, now time.Time) reply {
	start, okStart := bound(payload["st"])
	end, okEnd := bound(payload["et"])
	if !okStart || !okEnd {
		return notOKReply("Invalid Input : st and et must be epoch seconds", now, http.StatusOK)
	}
	r.s.mu.Lock()
	candles := r.candlesOf(instrumentKey{text(payload["exch"]), text(payload["token"])})
	r.s.mu.Unlock()
	var list []map[string]any
	for _, c := range candles {
		list = append(list, candleRow(c))
	}
	return rows(newestFirst(list, start, end, candleEpoch), now)
}

// istDay is the IST calendar day of epoch seconds, as the epoch seconds of 00:00 UTC of that day.
func istDay(seconds *int64) *int64 {
	if seconds == nil {
		return nil
	}
	y, m, d := time.Unix(*seconds, 0).In(ist).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix()
	return &day
}

// eod answers the daily candles of the IST days from to to (both included), newest first, each a
// JSON-encoded string as the API sends them.
func (r *rest) eod(payload map[string]any, now time.Time) reply {
	start, okStart := bound(payload["from"])
	end, okEnd := bound(payload["to"])
	if !okStart || !okEnd {
		return notOKReply("Invalid Input : from and to must be epoch seconds", now, http.StatusOK)
	}
	exchange, symbol, _ := strings.Cut(text(payload["sym"]), ":")
	r.s.mu.Lock()
	instrument := r.s.findInstrument(exchange, symbol)
	var candles []map[string]any
	if instrument != nil {
		candles = r.candlesOf(instrumentKey{exchange, text(instrument["token"])})
	}
	r.s.mu.Unlock()
	if instrument == nil {
		return ok([]any{}) // documented: no data is an empty list
	}
	var records []map[string]any
	for _, c := range candles {
		records = append(records, eodRecord(c))
	}
	out := []any{}
	for _, record := range newestFirst(records, istDay(start), istDay(end), candleEpoch) {
		data, err := json.Marshal(record)
		if err != nil {
			continue
		}
		out = append(out, string(data))
	}
	return ok(out)
}

// ---- script master ----

// scriptMaster is the zipped script master of an exchange, built from the added instruments.
func (r *rest) scriptMaster(code string) reply {
	if !slices.Contains(exchanges, code) {
		return reply{status: http.StatusNotFound, contentType: "text/plain", body: []byte("Not Found")}
	}
	header := make([]string, len(scriptMasterColumns))
	for i, column := range scriptMasterColumns {
		header[i] = column[0]
		if code == "BFO" && column[0] == "StrikePrice" { // production BFO names the strike column Strike
			header[i] = "Strike"
		}
	}
	var csvText bytes.Buffer
	writer := csv.NewWriter(&csvText)
	_ = writer.Write(header)
	r.s.mu.Lock()
	for _, key := range r.s.instOrder {
		if key.exchange != code {
			continue
		}
		row := r.s.instruments[key]
		record := make([]string, len(scriptMasterColumns))
		for i, column := range scriptMasterColumns {
			record[i] = text(row[column[1]])
		}
		_ = writer.Write(record)
	}
	r.s.mu.Unlock()
	writer.Flush()
	var archive bytes.Buffer
	zipped := zip.NewWriter(&archive)
	member, err := zipped.Create(code + "_symbols.txt")
	if err == nil {
		_, err = member.Write(csvText.Bytes())
	}
	if err == nil {
		err = zipped.Close()
	}
	if err != nil {
		return reply{status: http.StatusInternalServerError, contentType: "text/plain", body: []byte("zip failed")}
	}
	return reply{status: http.StatusOK, contentType: "application/zip", body: archive.Bytes()}
}

// retryAfterSeconds is a Retry-After value: whole delta-seconds, rounded up (500 ms is "1"; never below 0).
func retryAfterSeconds(d time.Duration) string {
	seconds := max((d+time.Second-1)/time.Second, 0)
	return strconv.FormatInt(int64(seconds), 10)
}

// stop ends every held request (the broker is closing).
func (r *rest) stop() { r.closeOnce.Do(func() { close(r.closing) }) }
