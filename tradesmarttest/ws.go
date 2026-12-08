package tradesmarttest

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

// The broker's stream endpoint: WebSocket connections accepted on the broker's own server (wsPath), each
// with its subscriptions and one ordered outgoing queue, so everything sent to a connection arrives in the
// order it was queued. State events (om, pm, tf, df) are queued by the state while its lock is held, so they
// reach every connection in the order the changes were made. Lock order: state.mu, then streamServer.mu,
// then streamConn.mu; nothing is written to a socket while a lock is held.

// maxStreamFrame is the largest frame the broker reads from a client.
const maxStreamFrame = 1 << 20

// streamServer serves the stream connections of one broker.
type streamServer struct {
	s *state

	mu     sync.Mutex
	conns  map[*streamConn]struct{}
	closed bool
	// wg counts the connection handlers still running.
	wg sync.WaitGroup

	// refuseLogin answers the next connect with s="Not_Ok"; silenced stops the heartbeat answers.
	refuseLogin atomic.Bool
	silenced    atomic.Bool
}

// streamServer is the handler of the stream path.
var _ http.Handler = (*streamServer)(nil)

func newStreamServer(s *state) *streamServer {
	return &streamServer{s: s, conns: map[*streamConn]struct{}{}}
}

// streamConn is one client connection.
type streamConn struct {
	ws *websocket.Conn

	mu                sync.Mutex
	touchline, depth  map[string]bool
	orders, positions bool
	queue             [][]byte
	// wake has room for one signal: something was queued.
	wake chan struct{}
}

// sendLocked queues data for the connection (c.mu held).
func (c *streamConn) sendLocked(data []byte) {
	c.queue = append(c.queue, data)
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// send queues message for the connection.
func (c *streamConn) send(message map[string]any) {
	data, err := json.Marshal(message)
	if err != nil {
		return // the broker's own messages always encode
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sendLocked(data)
}

// wantsLocked reports whether a state event goes to this connection (c.mu held).
func (c *streamConn) wantsLocked(event map[string]any) bool {
	switch event["t"] {
	case "om":
		return c.orders
	case "pm":
		return c.positions
	case "tf":
		return c.touchline[text(event["e"])+"|"+text(event["tk"])]
	case "df":
		return c.depth[text(event["e"])+"|"+text(event["tk"])]
	}
	return false
}

// write sends the queued messages until ctx ends or a write fails (then the connection is cut).
func (c *streamConn) write(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		}
		c.mu.Lock()
		batch := c.queue
		c.queue = nil
		c.mu.Unlock()
		for _, data := range batch {
			if err := c.ws.Write(ctx, websocket.MessageText, data); err != nil {
				_ = c.ws.CloseNow()
				return
			}
		}
	}
}

// ServeHTTP accepts one stream connection and serves it until it ends or the server closes.
func (srv *streamServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	srv.mu.Lock()
	if srv.closed {
		srv.mu.Unlock()
		http.Error(w, "the offline broker is closed", http.StatusServiceUnavailable)
		return
	}
	srv.wg.Add(1)
	srv.mu.Unlock()
	defer srv.wg.Done()

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // Accept has answered the request
	}
	ws.SetReadLimit(maxStreamFrame)
	c := &streamConn{ws: ws, touchline: map[string]bool{}, depth: map[string]bool{}, wake: make(chan struct{}, 1)}
	if !srv.add(c) {
		_ = ws.CloseNow()
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	written := make(chan struct{})
	go func() {
		defer close(written)
		c.write(ctx)
	}()
	defer func() {
		srv.remove(c)
		cancel()
		<-written
		_ = ws.CloseNow()
	}()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return // closed by the client, cut by DropStream or Close, or broken
		}
		var message map[string]any
		if json.Unmarshal(data, &message) != nil {
			continue // not a JSON object: ignored
		}
		srv.reply(c, message)
	}
}

// add registers c; false when the server has closed meanwhile.
func (srv *streamServer) add(c *streamConn) bool {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.closed {
		return false
	}
	srv.conns[c] = struct{}{}
	return true
}

// remove forgets c.
func (srv *streamServer) remove(c *streamConn) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	delete(srv.conns, c)
}

// push queues a state event for every connection subscribed to it; it never blocks (called with state.mu held).
func (srv *streamServer) push(event map[string]any) {
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for c := range srv.conns {
		c.mu.Lock()
		if c.wantsLocked(event) {
			c.sendLocked(data)
		}
		c.mu.Unlock()
	}
}

// dropAll cuts every open connection at once, with no closing handshake; the clients reconnect.
func (srv *streamServer) dropAll() {
	srv.mu.Lock()
	conns := make([]*streamConn, 0, len(srv.conns))
	for c := range srv.conns {
		conns = append(conns, c)
	}
	srv.mu.Unlock()
	for _, c := range conns {
		_ = c.ws.CloseNow()
	}
}

// close refuses new connections, cuts the open ones and waits for their handlers. Idempotent.
func (srv *streamServer) close() {
	srv.mu.Lock()
	srv.closed = true
	srv.mu.Unlock()
	srv.dropAll()
	srv.wg.Wait()
}
