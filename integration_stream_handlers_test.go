package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// handlerLog records what the stream handlers saw, in order. Safe for concurrent use.
type handlerLog struct {
	mu      sync.Mutex
	entries []string
	changed chan struct{}
}

func newHandlerLog() *handlerLog { return &handlerLog{changed: make(chan struct{}, 1)} }

func (h *handlerLog) add(entry string) {
	h.mu.Lock()
	h.entries = append(h.entries, entry)
	h.mu.Unlock()
	select {
	case h.changed <- struct{}{}:
	default:
	}
}

func (h *handlerLog) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.entries)
}

// count is how many entries equal entry.
func (h *handlerLog) count(entry string) int {
	n := 0
	for _, e := range h.all() {
		if e == entry {
			n++
		}
	}
	return n
}

// waitFor waits in real time (up to 10 s) until cond holds; for the loopback tests.
func (h *handlerLog) waitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for !cond() {
		select {
		case <-h.changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// recordingHandlers returns options whose every handler records into h ("message tf", "touchline tf",
// "state CONNECTED", "connect", "error <text>", ...).
func recordingHandlers(h *handlerLog) StreamOptions {
	return StreamOptions{
		OnMessage:     func(m StreamMessage) { h.add("message " + m.MessageType()) },
		OnTouchline:   func(m StreamMessage) { h.add("touchline " + m.MessageType()) },
		OnDepth:       func(m StreamMessage) { h.add("depth " + m.MessageType()) },
		OnOrderUpdate: func(m *OrderUpdate) { h.add("order " + m.MessageType()) },
		OnPosition:    func(m StreamMessage) { h.add("position " + m.MessageType()) },
		OnConnect:     func() { h.add("connect") },
		OnDisconnect:  func() { h.add("disconnect") },
		OnReconnect:   func() { h.add("reconnect") },
		OnError:       func(err error) { h.add("error " + err.Error()) },
		OnStateChange: func(s StreamState) { h.add("state " + string(s)) },
	}
}

// newTestStream builds a stream for srv (its in-memory dialer, or the SDK's own for a loopback server) with
// the synthetic client id and token, a recording logger, the handlers of opts and a jitter of zero; change
// (when not nil) edits the configuration first. The stream is closed at cleanup.
func newTestStream(t testing.TB, srv *wsServer, opts *StreamOptions, change func(*ClientConfig)) (*TradeSmartStream, *logRecorder) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.WsURL = loopbackURL(t, srv.url)
	if change != nil {
		change(&cfg)
	}
	logs := newLogRecorder()
	o := StreamOptions{}
	if opts != nil {
		o = *opts
	}
	o.Config = &cfg
	o.Logger = slog.New(logs)
	var d dialer
	if srv.dialer != nil {
		d = srv.dialer
	}
	s, err := newStreamWithDeps(streamCredentials{clientID: testClientID, token: NewSecret(testToken)}, &o, nil, nil, d)
	if err != nil {
		t.Fatalf("newStreamWithDeps: %v", err)
	}
	s.engine.jitter = func(int64) int64 { return 0 }
	t.Cleanup(func() { _ = s.Close() })
	return s, logs
}

func startOrFail(t *testing.T, s *TradeSmartStream) {
	t.Helper()
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func TestStreamHandlersRunInContractOrder(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		h := newHandlerLog()
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		s, logs := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		for _, k := range []string{"tk", "tf", "dk", "df", "om", "pk", "pm", "uk", "hk"} {
			srv.conn(0).send(frames[k])
		}
		synctest.Wait()
		if err := s.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		want := []string{
			"state CONNECTING", "state AUTHENTICATING", "state CONNECTED", "connect",
			"message tk", "touchline tk", "message tf", "touchline tf",
			"message dk", "depth dk", "message df", "depth df",
			"message om", "order om", "message pk", "position pk", "message pm", "position pm",
			"message uk",
			"state CLOSED", "disconnect",
		}
		if got := h.all(); !slices.Equal(got, want) {
			t.Errorf("handlers ran\n%q\nwant\n%q", got, want)
		}
		noTokenInLogs(t, logs)
	})
}

func TestStreamHandlersRunOneAtATime(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		var running, overlaps atomic.Int32
		var starts []time.Duration
		var mu sync.Mutex
		begin := time.Now()
		slow := func() {
			if running.Add(1) > 1 {
				overlaps.Add(1)
			}
			mu.Lock()
			starts = append(starts, time.Since(begin))
			mu.Unlock()
			time.Sleep(time.Second)
			running.Add(-1)
		}
		srv := newPipeWSServer(t)
		opts := StreamOptions{OnMessage: func(StreamMessage) { slow() }, OnTouchline: func(StreamMessage) { slow() }}
		s, _ := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		for range 3 {
			srv.conn(0).send(frames["tf"])
		}
		time.Sleep(10 * time.Second)
		if overlaps.Load() != 0 {
			t.Errorf("%d handler calls overlapped", overlaps.Load())
		}
		mu.Lock()
		defer mu.Unlock()
		want := []time.Duration{0, time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second}
		if !slices.Equal(starts, want) {
			t.Errorf("handler calls started at %v, want %v", starts, want)
		}
	})
}

func TestStreamNothingIsDispatchedAfterStop(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		h := newHandlerLog()
		release := make(chan struct{})
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		first := true
		opts.OnTouchline = func(m StreamMessage) {
			h.add("touchline " + m.MessageType())
			if first {
				first = false
				<-release
			}
		}
		s, logs := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		srv.conn(0).send(frames["tf"])
		synctest.Wait() // the first tf's handler is waiting
		for range 5 {
			srv.conn(0).send(frames["tf"])
		}
		srv.conn(0).send(frames["om"])
		synctest.Wait()
		stopped := make(chan error, 1)
		go func() { stopped <- s.Stop(context.Background()) }()
		synctest.Wait()
		close(release)
		if err := <-stopped; err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if n := h.count("message tf"); n != 1 {
			t.Errorf("OnMessage ran for %d tf, want 1 (none after Stop)", n)
		}
		if h.count("message om") != 0 || h.count("order om") != 0 {
			t.Error("the order update was dispatched after Stop")
		}
		if h.count("disconnect") != 1 || h.count("state CLOSED") != 1 {
			t.Errorf("handlers %q: OnDisconnect and the CLOSED state still run", h.all())
		}
		wantDebug := "stream stopped: 6 received messages were not delivered to the callbacks (1 order/position updates)"
		if got := logs.of(logStream, slog.LevelDebug); !slices.Contains(got, wantDebug) {
			t.Errorf("debug records %q, want %q", got, wantDebug)
		}
	})
}

func TestStreamOnDisconnectPairsWithOnConnect(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newHandlerLog()
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		s, _ := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		synctest.Wait()
		srv.conn(0).drop()
		time.Sleep(5 * time.Second) // the reconnect waits 0.5 s
		if s.State() != StreamStateConnected || s.ReconnectCount() != 1 {
			t.Fatalf("state %s, reconnects %d", s.State(), s.ReconnectCount())
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		want := []string{
			"state CONNECTING", "state AUTHENTICATING", "state CONNECTED", "connect",
			"state RECONNECTING", "disconnect", "state CONNECTED", "connect", "reconnect",
			"state CLOSED", "disconnect",
		}
		if got := h.all(); !slices.Equal(got, want) {
			t.Errorf("handlers ran\n%q\nwant\n%q", got, want)
		}
	})
}

func TestStreamNoOnDisconnectAfterAFailedFirstConnect(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newHandlerLog()
		srv := newPipeWSServer(t)
		srv.setScript(ackScript("Not_Ok"))
		opts := recordingHandlers(h)
		s, _ := newTestStream(t, srv, &opts, nil)
		var auth *AuthenticationError
		if err := s.Start(context.Background()); !errors.As(err, &auth) {
			t.Fatalf("Start = %v, want an *AuthenticationError", err)
		}
		synctest.Wait()
		want := []string{"state CONNECTING", "state AUTHENTICATING", "state CLOSED"}
		if got := h.all(); !slices.Equal(got, want) {
			t.Errorf("handlers ran %q, want %q", got, want)
		}
	})
}

func TestStreamPanickingHandlerIsReportedAndTheStreamContinues(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		h := newHandlerLog()
		var reported []error
		sentinel := errors.New("handler failure")
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		calls := 0
		opts.OnTouchline = func(m StreamMessage) {
			calls++
			switch calls {
			case 1:
				panic("boom")
			case 2:
				panic(sentinel)
			}
			h.add("touchline " + m.MessageType())
		}
		opts.OnError = func(err error) {
			reported = append(reported, err)
			panic("the error handler fails too") // only logged
		}
		opts.OnStateChange = func(StreamState) { panic("state handler failure") } // only logged
		s, logs := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		for range 3 {
			srv.conn(0).send(frames["tf"])
		}
		srv.conn(0).send(frames["hk"])
		synctest.Wait()
		if len(reported) != 2 || !strings.Contains(reported[0].Error(), "boom") || !errors.Is(reported[1], sentinel) {
			t.Fatalf("OnError got %v, want the two handler panics", reported)
		}
		if h.count("touchline tf") != 1 || h.count("message tf") != 3 {
			t.Errorf("handlers %q: the stream did not continue after the panics", h.all())
		}
		if s.State() != StreamStateConnected || s.HeartbeatAcks() != 1 {
			t.Errorf("state %s, heartbeat acks %d", s.State(), s.HeartbeatAcks())
		}
		errs := logs.of(logStream, slog.LevelError)
		for _, want := range []string{"OnTouchline handler panicked (string)", "OnError handler panicked (string)",
			"OnStateChange handler panicked (string)"} {
			if !slices.Contains(errs, want) {
				t.Errorf("error records %q lack %q", errs, want)
			}
		}
		for _, r := range errs {
			if strings.Contains(r, "boom") {
				t.Errorf("a panic value was logged: %q", r)
			}
		}
	})
}

func TestStreamBlockedHandlerNeverBlocksReadingOrHeartbeats(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		release := make(chan struct{})
		srv := newPipeWSServer(t)
		var seen atomic.Int32
		opts := StreamOptions{OnTouchline: func(StreamMessage) {
			if seen.Add(1) == 1 {
				<-release // blocks until the test releases it
			}
		}}
		s, logs := newTestStream(t, srv, &opts, nil)
		loopDone := make(chan []string, 1)
		go func() {
			var got []string
			for msg, err := range s.Messages(context.Background()) {
				if err != nil {
					got = append(got, "error "+err.Error())
					continue
				}
				got = append(got, msg.MessageType())
			}
			loopDone <- got
		}()
		synctest.Wait() // the loop has started
		startOrFail(t, s)
		for range 3 {
			srv.conn(0).send(frames["tf"])
		}
		time.Sleep(95 * time.Second) // three heartbeat intervals with the handler blocked
		if s.HeartbeatAcks() != 3 || s.State() != StreamStateConnected || srv.count() != 1 {
			t.Fatalf("heartbeat acks %d, state %s, connections %d: the reader was blocked",
				s.HeartbeatAcks(), s.State(), srv.count())
		}
		srv.conn(0).send(frames["om"])
		synctest.Wait()
		if snap, err := s.Snapshot("NSE|22"); err != nil || snap["lp"] != "1156.50" {
			t.Errorf("snapshot %v, %v", snap, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		err := s.Stop(ctx)
		if took := time.Since(start); took != time.Second {
			t.Errorf("Stop took %v, want its context's 1s", took)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Stop = %v, want the context's error", err)
		}
		if s.State() != StreamStateClosed {
			t.Errorf("state %s", s.State())
		}
		// The loop still gets every message received, the one in the blocked handler included, then ends.
		if got := <-loopDone; !slices.Equal(got, []string{"tf", "tf", "tf", "om"}) {
			t.Errorf("loop got %q", got)
		}
		warned := false
		for _, w := range logs.of(logStream, slog.LevelWarn) {
			warned = warned || strings.Contains(w, "the remaining handlers were abandoned")
		}
		if !warned {
			t.Errorf("no WARNING about the abandoned handlers: %q", logs.of(logStream, slog.LevelWarn))
		}
		close(release) // the dispatcher ends once the handler returns
		synctest.Wait()
		if seen.Load() != 1 {
			t.Errorf("OnTouchline ran %d times, want 1 (nothing after Stop)", seen.Load())
		}
	})
}

func TestStreamStopInsideAHandlerReturnsAtOnce(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		h := newHandlerLog()
		var s *TradeSmartStream
		var stopErr error
		var stopTook time.Duration
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		opts.OnTouchline = func(m StreamMessage) {
			h.add("touchline " + m.MessageType())
			start := time.Now()
			stopErr = s.Stop(context.Background())
			stopTook = time.Since(start)
			_ = s.Close() // also at once
		}
		s, _ = newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		for range 3 {
			srv.conn(0).send(frames["tf"])
		}
		synctest.Wait()
		if stopErr != nil || stopTook != 0 {
			t.Errorf("Stop inside a handler = %v after %v, want nil at once", stopErr, stopTook)
		}
		if err := s.Run(context.Background()); err != nil {
			t.Errorf("Run after the stop: %v", err)
		}
		if s.State() != StreamStateClosed {
			t.Errorf("state %s", s.State())
		}
		if n := h.count("touchline tf"); n != 1 {
			t.Errorf("OnTouchline ran %d times, want 1", n)
		}
		if h.count("disconnect") != 1 {
			t.Errorf("handlers %q", h.all())
		}
	})
}

func TestStreamStopOutsideCutsAHandlerStartedCloseAtItsContext(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		var s *TradeSmartStream
		srv := newPipeWSServer(t)
		opts := StreamOptions{OnTouchline: func(StreamMessage) { _ = s.Stop(context.Background()) }}
		s, _ = newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		synctest.Wait()
		// The next frame the server reads makes it stop reading: the closing handshake is never answered.
		srv.setScript(func(*wsServerConn, string) { srv.stall() })
		if err := s.SubscribeOrders(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		srv.conn(0).send(frames["tf"])
		synctest.Wait() // the close the handler started waits for the handshake (up to 2 s)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := s.Stop(ctx)
		if took := time.Since(start); took != 100*time.Millisecond {
			t.Errorf("Stop took %v, want 100ms", took)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Stop = %v, want the context's error", err)
		}
		// When Stop returns no goroutine of the stream remains.
		synctest.Wait()
		if took := time.Since(start); took != 100*time.Millisecond {
			t.Errorf("the stream's goroutines ended %v after Stop started, want with it", took)
		}
		if !s.goroutinesEnded() {
			t.Error("a goroutine of the stream still runs after Stop returned")
		}
	})
}

func TestStreamSubscribeInsideAHandler(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		var s *TradeSmartStream
		var subErr error
		srv := newPipeWSServer(t)
		opts := StreamOptions{OnTouchline: func(StreamMessage) {
			subErr = s.SubscribeTouchline(context.Background(), ScripKey{Exchange: "NSE", Token: "23"})
		}}
		s, _ = newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		srv.conn(0).send(frames["tf"])
		synctest.Wait()
		if subErr != nil {
			t.Fatalf("SubscribeTouchline inside a handler: %v", subErr)
		}
		if got := srv.conn(0).received(); !slices.Contains(got, `{"t":"t","k":"NSE|23"}`) {
			t.Errorf("frames %q: the subscription was not sent", got)
		}
	})
}

func TestStreamRunAndMessagesInsideAHandlerAreErrors(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		var s *TradeSmartStream
		var runErr, loopErr error
		loops := 0
		srv := newPipeWSServer(t)
		opts := StreamOptions{OnTouchline: func(StreamMessage) {
			runErr = s.Run(context.Background())
			for _, err := range s.Messages(context.Background()) {
				loops++
				loopErr = err
			}
		}}
		s, _ = newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		srv.conn(0).send(frames["tf"])
		synctest.Wait()
		var base *TradeSmartError
		if !errors.As(runErr, &base) || !strings.Contains(runErr.Error(), "handler") {
			t.Errorf("Run inside a handler = %v, want a *TradeSmartError", runErr)
		}
		if loops != 1 || !errors.As(loopErr, &base) {
			t.Errorf("a loop inside a handler yielded %d times, last %v; want one error", loops, loopErr)
		}
		if s.State() != StreamStateConnected {
			t.Errorf("state %s", s.State())
		}
	})
}

func TestStreamRunReturnsTheTerminalErrorAfterOnError(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		h := newHandlerLog()
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		s, _ := newTestStream(t, srv, &opts, func(c *ClientConfig) {
			zero := 0
			c.ReconnectMaxAttempts = &zero
		})
		startOrFail(t, s)
		srv.conn(0).send(frames["tf"])
		synctest.Wait()
		srv.conn(0).drop()
		var network *NetworkError
		if err := s.Run(context.Background()); !errors.As(err, &network) {
			t.Fatalf("Run = %v, want the terminal *NetworkError", err)
		}
		got := h.all()
		at := slices.Index(got, "error reconnect attempts exhausted")
		if at < 0 || at < slices.Index(got, "message tf") || at < slices.Index(got, "state CLOSED") {
			t.Errorf("handlers %q: OnError gets the terminal error after the earlier messages", got)
		}
	})
}

func TestStreamRunStopsTheStreamWhenItsContextEnds(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Run = %v, want the context's error", err)
		}
		if s.State() != StreamStateClosed {
			t.Errorf("state %s after Run returned", s.State())
		}
	})
}

func TestStreamStartTimesOutWithTheDefaultTimeout(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		srv.hangHandshakes()
		s, _ := newTestStream(t, srv, nil, func(c *ClientConfig) { c.WsAuthTimeout = time.Minute })
		s.startTimeout = 3 * time.Second
		start := time.Now()
		err := s.Start(context.Background())
		var timeout *RequestTimeoutError
		if !errors.As(err, &timeout) || err.Error() != "Stream did not connect within 3.0s" {
			t.Fatalf("Start = %v, want the *RequestTimeoutError", err)
		}
		if took := time.Since(start); took != 3*time.Second {
			t.Errorf("Start took %v", took)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		other, _ := newTestStream(t, srv, nil, nil)
		if err := other.Start(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Start with a deadline = %v, want the context's error", err)
		}
	})
}

func TestStreamStartTwiceAndAfterStopAreRefused(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, nil)
		startOrFail(t, s)
		var base *TradeSmartError
		if err := s.Start(context.Background()); !errors.As(err, &base) {
			t.Errorf("a second Start = %v", err)
		}
		if err := s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := s.Stop(context.Background()); err != nil {
			t.Errorf("a second Stop = %v", err)
		}
		if err := s.SubscribeOrders(context.Background()); !errors.As(err, &base) {
			t.Errorf("SubscribeOrders after Stop = %v", err)
		}
		never, _ := newTestStream(t, srv, nil, nil)
		if err := never.Close(); err != nil {
			t.Fatal(err)
		}
		if err := never.Start(context.Background()); !errors.As(err, &base) {
			t.Errorf("Start after Close = %v", err)
		}
	})
}

// A handler that subscribes and stops while ticks keep arriving, over real loopback: nothing deadlocks and
// no goroutine is left behind.
func TestStreamHandlerSubscribesAndStopsWhileTicksArrive(t *testing.T) {
	checkNoLeaks(t)
	srv := newLoopbackWSServer(t)
	h := newHandlerLog()
	var s *TradeSmartStream
	var ticks atomic.Int32
	opts := StreamOptions{
		OnTouchline: func(StreamMessage) {
			n := ticks.Add(1)
			_ = s.SubscribeTouchline(context.Background(), ScripKey{Exchange: "NSE", Token: strconv.Itoa(int(n))})
			if n == 50 {
				_ = s.Stop(context.Background())
			}
		},
		OnStateChange: func(st StreamState) { h.add(string(st)) },
	}
	s, _ = newTestStream(t, srv, &opts, nil)
	startOrFail(t, s)
	srv.waitFor(t, "the connection", func() bool { return srv.count() == 1 })
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for i := range 500 {
			srv.conn(0).send(`{"t":"tf","e":"NSE","tk":"22","lp":"` + strconv.Itoa(i) + `"}`)
		}
	}()
	h.waitFor(t, "CLOSED", func() bool { return h.count(string(StreamStateClosed)) == 1 })
	<-sent
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := ticks.Load(); n < 50 {
		t.Errorf("OnTouchline ran %d times, want at least 50", n)
	}
}

// goroutinesEnded reports whether every goroutine of the stream has ended: the engine's, the dispatcher
// and a close started from a handler.
func (s *TradeSmartStream) goroutinesEnded() bool {
	closed := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	s.mu.Lock()
	closer := s.closerDone
	s.mu.Unlock()
	return closed(s.engine.done) && closed(s.dispatcherExited) && (closer == nil || closed(closer))
}

// Stop with a context that has already ended (for example a signal's, deferred): no handler was running when
// Stop was called, so the stop's own OnStateChange(CLOSED) and OnDisconnect still run, nothing is abandoned
// and every goroutine of the stream has ended when Stop returns.
func TestStreamStopWithAnEndedContextStillRunsTheStopHandlers(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newHandlerLog()
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		s, logs := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		synctest.Wait() // the connect handlers have run; none is running
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := s.Stop(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Stop = %v, want nil or the context's error", err)
		}
		if !s.goroutinesEnded() {
			t.Error("a goroutine of the stream still runs after Stop returned")
		}
		want := []string{"state CONNECTING", "state AUTHENTICATING", "state CONNECTED", "connect", "state CLOSED", "disconnect"}
		if got := h.all(); !slices.Equal(got, want) {
			t.Errorf("handlers ran %q, want %q", got, want)
		}
		for _, w := range logs.of(logStream, slog.LevelWarn) {
			if strings.Contains(w, "abandoned") {
				t.Errorf("WARNING %q: no handler was running", w)
			}
		}
	})
}

// Stop with an ended context and a stop handler that never returns (OnDisconnect waits for something the
// caller does only after Stop): Stop gives up on it after the grace, with the WARNING, and every goroutine of
// the stream but the one inside the user's handler has ended.
func TestStreamStopGivesUpOnABlockedStopHandlerAfterTheGrace(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		never := make(chan struct{})
		h := newHandlerLog()
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		opts.OnDisconnect = func() {
			h.add("disconnect")
			<-never
		}
		s, logs := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		synctest.Wait() // the connect handlers have run; none is running
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		start := time.Now()
		err := s.Stop(ctx)
		if took := time.Since(start); took != stopHandlerGrace {
			t.Errorf("Stop took %v, want the grace of %v", took, stopHandlerGrace)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Stop = %v, want the context's error", err)
		}
		if h.count("disconnect") != 1 {
			t.Errorf("handlers %q, want OnDisconnect called once", h.all())
		}
		warned := false
		for _, w := range logs.of(logStream, slog.LevelWarn) {
			warned = warned || strings.Contains(w, "the remaining handlers were abandoned")
		}
		if !warned {
			t.Errorf("no WARNING about the abandoned handlers: %q", logs.of(logStream, slog.LevelWarn))
		}
		synctest.Wait()
		closed := func(ch <-chan struct{}) bool {
			select {
			case <-ch:
				return true
			default:
				return false
			}
		}
		s.mu.Lock()
		closer := s.closerDone
		s.mu.Unlock()
		if !closed(s.engine.done) || (closer != nil && !closed(closer)) {
			t.Error("a goroutine of the stream other than the blocked handler's still runs")
		}
		if closed(s.dispatcherExited) {
			t.Error("the dispatcher ended although the user's handler never returned")
		}
		close(never) // the handler returns; its goroutine ends with it
		synctest.Wait()
		if !s.goroutinesEnded() {
			t.Error("a goroutine of the stream still runs after the handler returned")
		}
	})
}

// Stop while OnMessage runs: the message's other handlers (here an OnTouchline that would block) are not
// called once Stop was called, and Stop returns.
func TestStreamStopSkipsTheRestOfTheMessageHandlers(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		release := make(chan struct{})
		never := make(chan struct{})
		defer close(never)
		var touched atomic.Int32
		srv := newPipeWSServer(t)
		opts := StreamOptions{
			OnMessage: func(StreamMessage) { <-release },
			OnTouchline: func(StreamMessage) {
				touched.Add(1)
				<-never
			},
		}
		s, _ := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		srv.conn(0).send(frames["tf"])
		synctest.Wait() // OnMessage is running
		stopped := make(chan error, 1)
		go func() { stopped <- s.Stop(context.Background()) }()
		synctest.Wait() // Stop was called and waits for the dispatcher
		close(release)
		if err := <-stopped; err != nil {
			t.Errorf("Stop = %v", err)
		}
		if n := touched.Load(); n != 0 {
			t.Errorf("OnTouchline ran %d times after Stop was called, want 0", n)
		}
		if !s.goroutinesEnded() {
			t.Error("a goroutine of the stream still runs after Stop returned")
		}
	})
}

// A handler that ends the dispatch goroutine (runtime.Goexit) ends the stream: the socket is closed, Run and
// the range loop report a *TradeSmartError, and every goroutine of the stream ends.
func TestStreamHandlerGoexitEndsTheStreamWithAnError(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		opts := StreamOptions{OnConnect: func() { runtime.Goexit() }}
		s, logs := newTestStream(t, srv, &opts, nil)
		loopErr := make(chan error, 1)
		go func() {
			var last error
			for _, err := range s.Messages(context.Background()) {
				last = err
			}
			loopErr <- last
		}()
		synctest.Wait() // the loop has started
		startOrFail(t, s)
		err := s.Run(context.Background())
		var base *TradeSmartError
		if !errors.As(err, &base) || !strings.Contains(err.Error(), "ended the dispatch goroutine") {
			t.Fatalf("Run = %v (%T), want the *TradeSmartError of the ended dispatch goroutine", err, err)
		}
		if got := <-loopErr; got == nil || got.Error() != err.Error() {
			t.Errorf("the loop ended with %v, want %v", got, err)
		}
		synctest.Wait()
		if s.State() != StreamStateClosed {
			t.Errorf("state %s, want CLOSED (the socket is closed)", s.State())
		}
		if !s.goroutinesEnded() {
			t.Error("a goroutine of the stream still runs")
		}
		if err := s.Stop(context.Background()); err != nil {
			t.Errorf("Stop after the end: %v", err)
		}
		warned := false
		for _, w := range logs.of(logStream, slog.LevelWarn) {
			warned = warned || strings.Contains(w, "ended the dispatch goroutine")
		}
		if !warned {
			t.Errorf("no WARNING: %q", logs.of(logStream, slog.LevelWarn))
		}
	})
}

func TestStreamNoHandlerRunsAfterTheHandlersWereAbandoned(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		h := newHandlerLog()
		release := make(chan struct{})
		srv := newPipeWSServer(t)
		opts := recordingHandlers(h)
		opts.OnMessage = func(StreamMessage) { <-release }
		s, _ := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		srv.conn(0).send(frames["tf"])
		synctest.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := s.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Stop = %v", err)
		}
		before := h.all()
		close(release)
		synctest.Wait()
		if got := h.all(); len(got) != len(before) {
			t.Errorf("handlers ran after they were abandoned: %q", got[len(before):])
		}
	})
}
