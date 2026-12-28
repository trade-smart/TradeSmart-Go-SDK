package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

// The connect frame of the test engine.
const testConnectFrame = `{"t":"a","uid":"TEST123","actid":"TEST123","source":"API","accesstoken":"synthetic-access-token"}`

func connectOrFail(t *testing.T, e *streamEngine) {
	t.Helper()
	if err := e.connect(context.Background()); err != nil {
		t.Fatalf("connect: %v", err)
	}
}

// noTokenInLogs fails when a log record holds the test token.
func noTokenInLogs(t *testing.T, logs *logRecorder) {
	t.Helper()
	for _, r := range logs.all() {
		if strings.Contains(r.msg, testToken) {
			t.Errorf("a log record holds the token: %q", r.msg)
		}
	}
}

// offsets returns each time as its distance from start.
func offsets(start time.Time, times []time.Time) []time.Duration {
	out := make([]time.Duration, len(times))
	for i, at := range times {
		out[i] = at.Sub(start)
	}
	return out
}

// ---- real loopback ----

func TestStreamConnectsAndAuthenticatesOverLoopback(t *testing.T) {
	checkNoLeaks(t)
	srv := newLoopbackWSServer(t)
	e, rec, logs := newTestEngine(t, srv, nil)
	connectOrFail(t, e)
	if e.state() != StreamStateConnected {
		t.Fatalf("state %s, want CONNECTED", e.state())
	}
	srv.waitFor(t, "the connect frame", func() bool { return srv.count() == 1 && len(srv.conn(0).received()) == 1 })
	if got := srv.conn(0).received(); got[0] != testConnectFrame {
		t.Errorf("connect frame %s", got[0])
	}
	if agents := srv.userAgents(); !slices.Equal(agents, []string{"tradesmart-go/2.4.0"}) {
		t.Errorf("User-Agent %q, want tradesmart-go/2.4.0", agents)
	}
	if err := e.close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
	want := []StreamState{StreamStateConnecting, StreamStateAuthenticating, StreamStateConnected, StreamStateClosed}
	if got := rec.states(); !slices.Equal(got, want) {
		t.Errorf("states %v, want %v", got, want)
	}
	if ended, err := rec.ended(); !ended || err != nil {
		t.Errorf("ended %v, err %v; want an end without error", ended, err)
	}
	all := rec.all()
	if all[len(all)-1].kind != eventEnded {
		t.Errorf("the end is not the last event: %+v", all[len(all)-1])
	}
	noTokenInLogs(t, logs)
}

func TestStreamAcceptsAFrameLargerThan32KiBOverLoopback(t *testing.T) {
	checkNoLeaks(t)
	srv := newLoopbackWSServer(t)
	e, rec, _ := newTestEngine(t, srv, nil)
	connectOrFail(t, e)
	srv.waitFor(t, "the connection", func() bool { return srv.count() == 1 })
	big := strings.Repeat("x", 40*1024)
	srv.conn(0).send(`{"t":"tk","e":"NSE","tk":"22","lp":"1.00","pad":"` + big + `"}`)
	rec.waitFor(t, "the large message", func() bool { return len(rec.messages()) == 1 })
	if _, ok := rec.messages()[0].(*TouchlineAck); !ok {
		t.Fatalf("message %T, want *TouchlineAck", rec.messages()[0])
	}
	if snap, ok := e.snapshot("NSE|22"); !ok || len(snap["pad"]) != len(big) {
		t.Errorf("snapshot of the large message: %d bytes", len(snap["pad"]))
	}
	if e.state() != StreamStateConnected || srv.count() != 1 {
		t.Errorf("state %s, connections %d", e.state(), srv.count())
	}
}

// ---- in memory, virtual time ----

func TestStreamDeliversFramesBeforeTheAckAndConsumesAkAndHk(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		srv.setScript(func(sc *wsServerConn, frame string) {
			if frameType(frame) == "a" {
				sc.send(frames["tk"])
				sc.send(frames["ak_upper_ok"])
			}
		})
		e, rec, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		srv.conn(0).send(frames["hk"])
		srv.conn(0).send(frames["tf"])
		srv.conn(0).send(frames["ak"])
		srv.conn(0).send(frames["om"])
		synctest.Wait()
		var types []string
		for _, m := range rec.messages() {
			types = append(types, m.MessageType())
		}
		if !slices.Equal(types, []string{"tk", "tf", "om"}) {
			t.Errorf("delivered %q, want tk, tf, om (ak and hk consumed)", types)
		}
		if e.heartbeatAcks() != 1 {
			t.Errorf("heartbeatAcks %d, want 1", e.heartbeatAcks())
		}
		snap, ok := e.snapshot("nse|22")
		if !ok || snap["lp"] != "1156.50" || snap["ts"] != "ACC-EQ" {
			t.Errorf("snapshot %v", snap)
		}
		if _, ok := e.snapshot("NSE|99"); ok {
			t.Error("a snapshot for an instrument never seen")
		}
		if _, ok := e.snapshot("bad key"); ok {
			t.Error("a snapshot for an invalid key")
		}
	})
}

func TestStreamAuthTimeout(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.setScript(nil)
		e, rec, _ := newTestEngine(t, srv, nil)
		start := time.Now()
		err := e.connect(context.Background())
		var timeout *RequestTimeoutError
		if !errors.As(err, &timeout) || err.Error() != "No connect acknowledgement within 10.0s" {
			t.Fatalf("connect = %v, want the *RequestTimeoutError of the contract", err)
		}
		if took := time.Since(start); took != 10*time.Second {
			t.Errorf("connect took %v, want 10s", took)
		}
		want := []StreamState{StreamStateConnecting, StreamStateAuthenticating, StreamStateClosed}
		if got := rec.states(); !slices.Equal(got, want) || e.state() != StreamStateClosed {
			t.Errorf("states %v (now %s), want %v", got, e.state(), want)
		}
		if ended, err := rec.ended(); !ended || err != nil {
			t.Errorf("ended %v, err %v", ended, err)
		}
		synctest.Wait()
		if srv.count() != 1 {
			t.Errorf("connections %d, want 1 (the initial connect is never retried)", srv.count())
		}
	})
}

func TestStreamAckRejectedIsAnAuthenticationError(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.setScript(ackScript("Not_Ok"))
		e, _, logs := newTestEngine(t, srv, nil)
		err := e.connect(context.Background())
		var auth *AuthenticationError
		if !errors.As(err, &auth) || auth.Endpoint != "WebSocket" || !strings.Contains(err.Error(), "rejected") {
			t.Fatalf("connect = %v, want an *AuthenticationError for WebSocket", err)
		}
		// It names the stream's environment and host (contract section 4.2).
		if want := " (this stream: production, " + displayHost(srv.url) + ")"; !strings.HasSuffix(err.Error(), want) {
			t.Errorf("connect = %q, want it to end with %q", err, want)
		}
		if strings.Contains(err.Error(), testToken) {
			t.Error("the error holds the token")
		}
		if e.state() != StreamStateClosed {
			t.Errorf("state %s", e.state())
		}
		noTokenInLogs(t, logs)
	})
}

// An ak that is ready together with the end of the connection or the timeout decides the outcome: a
// rejection stays the *AuthenticationError and an acceptance stays accepted, whichever case the wait picks.
func TestStreamAckWinsATieWithTheConnectionEndOrTheTimeout(t *testing.T) {
	checkNoLeaks(t)
	srv := newPipeWSServer(t)
	e, _, _ := newTestEngine(t, srv, nil)
	lost := networkError("WebSocket closed during authentication")
	for _, status := range []string{"Not_Ok", "OK"} {
		for range 64 {
			for _, tie := range []string{"connection end", "timeout"} {
				c := newWSConn(context.Background(), nil)
				c.ack <- &ConnectAck{Status: &status}
				fired := make(chan time.Time, 1)
				if tie == "connection end" {
					close(c.done)
				} else {
					fired <- time.Now()
				}
				err := e.awaitAck(context.Background(), c, fired, lost)
				c.cancel()
				var auth *AuthenticationError
				if status == "OK" && err != nil {
					t.Fatalf("an accepted ak tied with the %s: %v (%T), want accepted", tie, err, err)
				}
				if status == "Not_Ok" && !errors.As(err, &auth) {
					t.Fatalf("a rejecting ak tied with the %s: %v (%T), want the *AuthenticationError", tie, err, err)
				}
			}
		}
	}
}

// rejectThenDrop answers the connect frame with a rejecting ak and closes the socket at once: the ak and the
// end of the connection both reach the waiting authentication.
func rejectThenDrop(sc *wsServerConn, frame string) {
	if frameType(frame) == "a" {
		sc.send(`{"t":"ak","uid":"TEST123","s":"Not_Ok"}`)
		_ = sc.ws.CloseNow()
	}
}

// A rejection followed at once by the socket closing is still the rejection, never a *NetworkError.
func TestStreamAckRejectedThenDroppedIsAnAuthenticationError(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.setScript(rejectThenDrop)
		e, _, _ := newTestEngine(t, srv, nil)
		err := e.connect(context.Background())
		var auth *AuthenticationError
		if !errors.As(err, &auth) {
			t.Fatalf("connect = %v (%T), want the *AuthenticationError", err, err)
		}
	})
}

func TestStreamOpenFailureIsANetworkError(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.refuseNext(1)
		e, rec, _ := newTestEngine(t, srv, nil)
		err := e.connect(context.Background())
		var network *NetworkError
		if !errors.As(err, &network) || err.Error() != "WebSocket connection failed: HTTP 503" {
			t.Fatalf("connect = %v, want a *NetworkError", err)
		}
		want := []StreamState{StreamStateConnecting, StreamStateClosed}
		if got := rec.states(); !slices.Equal(got, want) {
			t.Errorf("states %v, want %v", got, want)
		}
	})
}

func TestStreamExpiredTokenIsRefusedBeforeConnecting(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		token, err := NewAccessToken("expired-token", time.Now().Add(-48*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		rec := newEventRecorder()
		cfg := DefaultConfig()
		cfg.WsURL = srv.url
		e, err := newStreamEngine(streamCredentials{clientID: testClientID, token: token.Value(), access: &token}, cfg, nil,
			srv.dialer, rec.sink)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.close(context.Background()) }()
		err = e.connect(context.Background())
		var auth *AuthenticationError
		if !errors.As(err, &auth) || !strings.Contains(err.Error(), "expired") {
			t.Fatalf("connect = %v, want an expired-token *AuthenticationError", err)
		}
		synctest.Wait()
		if len(srv.handshakeTimes()) != 0 {
			t.Errorf("a socket was opened")
		}
		if got := rec.states(); !slices.Equal(got, []StreamState{StreamStateClosed}) {
			t.Errorf("states %v", got)
		}
	})
}

func TestStreamReconnectsWithBackoffAndResubscribes(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, logs := newTestEngine(t, srv, nil)
		ctx := context.Background()
		// Registered before connecting: only the registry changes, the connect replays them.
		for _, err := range []error{
			e.subscribe(ctx, subTouchline, []ScripKey{{"NSE", "22"}, {"nse", "1"}}),
			e.subscribe(ctx, subDepth, []ScripKey{{"NSE", "22"}}),
			e.subscribe(ctx, subOrders, nil),
			e.subscribe(ctx, subPositions, nil),
		} {
			if err != nil {
				t.Fatalf("subscribe: %v", err)
			}
		}
		synctest.Wait()
		if len(srv.handshakeTimes()) != 0 {
			t.Fatal("subscribing before connect opened a socket")
		}
		connectOrFail(t, e)
		synctest.Wait()
		replay := []string{testConnectFrame, `{"t":"t","k":"NSE|1#NSE|22"}`, `{"t":"d","k":"NSE|22"}`,
			`{"t":"o","actid":"TEST123"}`, `{"t":"p","uid":"TEST123"}`}
		if got := srv.conn(0).received(); !slices.Equal(got, replay) {
			t.Fatalf("first connection received %q, want %q", got, replay)
		}

		time.Sleep(5 * time.Second)
		srv.refuseNext(2)
		dropped := time.Now()
		srv.conn(0).drop()
		time.Sleep(time.Minute)
		synctest.Wait()

		// U = 0: the delays are 0.5 s, 1 s and 2 s, slept before each attempt.
		attempts := srv.handshakeTimes()
		want := []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond, 3500 * time.Millisecond}
		if got := offsets(dropped, attempts[1:]); !slices.Equal(got, want) {
			t.Errorf("attempts at %v after the drop, want %v", got, want)
		}
		if srv.count() != 2 {
			t.Fatalf("connections %d, want 2", srv.count())
		}
		// The connect frame and the replay, then the heartbeats of the new connection.
		got := srv.conn(1).received()
		if len(got) < len(replay) || !slices.Equal(got[:len(replay)], replay) ||
			slices.ContainsFunc(got[len(replay):], func(f string) bool { return f != `{"t":"h"}` }) {
			t.Errorf("after the reconnect: %q, want %q and heartbeats", got, replay)
		}
		if e.reconnectCount() != 1 || e.state() != StreamStateConnected {
			t.Errorf("reconnectCount %d, state %s", e.reconnectCount(), e.state())
		}
		wantStates := []StreamState{StreamStateConnecting, StreamStateAuthenticating, StreamStateConnected,
			StreamStateReconnecting, StreamStateConnected}
		if got := rec.states(); !slices.Equal(got, wantStates) {
			t.Errorf("states %v, want %v", got, wantStates)
		}
		warnings := logs.of(logStream, slog.LevelWarn)
		if len(warnings) != 3 || warnings[0] != "WebSocket connection lost; reconnecting" ||
			!strings.HasPrefix(warnings[1], "Reconnect attempt 1 failed: ") ||
			!strings.HasPrefix(warnings[2], "Reconnect attempt 2 failed: ") {
			t.Errorf("warnings %q", warnings)
		}
		noTokenInLogs(t, logs)
	})
}

func TestStreamNormalCloseByTheServerNamesTheLikelySecondStream(t *testing.T) {
	checkNoLeaks(t)
	for _, tc := range []struct {
		code websocket.StatusCode
		want string
	}{
		{websocket.StatusNormalClosure, "WebSocket connection closed by the server (code 1000); reconnecting. " +
			"If this repeats, another stream is probably using this login: " +
			"TradeSmart keeps only the newest stream connection of a login"},
		{websocket.StatusGoingAway, "WebSocket connection lost; reconnecting"},
	} {
		synctest.Test(t, func(t *testing.T) {
			srv := newPipeWSServer(t)
			e, _, logs := newTestEngine(t, srv, nil)
			connectOrFail(t, e)
			synctest.Wait()
			srv.conn(0).sendClose(tc.code)
			time.Sleep(5 * time.Second)
			synctest.Wait()
			if e.reconnectCount() != 1 {
				t.Errorf("code %d: reconnectCount %d, want 1", tc.code, e.reconnectCount())
			}
			if got := logs.of(logStream, slog.LevelWarn); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("code %d: warnings %q, want %q", tc.code, got, tc.want)
			}
		})
	}
}

// numbered returns n NSE keys (tokens 1 to n) and the same keys as wire text, sorted as a replay sends them.
func numbered(n int) ([]ScripKey, []string) {
	keys := make([]ScripKey, n)
	wire := make([]string, n)
	for i := range keys {
		keys[i] = ScripKey{"NSE", strconv.Itoa(i + 1)}
		wire[i] = "NSE|" + strconv.Itoa(i+1)
	}
	slices.Sort(wire)
	return keys, wire
}

func TestStreamReplaysLongListsInMessagesOf100(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, _, _ := newTestEngine(t, srv, nil)
		ctx := context.Background()
		keys, wire := numbered(250)
		for _, err := range []error{
			e.subscribe(ctx, subTouchline, keys),
			e.subscribe(ctx, subDepth, keys),
			e.subscribe(ctx, subOrders, nil),
			e.subscribe(ctx, subPositions, nil),
		} {
			if err != nil {
				t.Fatalf("subscribe: %v", err)
			}
		}
		connectOrFail(t, e)
		synctest.Wait()
		got := srv.conn(0).received()
		if len(got) != 9 { // connect, 3 touchline, 3 depth, orders, positions
			t.Fatalf("%d frames, want 9", len(got))
		}
		if touchline, depth := splitKeys(t, got[1:4], "t"), splitKeys(t, got[4:7], "d"); !slices.Equal(touchline, wire) ||
			!slices.Equal(depth, wire) {
			t.Errorf("replayed %d touchline and %d depth keys, want the 250 of each, sorted", len(touchline), len(depth))
		}
		if tail := []string{`{"t":"o","actid":"TEST123"}`, `{"t":"p","uid":"TEST123"}`}; !slices.Equal(got[7:], tail) {
			t.Errorf("the replay ends with %q, want %q", got[7:], tail)
		}
	})
}

// A connection lost in the middle of a long list: the next one gets the whole list, each key once.
func TestStreamConnectionLostWithinALongListReplaysAllOfIt(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		var lists atomic.Int32
		ack := ackScript("Ok")
		srv.setScript(func(sc *wsServerConn, frame string) {
			ack(sc, frame)
			if frameType(frame) == "t" && lists.Add(1) == 3 {
				_ = sc.ws.CloseNow() // drop() would wait for this very handler
			}
		})
		e, _, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		keys, wire := numbered(5000)
		if err := e.subscribe(context.Background(), subTouchline, keys); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if srv.count() != 2 || e.state() != StreamStateConnected {
			t.Fatalf("%d connections, state %s", srv.count(), e.state())
		}
		if n := len(srv.conn(0).received()); n >= 51 {
			t.Fatalf("the first connection got all %d frames: it was not lost within the list", n)
		}
		if got := splitKeys(t, srv.conn(1).received()[1:], "t"); !slices.Equal(got, wire) {
			t.Errorf("the second connection got %d keys, want the 5000 once and sorted", len(got))
		}
	})
}

func TestStreamSubscriptionMadeWhileReconnectingIsSentOnce(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, _, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		synctest.Wait()
		srv.conn(0).drop()
		synctest.Wait()
		if e.state() != StreamStateReconnecting {
			t.Fatalf("state %s, want RECONNECTING", e.state())
		}
		if err := e.subscribe(context.Background(), subTouchline, []ScripKey{{"NSE", "7"}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := srv.conn(1).received(); !slices.Equal(got, []string{testConnectFrame, `{"t":"t","k":"NSE|7"}`}) {
			t.Errorf("after the reconnect: %q", got)
		}
	})
}

func TestStreamReconnectBudgetExhaustedIsTerminal(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, logs := newTestEngine(t, srv, func(c *ClientConfig) {
			attempts := 2
			c.ReconnectMaxAttempts = &attempts
		})
		connectOrFail(t, e)
		srv.refuseNext(100)
		srv.conn(0).drop()
		time.Sleep(time.Minute)
		synctest.Wait()
		ended, err := rec.ended()
		var network *NetworkError
		if !ended || !errors.As(err, &network) || err.Error() != "reconnect attempts exhausted" {
			t.Fatalf("ended %v with %v, want the terminal NetworkError", ended, err)
		}
		if n := len(srv.handshakeTimes()); n != 3 {
			t.Errorf("handshakes %d, want 3 (the connect and two attempts)", n)
		}
		if e.state() != StreamStateClosed {
			t.Errorf("state %s", e.state())
		}
		if errs := logs.of(logStream, slog.LevelError); len(errs) != 1 || errs[0] != "Stream stopped: reconnect attempts exhausted" {
			t.Errorf("errors logged %q", errs)
		}
		if err := e.subscribe(context.Background(), subOrders, nil); err == nil ||
			err.Error() != "stream is closed; create a new stream" {
			t.Errorf("subscribe after the end: %v", err)
		}
	})
}

func TestStreamAckRejectedOnReconnectIsTerminal(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		srv.setScript(ackScript("Not_Ok"))
		srv.conn(0).drop()
		time.Sleep(time.Minute)
		synctest.Wait()
		_, err := rec.ended()
		var auth *AuthenticationError
		if !errors.As(err, &auth) {
			t.Fatalf("ended with %v, want the *AuthenticationError", err)
		}
		if n := len(srv.handshakeTimes()); n != 2 {
			t.Errorf("handshakes %d, want 2 (a rejection is not retried)", n)
		}
	})
}

// On a reconnect, a rejection followed at once by the socket closing is terminal too, never retried.
func TestStreamAckRejectedThenDroppedOnReconnectIsTerminal(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		srv.setScript(rejectThenDrop)
		srv.conn(0).drop()
		time.Sleep(time.Minute)
		synctest.Wait()
		_, err := rec.ended()
		var auth *AuthenticationError
		if !errors.As(err, &auth) {
			t.Fatalf("ended with %v (%T), want the *AuthenticationError", err, err)
		}
		if n := len(srv.handshakeTimes()); n != 2 {
			t.Errorf("handshakes %d, want 2 (a rejection is not retried)", n)
		}
	})
}

func TestStreamExpiredTokenBeforeAReconnectIsTerminal(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		// Issued just before 06:00 IST: it expires two minutes after the connect.
		ist := time.FixedZone("IST", 5*3600+1800)
		now := time.Now().In(ist)
		six := time.Date(now.Year(), now.Month(), now.Day(), 6, 0, 0, 0, ist)
		if !six.After(now) {
			six = six.Add(24 * time.Hour)
		}
		time.Sleep(six.Sub(now) - 2*time.Minute)
		token, err := NewAccessToken("token-1", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		rec := newEventRecorder()
		cfg := DefaultConfig()
		cfg.WsURL = srv.url
		e, err := newStreamEngine(streamCredentials{clientID: testClientID, token: token.Value(), access: &token}, cfg, nil,
			srv.dialer, rec.sink)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.close(context.Background()) }()
		connectOrFail(t, e)
		time.Sleep(3 * time.Minute) // past the expiry; the heartbeats keep the connection up
		synctest.Wait()
		if e.state() != StreamStateConnected {
			t.Fatalf("state %s: an expired token must not end a connected stream", e.state())
		}
		srv.conn(0).drop()
		time.Sleep(time.Minute)
		synctest.Wait()
		_, err = rec.ended()
		var auth *AuthenticationError
		if !errors.As(err, &auth) || !strings.Contains(err.Error(), "expired") {
			t.Fatalf("ended with %v, want the expired-token *AuthenticationError", err)
		}
		if n := len(srv.handshakeTimes()); n != 1 {
			t.Errorf("handshakes %d, want 1 (no socket opened with an expired token)", n)
		}
	})
}

func TestStreamHeartbeatsOnScheduleAndCountsAcks(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, _, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		start := time.Now()
		time.Sleep(95 * time.Second)
		synctest.Wait()
		conn := srv.conn(0)
		var beats []time.Time
		for i, frame := range conn.received() {
			if frame == `{"t":"h"}` {
				beats = append(beats, conn.receivedAt()[i])
			}
		}
		want := []time.Duration{30 * time.Second, 60 * time.Second, 90 * time.Second}
		if got := offsets(start, beats); !slices.Equal(got, want) {
			t.Errorf("heartbeats at %v, want %v", got, want)
		}
		if e.heartbeatAcks() != 3 || e.reconnectCount() != 0 || srv.count() != 1 {
			t.Errorf("heartbeatAcks %d, reconnects %d, connections %d", e.heartbeatAcks(), e.reconnectCount(), srv.count())
		}
	})
}

func TestStreamSilentConnectionReconnects(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.setScript(func(sc *wsServerConn, frame string) {
			if frameType(frame) == "a" {
				sc.send(`{"t":"ak","s":"Ok"}`)
			}
		})
		e, _, logs := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		start := time.Now()
		time.Sleep(61 * time.Second)
		synctest.Wait()
		if got := offsets(start, srv.handshakeTimes()[1:]); !slices.Equal(got, []time.Duration{60500 * time.Millisecond}) {
			t.Errorf("reconnect attempts at %v, want 60.5s", got)
		}
		if e.reconnectCount() != 1 || e.state() != StreamStateConnected {
			t.Errorf("reconnects %d, state %s", e.reconnectCount(), e.state())
		}
		if w := logs.of(logStream, slog.LevelWarn); len(w) != 1 || w[0] != "No WebSocket message for 60.0s; reconnecting" {
			t.Errorf("warnings %q", w)
		}
	})
}

func TestStreamMessageOverTheReadLimitDropsTheConnection(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, logs := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		synctest.Wait()
		srv.conn(0).send(`{"t":"tk","pad":"` + strings.Repeat("x", streamReadLimit) + `"}`)
		synctest.Wait()
		if len(rec.messages()) != 0 || e.state() != StreamStateReconnecting {
			t.Fatalf("messages %d, state %s; want the connection dropped", len(rec.messages()), e.state())
		}
		w := logs.of(logStream, slog.LevelWarn)
		if len(w) != 2 || w[0] != "WebSocket message over "+strconv.Itoa(streamReadLimit)+" bytes; connection dropped" {
			t.Errorf("warnings %q", w)
		}
	})
}

// splitKeys returns the keys of consecutive frames of one kind, in order, and fails on a frame of another kind
// or with more than 100 keys.
func splitKeys(t *testing.T, frames []string, kind string) []string {
	t.Helper()
	var keys []string
	for _, f := range frames {
		tree, err := parseJSON([]byte(f))
		if err != nil {
			t.Fatalf("frame %q: %v", f, err)
		}
		k, _ := tree.(*RawObject).Get("k")
		text, _ := k.(string)
		part := strings.Split(text, "#")
		if frameType(f) != kind || len(part) > 100 {
			t.Fatalf("a %q frame with %d keys, want %q and at most 100", frameType(f), len(part), kind)
		}
		keys = append(keys, part...)
	}
	return keys
}

// A long list goes out as messages of at most 100 instruments, in the order given, for every keyed request.
func TestStreamSendsLongListsInMessagesOf100(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, _, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		ctx := context.Background()
		keys := make([]ScripKey, 250)
		wire := make([]string, 250)
		for i := range keys {
			keys[i] = ScripKey{"NSE", strconv.Itoa(i + 1)}
			wire[i] = "NSE|" + strconv.Itoa(i+1)
		}
		holder := new(int)
		sent := 1 // the connect frame
		for _, step := range []struct {
			kind string
			do   func() error
		}{
			{"t", func() error { return e.subscribe(ctx, subTouchline, keys) }},
			{"d", func() error { return e.subscribe(ctx, subDepth, keys) }},
			{"u", func() error { return e.unsubscribe(ctx, subTouchline, keys) }},
			{"ud", func() error { return e.unsubscribe(ctx, subDepth, keys) }},
			{"t", func() error { return e.chainAcquire(holder, wire) }},
			{"u", func() error { e.chainRelease(holder, wire); return nil }},
		} {
			if err := step.do(); err != nil {
				t.Fatalf("%s: %v", step.kind, err)
			}
			synctest.Wait()
			frames := srv.conn(0).received()[sent:]
			sent += len(frames)
			if got := splitKeys(t, frames, step.kind); len(frames) != 3 || !slices.Equal(got, wire) {
				t.Errorf("%s: %d frames, %d keys; want 3 frames with the 250 keys in order", step.kind, len(frames), len(got))
			}
		}
	})
}

func TestStreamSubscriptionLimitSendsNothingOnRefusal(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, _, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		ctx := context.Background()
		keys := make([]ScripKey, 5000)
		for i := range keys {
			keys[i] = ScripKey{"NSE", strconv.Itoa(i + 1)}
		}
		if err := e.subscribe(ctx, subTouchline, keys); err != nil {
			t.Fatalf("5000 subscriptions: %v", err)
		}
		synctest.Wait()
		sent := len(srv.conn(0).received())
		var limit *SubscriptionLimitError
		err := e.subscribe(ctx, subTouchline, []ScripKey{{"NSE", "5001"}})
		if !errors.As(err, &limit) || err.Error() != "Subscription limit exceeded: 5001 > 5000 per connection" {
			t.Fatalf("the 5001st subscription: %v", err)
		}
		// A key subscribed to both touchline and depth counts twice.
		if err := e.subscribe(ctx, subDepth, []ScripKey{{"NSE", "1"}}); !errors.As(err, &limit) {
			t.Fatalf("depth of a touchline key: %v", err)
		}
		synctest.Wait()
		if got := len(srv.conn(0).received()); got != sent {
			t.Fatalf("frames %d after the refusals, want %d (nothing sent)", got, sent)
		}
		// Nothing was registered either: a reconnect replays the 5000 keys only, each once and sorted.
		srv.conn(0).drop()
		time.Sleep(time.Second)
		synctest.Wait()
		replay := srv.conn(1).received()
		want := make([]string, len(keys))
		for i := range keys {
			want[i] = "NSE|" + strconv.Itoa(i+1)
		}
		slices.Sort(want)
		if got := splitKeys(t, replay[1:], "t"); !slices.Equal(got, want) {
			t.Errorf("replay %d frames with %d keys, want the 5000 keys once and sorted", len(replay), len(got))
		}
		// A key already subscribed is not new: subscribing it again is allowed and sent again.
		if err := e.subscribe(ctx, subTouchline, []ScripKey{{"NSE", "5"}}); err != nil {
			t.Fatalf("re-subscribe: %v", err)
		}
		synctest.Wait()
		if got := srv.conn(1).received(); got[len(got)-1] != `{"t":"t","k":"NSE|5"}` {
			t.Errorf("last frame %s", got[len(got)-1])
		}
	})
}

func TestStreamUnsubscribeFrames(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, _, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		ctx := context.Background()
		calls := []error{
			e.subscribe(ctx, subTouchline, []ScripKey{{"NSE", "22"}, {"NSE", "22"}}),
			e.unsubscribe(ctx, subTouchline, []ScripKey{{"nse", "22"}}),
			e.subscribe(ctx, subDepth, []ScripKey{{"BSE", "1"}}),
			e.unsubscribe(ctx, subDepth, []ScripKey{{"BSE", "1"}}),
			e.subscribe(ctx, subOrders, nil),
			e.unsubscribe(ctx, subOrders, nil),
			e.subscribe(ctx, subPositions, nil),
			e.unsubscribe(ctx, subPositions, nil),
			e.subscribe(ctx, subTouchline, nil),
		}
		for i, err := range calls {
			if err != nil {
				t.Fatalf("call %d: %v", i, err)
			}
		}
		synctest.Wait()
		want := []string{testConnectFrame, `{"t":"t","k":"NSE|22"}`, `{"t":"u","k":"NSE|22"}`, `{"t":"d","k":"BSE|1"}`,
			`{"t":"ud","k":"BSE|1"}`, `{"t":"o","actid":"TEST123"}`, `{"t":"uo"}`, `{"t":"p","uid":"TEST123"}`, `{"t":"up"}`}
		if got := srv.conn(0).received(); !slices.Equal(got, want) {
			t.Errorf("frames %q, want %q", got, want)
		}
		var invalid *RequestValidationError
		if err := e.subscribe(ctx, subDepth, []ScripKey{{"NSE", "1"}, {"XYZ", "2"}}); !errors.As(err, &invalid) {
			t.Errorf("an invalid key: %v", err)
		}
		// Unsubscribed, nothing is replayed.
		srv.conn(0).drop()
		time.Sleep(time.Second)
		synctest.Wait()
		if got := srv.conn(1).received(); !slices.Equal(got, []string{testConnectFrame}) {
			t.Errorf("replay %q", got)
		}
	})
}

func TestStreamCloseBoundsTheClosingHandshake(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		synctest.Wait()
		// The next frame the server reads makes it stop reading and answer nothing.
		srv.setScript(func(*wsServerConn, string) { srv.stall() })
		if err := e.subscribe(context.Background(), subOrders, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		start := time.Now()
		if err := e.close(context.Background()); err != nil {
			t.Fatalf("close: %v", err)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("close took %v, want at most 2s", took)
		}
		if e.state() != StreamStateClosed {
			t.Errorf("state %s", e.state())
		}
		if ended, err := rec.ended(); !ended || err != nil {
			t.Errorf("ended %v, %v", ended, err)
		}
		if err := e.close(context.Background()); err != nil {
			t.Errorf("a second close: %v", err)
		}
		if err := e.connect(context.Background()); err == nil {
			t.Error("connect after close succeeded")
		}
	})
}

func TestStreamCloseBeforeConnect(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, _ := newTestEngine(t, srv, nil)
		if err := e.close(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := rec.states(); !slices.Equal(got, []StreamState{StreamStateClosed}) {
			t.Errorf("states %v", got)
		}
		if err := e.connect(context.Background()); err == nil {
			t.Error("connect after close succeeded")
		}
		if err := e.subscribe(context.Background(), subOrders, nil); err == nil {
			t.Error("subscribe after close succeeded")
		}
	})
}

func TestStreamConnectTwiceIsRefused(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, _, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		var base *TradeSmartError
		if err := e.connect(context.Background()); !errors.As(err, &base) {
			t.Fatalf("second connect: %v", err)
		}
		if e.state() != StreamStateConnected {
			t.Errorf("state %s", e.state())
		}
	})
}

func TestStreamConnectCancelledByTheCaller(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.setScript(nil)
		e, _, _ := newTestEngine(t, srv, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err := e.connect(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("connect = %v, want the context's error", err)
		}
		if e.state() != StreamStateClosed {
			t.Errorf("state %s", e.state())
		}
	})
}

func TestStreamOpenTimeoutIsANetworkError(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.hangHandshakes()
		e, _, _ := newTestEngine(t, srv, nil)
		start := time.Now()
		err := e.connect(context.Background())
		var network *NetworkError
		if !errors.As(err, &network) || err.Error() != "WebSocket connection failed: timeout" {
			t.Fatalf("connect = %v, want the open timeout as a *NetworkError", err)
		}
		if took := time.Since(start); took != 10*time.Second {
			t.Errorf("connect took %v, want WsAuthTimeout (10s)", took)
		}
	})
}

func TestStreamSinkThatPanicsIsLoggedAndIgnored(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		e, _, logs := newTestEngine(t, srv, nil)
		e.sink = func(ev streamEvent) {
			if ev.kind == eventMessage {
				panic("handler bug")
			}
		}
		connectOrFail(t, e)
		srv.conn(0).send(frames["tf"])
		srv.conn(0).send(frames["hk"])
		synctest.Wait()
		if errs := logs.of(logStream, slog.LevelError); !slices.Equal(errs, []string{"stream sink failed"}) {
			t.Errorf("errors logged %q", errs)
		}
		if e.heartbeatAcks() != 1 || e.state() != StreamStateConnected {
			t.Errorf("the reader stopped: hk %d, state %s", e.heartbeatAcks(), e.state())
		}
		if snap, ok := e.snapshot("NSE|22"); !ok || snap["lp"] != "1156.50" {
			t.Errorf("snapshot %v", snap)
		}
	})
}

func TestSecondsTextPrintsLikeAPythonFloat(t *testing.T) {
	cases := map[time.Duration]string{
		10 * time.Second: "10.0", 60 * time.Second: "60.0", 500 * time.Millisecond: "0.5",
		1250 * time.Millisecond: "1.25", time.Nanosecond: "0.000000001",
	}
	for d, want := range cases {
		if got := secondsText(d); got != want {
			t.Errorf("secondsText(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestStreamCloseHonoursItsContext(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		synctest.Wait()
		// The next frame the server reads makes it stop reading and answer nothing.
		srv.setScript(func(*wsServerConn, string) { srv.stall() })
		if err := e.subscribe(context.Background(), subOrders, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := e.close(ctx)
		if took := time.Since(start); took != 100*time.Millisecond {
			t.Errorf("close took %v, want 100ms (its context)", took)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("close = %v, want the context's error", err)
		}
		if e.state() != StreamStateClosed {
			t.Errorf("state %s", e.state())
		}
		if ended, endErr := rec.ended(); !ended || endErr != nil {
			t.Errorf("ended %v, %v", ended, endErr)
		}
		// Every goroutine of the engine has ended: nothing is left for the bubble but the server.
		if err := e.close(context.Background()); err != nil {
			t.Errorf("a second close: %v", err)
		}
	})
}

func TestStreamSecondCloseCutsAClosingHandshakeAtItsContext(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		e, rec, _ := newTestEngine(t, srv, nil)
		connectOrFail(t, e)
		synctest.Wait()
		// The next frame the server reads makes it stop reading: the closing handshake is never answered.
		srv.setScript(func(*wsServerConn, string) { srv.stall() })
		if err := e.subscribe(context.Background(), subOrders, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		// A first close without a deadline waits up to the 2 s closing handshake.
		first := make(chan error, 1)
		go func() { first <- e.close(context.Background()) }()
		synctest.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := e.close(ctx)
		if took := time.Since(start); took != 100*time.Millisecond {
			t.Errorf("second close took %v, want 100ms (its context)", took)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("second close = %v, want the context's error", err)
		}
		// When the second close returns, the engine has ended and none of its goroutines remains.
		select {
		case <-e.done:
		default:
			t.Error("the engine has not ended when the second close returned")
		}
		synctest.Wait()
		select {
		case firstErr := <-first:
			if firstErr != nil {
				t.Errorf("first close = %v, want nil (its own context never ended)", firstErr)
			}
		default:
			t.Error("the first close still runs after the second returned")
		}
		if took := time.Since(start); took != 100*time.Millisecond {
			t.Errorf("the first close ended %v after the second started, want at once", took)
		}
		if ended, endErr := rec.ended(); !ended || endErr != nil {
			t.Errorf("ended %v, %v", ended, endErr)
		}
	})
}
