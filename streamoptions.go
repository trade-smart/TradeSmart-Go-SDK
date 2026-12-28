package tradesmart

import "log/slog"

// StreamOptions are the optional settings of a TradeSmartStream: its configuration, its logger and its
// handlers. The zero value (or a nil *StreamOptions) is DefaultConfig, no logging and no handlers.
//
// The handlers run one at a time on the stream's own dispatch goroutine, in the order messages and events
// arrive, never on the goroutine that reads the connection: a slow or blocked handler never delays reading,
// heartbeats or reconnects. For each message, OnMessage runs first, then the handler of its kind. A handler
// may call SubscribeTouchline and the other subscription methods, Stop and Close (both return at once inside
// a handler); Run and a range loop over Messages are refused there. A handler that panics is recovered: the
// panic is logged at ERROR (its type only) and passed to OnError, and the stream goes on. From the moment
// Stop is called no further message reaches OnMessage, OnTouchline, OnDepth, OnOrderUpdate or OnPosition;
// OnStateChange, OnDisconnect and OnError still run.
type StreamOptions struct {
	// Config is the stream configuration (WsURL, timeouts, heartbeat, reconnect, StreamBacklogLimit); nil
	// means DefaultConfig, or the client's configuration with StreamFromClient. The stream keeps a copy.
	Config *ClientConfig
	// Logger receives the stream's log records (logger tradesmart.stream); nil discards them, or uses the
	// client's logger with StreamFromClient.
	Logger *slog.Logger

	// OnTouchline gets each touchline message: a *TouchlineAck (tk) or a *TouchlineFeed (tf).
	OnTouchline func(StreamMessage)
	// OnDepth gets each depth message: a *DepthAck (dk) or a *DepthFeed (df).
	OnDepth func(StreamMessage)
	// OnOrderUpdate gets each order update (om).
	OnOrderUpdate func(*OrderUpdate)
	// OnPosition gets each position message: a *PositionAck (pk) or a *PositionUpdate (pm).
	OnPosition func(StreamMessage)
	// OnConnect runs each time the stream is CONNECTED (after the first connect and after each reconnect).
	// Every subscription made so far has been sent by then: subscribing again here would send it twice.
	OnConnect func()
	// OnDisconnect runs once each time CONNECTED is left, paired with an earlier OnConnect; never after a
	// failed first connect.
	OnDisconnect func()
	// OnError gets the terminal error that ended the stream (after the messages received before it) and
	// every handler panic. A panic in OnError is only logged.
	OnError func(error)
	// OnMessage gets every message, before the handler of its kind.
	OnMessage func(StreamMessage)
	// OnReconnect runs right after OnConnect each time the stream is CONNECTED again after a reconnect.
	OnReconnect func()
	// OnStateChange gets each state change once. A panic in it is only logged.
	OnStateChange func(StreamState)
}

// hasMessageHandlers reports whether a handler takes messages (so messages are kept for the dispatcher).
func (o *StreamOptions) hasMessageHandlers() bool {
	return o.OnMessage != nil || o.OnTouchline != nil || o.OnDepth != nil || o.OnOrderUpdate != nil ||
		o.OnPosition != nil
}
