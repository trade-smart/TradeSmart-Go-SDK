package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"
)

// reconnectDelay is the delay slept before 0-based reconnect attempt (contract section 9.5):
// min(cap, base * 2^attempt) * (0.5 + U/2), U uniform in [0, 1). jitter(n) returns a uniform value in [0, n);
// the result lies in [ceiling/2, ceiling). The doubling saturates at the cap, never overflowing.
func reconnectDelay(attempt int, base, capDelay time.Duration, jitter func(n int64) int64) time.Duration {
	ceiling := min(base, capDelay)
	for i := 0; i < attempt && ceiling < capDelay; i++ {
		if ceiling > capDelay/2 {
			ceiling = capDelay
			break
		}
		ceiling *= 2
	}
	half := ceiling / 2
	if spread := int64(ceiling - half); spread > 0 {
		return half + time.Duration(jitter(spread))
	}
	return half
}

// reconnect runs after a lost connection: the back-off before each attempt, the token check, then open,
// authenticate and replay (contract section 9.5). It returns the new connection, or nil when the stream is
// closing or has ended (an exhausted budget, an expired token or a rejected acknowledgement end it with the
// terminal error). Transport errors and acknowledgement timeouts are failed attempts.
func (e *streamEngine) reconnect() *wsConn {
	for {
		if limit := e.cfg.ReconnectMaxAttempts; limit != nil && e.attempts >= *limit {
			e.terminate(networkError("reconnect attempts exhausted"))
			return nil
		}
		timer := time.NewTimer(reconnectDelay(e.attempts, e.cfg.ReconnectBackoffBase, e.cfg.ReconnectBackoffCap, e.jitter))
		select {
		case <-timer.C:
		case <-e.stop.Done():
			timer.Stop()
			return nil
		}
		if err := e.checkExpiry(); err != nil {
			e.terminate(err)
			return nil
		}
		e.attempts++
		c, err := e.openAndAuthenticate(e.stop, false)
		if err == nil {
			err = e.activate(c, true)
		}
		switch {
		case err == nil:
			return c
		case isStreamClosed(err):
			return nil
		case isTransportFailure(err):
			e.log.log(context.Background(), logStream, slog.LevelWarn,
				safe("Reconnect attempt "+strconv.Itoa(e.attempts)+" failed: "+err.Error()))
		default:
			e.terminate(err)
			return nil
		}
	}
}

// isTransportFailure reports whether err is a *NetworkError or *RequestTimeoutError: a failed reconnect
// attempt, not the end of the stream.
func isTransportFailure(err error) bool {
	var transport *TransportError
	return errors.As(err, &transport)
}
