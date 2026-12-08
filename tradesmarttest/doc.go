// Package tradesmarttest is the offline broker (contract section 16): a local TradeSmart server that the SDK's
// real clients talk to, so strategy code can be tested with no account, keys, network or market hours.
//
// An OfflineBroker is a small HTTP server on 127.0.0.1 (a free port). Its clients are real *tradesmart.TradeSmart
// clients pointed at it and already logged in:
//
//	broker := tradesmarttest.NewOfflineBrokerForTest(t, "")
//	client, err := broker.Client(nil)
//
// The broker never fills, prices or rejects by itself: the test drives every order (Accept, Fill, Trigger,
// Cancel, Reject, TriggerGtt), sets the market and account data (AddInstrument, SetQuote, SetCandles,
// SetFunds, SetHoldings, SetPositions, SetUser, SetReply) and arms failures with FailNext. Orders(),
// Requests() show what the strategy sent (secrets masked).
//
// The same server is the stream endpoint: Stream builds a real *tradesmart.TradeSmartStream (not started)
// that gets an order update (om) after every order change and a position update (pm) after each fill once
// subscribed, the touchline and depth feeds Tick pushes, and live option chains over the broker's script
// master. DropStream, RefuseStreamLogin, SilenceStream and ResumeStream drill the reconnect, a refused login
// and heartbeat silence. Close stops the streams Stream built, then the server, and deletes the folder.
//
// Reads keep the production retry count with a back-off of about 1 ms, so a retried drill costs no real time
// (DrillTimeoutAfterSend still waits for the client's ReadTimeout, and SilenceStream about 1 s); orders are
// never retried; the client-side order rate limit (10 a second, 600 a minute, counting places, modifies,
// cancels and exits, waits capped at 1 s) still applies. GTTs fire only when the test calls TriggerGtt;
// OCO alerts are never triggered (no fired OCO has been observed, so its rows and orders would be invented).
//
// Everything stays on the machine: the server listens on 127.0.0.1 only, and the script masters the clients
// download go to a private folder that Close deletes.
package tradesmarttest
