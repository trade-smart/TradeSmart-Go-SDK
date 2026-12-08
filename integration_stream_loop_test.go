package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// loopResult is what one range loop over Messages saw.
type loopResult struct {
	msgs []StreamMessage
	errs []error
}

// collect ranges over s.Messages(ctx) on its own goroutine until the loop ends, or until it has taken limit
// messages (then it breaks; 0 for no limit).
func collect(ctx context.Context, s *TradeSmartStream, limit int) <-chan loopResult {
	out := make(chan loopResult, 1)
	go func() {
		var r loopResult
		for msg, err := range s.Messages(ctx) {
			if err != nil {
				r.errs = append(r.errs, err)
				continue
			}
			r.msgs = append(r.msgs, msg)
			if limit > 0 && len(r.msgs) == limit {
				break
			}
		}
		out <- r
	}()
	return out
}

func types(msgs []StreamMessage) string {
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(m.MessageType())
	}
	return b.String()
}

// lastPrice is the lp text of a touchline feed's wire object.
func lastPrice(t *testing.T, m StreamMessage) string {
	t.Helper()
	feed, ok := m.(*TouchlineFeed)
	if !ok {
		t.Fatalf("message %T, want *TouchlineFeed", m)
	}
	lp, _ := feed.Raw.Get("lp")
	text, _ := lp.(string)
	return text
}

func TestStreamLoopReceivesMessagesInOrderAndEndsAfterStop(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, nil)
		loop := collect(context.Background(), s, 0)
		synctest.Wait()
		startOrFail(t, s)
		for _, k := range []string{"tk", "tf", "hk", "df", "om", "pm"} {
			srv.conn(0).send(frames[k])
		}
		synctest.Wait()
		if err := s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		r := <-loop
		if got := types(r.msgs); got != "tk,tf,df,om,pm" || len(r.errs) != 0 {
			t.Errorf("loop got %s, errors %v; want tk,tf,df,om,pm and no error", got, r.errs)
		}
		// A loop over a stopped stream ends at once.
		if r := <-collect(context.Background(), s, 0); len(r.msgs) != 0 || len(r.errs) != 0 {
			t.Errorf("a loop after Stop got %d messages, errors %v", len(r.msgs), r.errs)
		}
	})
}

// A loop that breaks early leaves the stream running: the reader is never blocked, and the ticks that arrive
// wait under the backlog rule for the next loop.
func TestStreamLoopThatBreaksNeverBlocksTheReaderAndWaitingTicksMerge(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		s, logs := newTestStream(t, srv, nil, nil)
		startOrFail(t, s)
		tick := func(i int) string { return `{"t":"tf","e":"NSE","tk":"22","lp":"` + strconv.Itoa(i) + `"}` }
		loop := collect(context.Background(), s, 3)
		synctest.Wait() // the loop has started: from now on messages are kept for it
		for i := 1; i <= 3; i++ {
			srv.conn(0).send(tick(i))
		}
		if r := <-loop; len(r.msgs) != 3 || len(r.errs) != 0 {
			t.Fatalf("the first loop got %d messages, errors %v", len(r.msgs), r.errs)
		}
		for i := 4; i <= 5003; i++ {
			srv.conn(0).send(tick(i)) // each send returns once the reader has read the frame
		}
		time.Sleep(65 * time.Second)
		if s.HeartbeatAcks() != 2 || s.State() != StreamStateConnected || srv.count() != 1 {
			t.Fatalf("heartbeat acks %d, state %s, connections %d: the reader was blocked",
				s.HeartbeatAcks(), s.State(), srv.count())
		}
		ctx, cancel := context.WithCancel(context.Background())
		second := collect(ctx, s, 0)
		synctest.Wait()
		cancel()
		r := <-second
		n := len(r.msgs)
		if n == 0 || n > 1000 {
			t.Fatalf("the second loop got %d messages, want at most the backlog limit (1000)", n)
		}
		previous := 3
		for _, m := range r.msgs {
			lp, _ := strconv.Atoi(lastPrice(t, m))
			if lp <= previous {
				t.Fatalf("lp %d after %d: values out of arrival order", lp, previous)
			}
			previous = lp
		}
		if previous != 5003 {
			t.Errorf("the last lp delivered is %d, want the latest (5003)", previous)
		}
		if merged := s.queue.mergedCount() + s.loop.mergedCount(); merged != int64(5000-n) {
			t.Errorf("merged %d, want %d", merged, 5000-n)
		}
		if len(r.errs) != 1 || !errors.Is(r.errs[0], context.Canceled) {
			t.Errorf("the cancelled loop yielded errors %v, want its context's error once", r.errs)
		}
		names := backlogWarningNames(logs)
		if len(names) < 2 || names[0] != "merging_started" || names[len(names)-1] != "caught_up" {
			t.Errorf("backlog warnings %q", names)
		}
	})
}

func TestStreamSecondConcurrentLoopYieldsOneErrorAndEnds(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, nil)
		startOrFail(t, s)
		first := collect(context.Background(), s, 1)
		synctest.Wait()
		r := <-collect(context.Background(), s, 0)
		var base *TradeSmartError
		if len(r.msgs) != 0 || len(r.errs) != 1 || !errors.As(r.errs[0], &base) {
			t.Fatalf("the second loop got %d messages, errors %v; want exactly one error", len(r.msgs), r.errs)
		}
		srv.conn(0).send(frames["tf"])
		if r := <-first; types(r.msgs) != "tf" {
			t.Errorf("the first loop got %s", types(r.msgs))
		}
		// Once the first loop has ended, another may start.
		again := collect(context.Background(), s, 1)
		synctest.Wait()
		srv.conn(0).send(frames["om"])
		if r := <-again; types(r.msgs) != "om" || len(r.errs) != 0 {
			t.Errorf("a later loop got %s, %v", types(r.msgs), r.errs)
		}
	})
}

func TestStreamLoopYieldsTheTerminalErrorAfterEarlierMessages(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, func(c *ClientConfig) {
			zero := 0
			c.ReconnectMaxAttempts = &zero
		})
		loop := collect(context.Background(), s, 0)
		synctest.Wait()
		startOrFail(t, s)
		srv.conn(0).send(frames["tf"])
		srv.conn(0).send(frames["om"])
		synctest.Wait()
		srv.conn(0).drop()
		r := <-loop
		var network *NetworkError
		if types(r.msgs) != "tf,om" || len(r.errs) != 1 || !errors.As(r.errs[0], &network) {
			t.Fatalf("loop got %s, errors %v; want tf,om then the terminal *NetworkError", types(r.msgs), r.errs)
		}
		if r := <-collect(context.Background(), s, 0); len(r.errs) != 1 || !errors.As(r.errs[0], &network) {
			t.Errorf("a loop after the end yielded %v, want the terminal error", r.errs)
		}
	})
}

func TestStreamHandlersSeeEachMessageBeforeTheLoop(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newHandlerLog()
		srv := newPipeWSServer(t)
		opts := StreamOptions{OnTouchline: func(m StreamMessage) {
			lp, _ := m.(*TouchlineFeed).Raw.Get("lp")
			time.Sleep(time.Second) // a slow handler: the loop still waits for it
			h.add("handler " + lp.(string))
		}}
		s, _ := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		loopDone := make(chan struct{})
		go func() {
			defer close(loopDone)
			for msg, err := range s.Messages(context.Background()) {
				if err == nil {
					h.add("loop " + lastPrice(t, msg))
				}
			}
		}()
		synctest.Wait()
		for i := range 3 {
			srv.conn(0).send(`{"t":"tf","e":"NSE","tk":"22","lp":"` + strconv.Itoa(i) + `"}`)
		}
		time.Sleep(5 * time.Second)
		if err := s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		<-loopDone
		want := "handler 0,loop 0,handler 1,loop 1,handler 2,loop 2"
		if got := strings.Join(h.all(), ","); got != want {
			t.Errorf("order %s, want %s", got, want)
		}
	})
}

func TestStreamNeverStartedLoopKeepsNothing(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, nil)
		seq := s.Messages(context.Background()) // never ranged over
		_ = seq
		startOrFail(t, s)
		for range 10 {
			srv.conn(0).send(frames["tf"])
		}
		synctest.Wait()
		if s.queue.length() != 0 || s.loop.length() != 0 {
			t.Errorf("messages kept without a consumer: %d waiting, %d for the loop", s.queue.length(), s.loop.length())
		}
	})
}

func TestStreamLoopsAndHandlersLogNoToken(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		h := newHandlerLog()
		opts := recordingHandlers(h)
		s, logs := newTestStream(t, srv, &opts, nil)
		startOrFail(t, s)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		noTokenInLogs(t, logs)
		for _, r := range logs.all() {
			if r.level >= slog.LevelError {
				t.Errorf("error record %q", r.msg)
			}
		}
		if strings.Contains(s.String(), testToken) {
			t.Error("String shows the token")
		}
	})
}
