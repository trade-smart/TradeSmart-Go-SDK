package tradesmart

import (
	"context"
	"log/slog"
	"math"
	"time"
)

// silencePeriod is the silence that marks a connection dead: 2 x the heartbeat interval (contract section
// 9.5), saturated instead of overflowing.
func silencePeriod(interval time.Duration) time.Duration {
	if interval > math.MaxInt64/2 {
		return math.MaxInt64
	}
	return 2 * interval
}

// supervise is the supervisor goroutine, started by the first connect: it serves each connection
// (writes, heartbeats, liveness) and reconnects after a loss, until the stream closes or ends.
func (e *streamEngine) supervise(c *wsConn) {
	defer e.wg.Done()
	for c != nil {
		silent, lost := e.serve(c)
		if !lost || !e.lose(c, silent) {
			return
		}
		c = e.reconnect()
	}
}

// serve runs one CONNECTED period of c: it writes the queued frames, sends {"t":"h"} every heartbeat
// interval, and watches that some frame arrives within 2 x the interval. It returns when the connection is
// lost (lost; silent when it went quiet) or when the stream starts closing (not lost).
func (e *streamEngine) serve(c *wsConn) (silent, lost bool) {
	interval := e.cfg.HeartbeatInterval
	silence := silencePeriod(interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	live := time.NewTimer(silence)
	defer live.Stop()
	for {
		if err := e.flush(c); err != nil {
			return false, true
		}
		select {
		case <-e.stop.Done():
			return false, false
		case <-c.done:
			return false, true
		case <-c.wake:
		case <-ticker.C:
			if err := e.write(c, heartbeatFrame()); err != nil {
				return false, true
			}
		case <-live.C:
			idle := c.idle()
			if idle >= silence {
				return true, true
			}
			live.Reset(silence - idle)
		}
	}
}

// closedByServer is the log line of a normal close (1000) by the server: what it does to an older stream of a
// login.
const closedByServer = "WebSocket connection closed by the server (code 1000); reconnecting. " +
	"If this repeats, another stream is probably using this login: " +
	"TradeSmart keeps only the newest stream connection of a login"

// lose handles the loss of the current connection c: RECONNECTING, the budget refilled when the
// connection held for 2 x the heartbeat interval, and c dropped. It reports false when the stream is
// closing instead.
func (e *streamEngine) lose(c *wsConn, silent bool) bool {
	silence := silencePeriod(e.cfg.HeartbeatInterval)
	e.mu.Lock()
	if e.closing || e.conn != c {
		e.mu.Unlock()
		return false
	}
	if time.Since(e.connectedAt) >= silence {
		e.attempts = 0 // only a connection that held refills the budget
	}
	e.conn = nil
	e.machine.transition(StreamStateReconnecting)
	e.mu.Unlock()
	e.abort(c) // waits for the reader, so c.normal is final: a failed write may be noticed before the close
	if silent {
		e.log.log(context.Background(), logStream, slog.LevelWarn,
			safe("No WebSocket message for "+secondsText(silence)+"s; reconnecting"))
	} else if c.normal.Load() {
		e.log.log(context.Background(), logStream, slog.LevelWarn, safe(closedByServer))
	} else {
		e.log.log(context.Background(), logStream, slog.LevelWarn, safe("WebSocket connection lost; reconnecting"))
	}
	return true
}
