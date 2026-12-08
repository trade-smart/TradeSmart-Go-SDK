package tradesmarttest

import (
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// ErrInvalidInput is wrapped by every error of a broker method given an unusable value: an unknown field, a
// value that is not a number, an order in the wrong state, a closed broker.
var ErrInvalidInput = errors.New("tradesmarttest: invalid input")

// Synthetic app credentials, so LoginURL and GenerateSession work against the broker.
const (
	appKey    = "offline-app-key"
	secretKey = "offline-secret-key"
)

const (
	// noWait is the smallest back-off: retries and reconnects keep their count but never wait.
	noWait = time.Millisecond
	// heartbeat is how often the clients' streams send a heartbeat (a silence is found after twice as long).
	heartbeat = 500 * time.Millisecond
	// wsPath is the path of the stream URL.
	wsPath = "/NorenWSAPI/"
)

// OfflineBroker is an offline TradeSmart server for testing strategy code with the real SDK client
// (contract section 16). Create it with NewOfflineBroker or NewOfflineBrokerForTest and Close it when done.
// It is safe for use by several goroutines.
type OfflineBroker struct {
	s      *state
	rest   *rest
	ws     *streamServer
	token  string
	server *httptest.Server
	dir    string
	host   string

	mu      sync.Mutex
	closed  bool
	streams []*tradesmart.TradeSmartStream // built by Stream; Close stops them

	// done is closed when the first Close has finished; a later Close waits for it.
	done chan struct{}
	// folderMu guards folderErr: the first Close's folder removal error, retried by a later Close.
	folderMu  sync.Mutex
	folderErr error
	// removeDir deletes the private folder (removeFolder, retried on Windows); tests replace it.
	removeDir func(dir string) error
}

// NewOfflineBroker starts a broker for the account clientID ("" means "OFFLINE01") on 127.0.0.1 (a free
// port), with a new private script-master folder. Close stops it and deletes the folder.
func NewOfflineBroker(clientID string) (*OfflineBroker, error) {
	if clientID == "" {
		clientID = "OFFLINE01"
	}
	if strings.TrimSpace(clientID) != clientID || strings.ContainsAny(clientID, " \t\r\n") {
		return nil, invalid("the client id must not hold white space")
	}
	dir, err := os.MkdirTemp("", "tradesmart-offline-")
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}) // loopback only, a free port
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	s := newState(clientID)
	handler, stream := newRest(s), newStreamServer(s)
	s.emit = stream.push
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == wsPath {
			stream.ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Config.ReadHeaderTimeout = 10 * time.Second
	server.Start()
	return &OfflineBroker{s: s, rest: handler, ws: stream, token: syntheticToken(), server: server, dir: dir,
		host: listener.Addr().String(), done: make(chan struct{}), removeDir: removePrivateFolder}, nil
}

// NewOfflineBrokerForTest is NewOfflineBroker for one test: it fails t when the broker cannot start, and
// closes the broker when the test ends (t.Cleanup).
func NewOfflineBrokerForTest(t testing.TB, clientID string) *OfflineBroker {
	t.Helper()
	b, err := NewOfflineBroker(clientID)
	if err != nil {
		t.Fatalf("tradesmarttest: start the offline broker: %v", err)
		return nil
	}
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Errorf("tradesmarttest: close the offline broker: %v", err)
		}
	})
	return b
}

// isClosed reports whether Close was called.
func (b *OfflineBroker) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// Config returns a fresh configuration pointing at the broker: its REST, login, script-master and stream
// URLs, its private script-master folder, a back-off of 1 ms (reads keep their retry count but never wait)
// and a 0.5 s stream heartbeat. Change it (for example MaxRetries = 0 to see a read drill's error at once)
// and pass it to Client; the URLs must stay the broker's.
func (b *OfflineBroker) Config() *tradesmart.ClientConfig {
	cfg := tradesmart.DefaultConfig()
	cfg.BaseURL = b.server.URL + restPath
	cfg.AuthorizeURL = b.server.URL + "/authorize"
	cfg.ScriptMasterBaseURL = b.server.URL
	cfg.WsURL = "ws://" + b.host + wsPath
	cfg.InstrumentsDir = b.dir
	cfg.BackoffBase, cfg.BackoffCap = noWait, noWait
	cfg.ReconnectBackoffBase, cfg.ReconnectBackoffCap = noWait, noWait
	cfg.HeartbeatInterval = heartbeat
	return &cfg
}

// Client returns a real client of the broker, already logged in with the synthetic token Token(), set as text, and
// with synthetic app keys, so LoginURL and GenerateSession work too (a GenerateSession login has the normal 06:00
// IST expiry). The token is set as text because the public API cannot build a token with another expiry, so
// the client never expires it (a test run never meets 06:00 IST) and its AccessToken() returns nil: use Token()
// where a token is needed, for example for a stream. cfg nil means Config(); a cfg whose URLs are not the
// broker's is refused. Close the client when done.
func (b *OfflineBroker) Client(cfg *tradesmart.ClientConfig) (*tradesmart.TradeSmart, error) {
	if b.isClosed() {
		return nil, invalid("the offline broker is closed; create a new one")
	}
	if cfg == nil {
		cfg = b.Config()
	} else if err := b.checkURLs(cfg); err != nil {
		return nil, err
	}
	return tradesmart.New(b.s.clientID, &tradesmart.Options{
		AccessToken: tradesmart.NewSecret(b.token), AppKey: tradesmart.NewSecret(appKey), SecretKey: tradesmart.NewSecret(secretKey), Config: cfg,
	})
}

// checkURLs refuses a configuration whose URLs are not the broker's.
func (b *OfflineBroker) checkURLs(cfg *tradesmart.ClientConfig) error {
	own := b.Config()
	trim := func(s string) string { return strings.TrimRight(s, "/") }
	if trim(cfg.BaseURL) != trim(own.BaseURL) || trim(cfg.ScriptMasterBaseURL) != trim(own.ScriptMasterBaseURL) ||
		cfg.AuthorizeURL != own.AuthorizeURL || cfg.WsURL != own.WsURL {
		return invalid("the configuration's URLs must be the offline broker's (start from Config())")
	}
	return nil
}

// ClientID returns the client id of the offline account.
func (b *OfflineBroker) ClientID() string { return b.s.clientID }

// Token returns the synthetic access token text of the clients Client builds (a stream needs it). It is
// synthetic, valid only for this broker, which accepts any token.
func (b *OfflineBroker) Token() string { return b.token }

// ---- state set by the test ----

// AddInstrument adds (or replaces) an instrument; search, chains, quotes, security info and the script
// master serve it. The private folder's cached script master of its exchange is dropped, so the next read
// gets the new list.
func (b *OfflineBroker) AddInstrument(in Instrument) error {
	row, err := instrumentRow(in)
	if err != nil {
		return err
	}
	key := instrumentKey{in.Exchange, in.Token}
	b.s.mu.Lock()
	if _, known := b.s.instruments[key]; !known {
		b.s.instOrder = append(b.s.instOrder, key)
	}
	b.s.instruments[key] = row
	b.s.mu.Unlock()
	if slices.Contains(exchanges, in.Exchange) {
		cached := filepath.Join(b.dir, in.Exchange+"_symbols.txt")
		for _, path := range []string{cached, cached + ".checked"} {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// SetQuote sets quote fields of an instrument: the friendly names last_price, open, high, low, close,
// volume, oi, change_percent, bid, ask, bid_qty and ask_qty, or the API's wire keys. Values are text,
// decimal.Decimal or integers; an unknown name or a value that must be a number and is not is an error
// (nothing changes). Fields never set are 0.
func (b *OfflineBroker) SetQuote(exchange, token string, fields map[string]any) error {
	wire, err := quoteFields.check(fields)
	if err != nil {
		return err
	}
	key := instrumentKey{exchange, token}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	if b.s.quotes[key] == nil {
		b.s.quotes[key] = map[string]any{}
	}
	maps.Copy(b.s.quotes[key], wire)
	return nil
}

// SetCandles sets the candles HistoricalData (TPSeries) and DailyHistory (EODChartData) serve for an
// instrument: friendly names (open, high, low, close, volume, oi, vwap) or wire keys, and "time" as a
// time.Time (a daily candle's day is its own calendar day) or text. Replies are newest first and filtered to
// the requested range; candles without a time are kept, last. An unknown field or a value that is not a
// number is an error (nothing changes).
func (b *OfflineBroker) SetCandles(exchange, token string, candles []map[string]any) error {
	checked := make([]map[string]any, 0, len(candles))
	for _, candle := range candles {
		fields := maps.Clone(candle)
		stamp, hasTime := fields["time"]
		delete(fields, "time")
		wire, err := candleFields.check(fields)
		if err != nil {
			return err
		}
		if hasTime {
			switch stamp.(type) {
			case time.Time, string, nil:
				wire["time"] = stamp
			default:
				return invalid("candle time must be a time.Time or text, not %T", stamp)
			}
		}
		checked = append(checked, wire)
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.candles[instrumentKey{exchange, token}] = checked
	return nil
}

// SetFunds sets Limits fields (wire keys, e.g. "cash": "100000").
func (b *OfflineBroker) SetFunds(wire map[string]any) error {
	values, err := wireMap(wire)
	if err != nil {
		return err
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	maps.Copy(b.s.funds, values)
	return nil
}

// SetHoldings sets the Holdings records (wire keys).
func (b *OfflineBroker) SetHoldings(rows []map[string]any) error {
	var holdings []map[string]any
	for _, row := range rows {
		values, err := wireMap(row)
		if err != nil {
			return err
		}
		holdings = append(holdings, values)
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.holdings = holdings
	return nil
}

// SetPositions sets the starting positions (wire keys; at least exch, tsym and prd, a product name such as
// "MIS" or the API's code). A row with only netqty and netavgprc is carried forward as a buy or a sell.
// Quantities may be whole-number text ("10.0"); anything else is an error (nothing changes).
func (b *OfflineBroker) SetPositions(rows []map[string]any) error {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	positions, err := b.s.positionRows(rows)
	if err != nil {
		return err
	}
	b.s.positions = positions
	return nil
}

// SetUser sets UserDetails fields (wire keys).
func (b *OfflineBroker) SetUser(wire map[string]any) error {
	values, err := wireMap(wire)
	if err != nil {
		return err
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	maps.Copy(b.s.user, values)
	return nil
}

// SetReply answers every later call of endpoint with body (a JSON object or array), for the endpoints the
// broker does not model (PlaceMultiOrder, GetOrderMargin, the iceberg orders, ...) or to override one.
func (b *OfflineBroker) SetReply(endpoint string, body any) error {
	if strings.TrimSpace(endpoint) == "" {
		return invalid("the endpoint must not be empty")
	}
	data, err := json.Marshal(body)
	if err != nil {
		return invalid("the reply cannot be written as JSON")
	}
	if first := strings.TrimSpace(string(data)); !strings.HasPrefix(first, "{") && !strings.HasPrefix(first, "[") {
		return invalid("the reply must be a JSON object or array")
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.replies[endpoint] = data
	return nil
}

// ---- orders, driven by the test ----

// Accept moves a PENDING order to OPEN (TRIGGER_PENDING for a stop order).
func (b *OfflineBroker) Accept(orderID string) error {
	return b.s.transition(orderID, []string{"PENDING"}, "accept", "New", func(o *OfflineOrder) {
		o.Status = workingStatus(o.OrderType)
	})
}

// Reject rejects an open order with message as the reason.
func (b *OfflineBroker) Reject(orderID, message string) error {
	return b.s.transition(orderID, openStates, "reject", "Rejected", func(o *OfflineOrder) {
		o.Status, o.RejectReason = "REJECTED", message
	})
}

// Fill fills quantity of an open order (0 means all that is still open) at price; partial fills
// accumulate, and the order is COMPLETE once filled. Each fill adds a trade-book row and updates the
// position's net quantity and average (no funds change).
func (b *OfflineBroker) Fill(orderID string, price decimal.Decimal, quantity int64) error {
	return b.s.fill(orderID, price, quantity)
}

// Cancel cancels an open order, as the exchange would.
func (b *OfflineBroker) Cancel(orderID string) error {
	return b.s.transition(orderID, openStates, "cancel", "Canceled", func(o *OfflineOrder) {
		o.Status = "CANCELED"
	})
}

// Trigger moves a TRIGGER_PENDING order to OPEN.
func (b *OfflineBroker) Trigger(orderID string) error {
	return b.s.transition(orderID, []string{"TRIGGER_PENDING"}, "trigger", "New", func(o *OfflineOrder) {
		o.Status = "OPEN"
	})
}

// TriggerGtt fires a pending GTT: its order is placed as a new order would be (as DefaultPlace says, with
// add_ord_id = alertID) and the GTT is listed as triggered. It returns the new order id. A GTT never fires by
// itself; an OCO alert is never triggered (an error).
func (b *OfflineBroker) TriggerGtt(alertID string) (string, error) {
	return b.s.triggerGtt(alertID)
}

// FailNext arms d (DrillReject, ...) for the next call of endpoint; drills queue up per endpoint and each
// fires once.
func (b *OfflineBroker) FailNext(endpoint string, d Drill) error {
	if strings.TrimSpace(endpoint) == "" {
		return invalid("the endpoint must not be empty")
	}
	if d.kind == drillNone {
		return invalid("FailNext needs a drill made by a Drill function, such as DrillReject(\"...\")")
	}
	if d.kind == drillServerError && (d.status < 500 || d.status > 599) {
		return invalid("a server error drill needs a status from 500 to 599, got %d", d.status)
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.drills[endpoint] = append(b.s.drills[endpoint], d)
	return nil
}

// ---- read access and settings ----

// Orders returns the orders the strategy sent, oldest first (snapshots).
func (b *OfflineBroker) Orders() []OfflineOrder {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	out := make([]OfflineOrder, len(b.s.orders))
	for i, o := range b.s.orders {
		out[i] = snapshot(o)
	}
	return out
}

// Requests returns every REST call received, oldest first, secrets masked ("***"). Calls made at the same
// time are listed in the order they arrived.
func (b *OfflineBroker) Requests() []OfflineRequest {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	out := make([]OfflineRequest, len(b.s.requests))
	for i, r := range b.s.requests {
		out[i] = OfflineRequest{Endpoint: r.Endpoint, Payload: deepCopy(r.Payload)}
	}
	return out
}

// DefaultPlace returns how a new order is booked: "open" (the default: OPEN, or TRIGGER_PENDING for a stop
// order), "pending" (PENDING until Accept) or "reject" (REJECTED with DefaultRejectMessage).
func (b *OfflineBroker) DefaultPlace() string {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	return b.s.defaultPlace
}

// SetDefaultPlace sets how a new order is booked: "open", "pending" or "reject".
func (b *OfflineBroker) SetDefaultPlace(v string) error {
	if !slices.Contains(placeModes, v) {
		return invalid("default place must be open, pending or reject")
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.defaultPlace = v
	return nil
}

// DefaultRejectMessage returns the reason given to orders the "reject" mode rejects.
func (b *OfflineBroker) DefaultRejectMessage() string {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	return b.s.defaultRejectMessage
}

// SetDefaultRejectMessage sets the reason given to orders the "reject" mode rejects; it must not be blank.
func (b *OfflineBroker) SetDefaultRejectMessage(v string) error {
	if strings.TrimSpace(v) == "" {
		return invalid("the reject message must not be blank")
	}
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.defaultRejectMessage = v
	return nil
}
