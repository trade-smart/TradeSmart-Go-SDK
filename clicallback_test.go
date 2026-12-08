package tradesmart

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// callbackConn is one raw keep-alive connection to the callback server.
type callbackConn struct {
	conn net.Conn
	r    *bufio.Reader
}

func dialCallback(t *testing.T, addr string) *callbackConn {
	t.Helper()
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(context.Background(), "tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &callbackConn{conn: conn, r: bufio.NewReader(conn)}
}

// ask sends GET path (keep-alive) and reads the answer's status within d; err is the read error.
func (c *callbackConn) ask(t *testing.T, path string, d time.Duration) (int, error) {
	t.Helper()
	if _, err := io.WriteString(c.conn, "GET "+path+" HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	return c.read(d)
}

// read reads one answer's status within d.
func (c *callbackConn) read(d time.Duration) (int, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(d))
	resp, err := http.ReadResponse(c.r, nil)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func startTestCallbackServer(t *testing.T) (*callbackServer, string) {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := startCallbackServer(l)
	return srv, l.Addr().String()
}

// Eight connections are served at once; a ninth waits until one of them closes, then is answered.
func TestCallbackServerCapsConnections(t *testing.T) {
	checkNoLeaks(t)
	srv, addr := startTestCallbackServer(t)
	defer srv.close(context.Background())
	conns := make([]*callbackConn, callbackMaxConns)
	for i := range conns {
		conns[i] = dialCallback(t, addr)
		if status, err := conns[i].ask(t, "/other", 5*time.Second); err != nil || status != http.StatusNotFound {
			t.Fatalf("connection %d: %d, %v", i+1, status, err)
		}
	}
	ninth := dialCallback(t, addr)
	status, err := ninth.ask(t, "/other", 300*time.Millisecond)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the ninth connection was answered while eight were open: %d, %v", status, err)
	}
	_ = conns[0].conn.Close()
	if status, err := ninth.read(5 * time.Second); err != nil || status != http.StatusNotFound {
		t.Fatalf("the ninth connection after one closed: %d, %v", status, err)
	}
}

// Headers over 16 KiB are refused (431); a request with smaller headers is still answered.
func TestCallbackServerRejectsHugeHeaders(t *testing.T) {
	checkNoLeaks(t)
	srv, addr := startTestCallbackServer(t)
	defer srv.close(context.Background())
	for _, tc := range []struct {
		size   int
		status int
	}{
		{8 << 10, http.StatusNotFound},
		{64 << 10, http.StatusRequestHeaderFieldsTooLarge},
	} {
		c := dialCallback(t, addr)
		req := "GET /other HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Filler: " + strings.Repeat("a", tc.size) + "\r\n\r\n"
		if _, err := io.WriteString(c.conn, req); err != nil {
			t.Fatal(err)
		}
		if status, err := c.read(5 * time.Second); err != nil || status != tc.status {
			t.Errorf("headers of %d bytes: %d, %v; want %d", tc.size, status, err, tc.status)
		}
		_ = c.conn.Close()
	}
}

// The limiting listener: Accept after Close fails at once, also while every slot is taken; a connection
// closed twice frees one slot.
func TestLimitListener(t *testing.T) {
	var lc net.ListenConfig
	inner, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := newLimitListener(inner, 1)
	d := net.Dialer{Timeout: 5 * time.Second}
	client, err := d.DialContext(context.Background(), "tcp4", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	_ = conn.Close() // the slot is freed once
	if len(l.slots) != 0 {
		t.Fatalf("%d slots taken after close, want 0", len(l.slots))
	}
	l.slots <- struct{}{} // every slot taken
	accepted := make(chan error, 1)
	go func() {
		_, err := l.Accept()
		accepted <- err
	}()
	_ = l.Close()
	_ = l.Close()
	if err := <-accepted; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Accept after Close: %v", err)
	}
}

// Eight connections that declare a body and never send it hold their slots only for the connection
// timeout: then the real redirect, waiting as a ninth connection, is answered.
func TestCallbackServerStalledBodiesDoNotBlockTheRedirect(t *testing.T) {
	checkNoLeaks(t)
	const connTimeout = 2 * time.Second
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := startCallbackServerWith(l, connTimeout)
	defer srv.close(context.Background())
	addr := l.Addr().String()
	for range callbackMaxConns {
		c := dialCallback(t, addr)
		if _, err := io.WriteString(c.conn, "GET /other HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 100\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	// Every slot is taken by a stalled connection before the redirect connects, so it must wait for one.
	// The poll's deadline is generous and independent of connTimeout (a loaded runner may be slow to accept);
	// the bound on the redirect is measured from the moment the slots were full.
	for deadline := time.Now().Add(10 * time.Second); len(srv.lis.slots) < callbackMaxConns; {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d slots taken", len(srv.lis.slots), callbackMaxConns)
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	redirect := dialCallback(t, addr)
	status, err := redirect.ask(t, "/callback?code="+cliCode, 10*connTimeout)
	if err != nil || status != http.StatusOK {
		t.Fatalf("the redirect behind eight stalled connections: %d, %v", status, err)
	}
	if waited := time.Since(start); waited > 5*connTimeout {
		t.Fatalf("the redirect waited %v, want about %v", waited, connTimeout)
	}
	if code, _ := srv.wait(context.Background(), time.Second); code != cliCode {
		t.Fatalf("wait = %q, want the code", code)
	}
}
