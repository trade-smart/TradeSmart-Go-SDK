package tradesmart

import (
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
)

// backlogWire parses one JSON object for the backlog tests.
func backlogWire(t *testing.T, text string) (StreamMessage, *RawObject) {
	t.Helper()
	tree, err := parseJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	wire := tree.(*RawObject)
	msg, _ := parseStreamMessage(wire, newParseContext())
	return msg, wire
}

func TestBacklogRebuildsAMergedMessageAsItsModel(t *testing.T) {
	b := newBacklog(1, newSDKLog(nil))
	b.put(backlogWire(t, `{"t":"tf","e":"NSE","tk":"22","lp":"1.00","v":"10"}`))
	b.put(backlogWire(t, `{"t":"tf","e":"NSE","tk":"22","lp":"2.50"}`))
	item, status := b.tryTake()
	if status != takeItem {
		t.Fatalf("status %v", status)
	}
	feed, ok := item.msg.(*TouchlineFeed)
	if !ok {
		t.Fatalf("message %T, want *TouchlineFeed", item.msg)
	}
	if feed.LastPrice == nil || feed.LastPrice.String() != "2.5" || feed.Volume == nil || feed.Volume.String() != "10" {
		t.Errorf("merged feed lp %v v %v, want 2.50 and 10", feed.LastPrice, feed.Volume)
	}
	if _, status := b.tryTake(); status != takeEmpty {
		t.Errorf("status %v after the only entry, want empty", status)
	}
}

func TestBacklogControlEntryIsABarrier(t *testing.T) {
	b := newBacklog(1, newSDKLog(nil))
	b.put(backlogWire(t, `{"t":"tf","e":"NSE","tk":"22","lp":"1"}`))
	b.putControl(&streamControl{kind: controlConnect})
	b.put(backlogWire(t, `{"t":"tf","e":"NSE","tk":"22","lp":"2"}`))
	items := b.drain()
	if len(items) != 3 || items[1].ctl == nil || items[1].ctl.kind != controlConnect || b.mergedCount() != 0 {
		t.Fatalf("items %+v, merged %d: nothing merges across a control entry", items, b.mergedCount())
	}
}

func TestBacklogCanCarry(t *testing.T) {
	b := newBacklog(1, newSDKLog(nil))
	cases := []struct {
		feed, key string
		want      bool
	}{
		{"tf", "lp", true}, {"tf", "bp1", true}, {"tf", "bp2", false}, {"tf", "zz", false},
		{"df", "bp2", true}, {"df", "lp", true}, {"df", "oi", true}, {"df", "zz", false},
	}
	for _, c := range cases {
		if got := b.canCarry(c.feed, c.key); got != c.want {
			t.Errorf("canCarry(%q, %q) = %v, want %v", c.feed, c.key, got, c.want)
		}
	}
}

func TestBacklogEndKeepsTheFirstTerminalErrorAfterTheEntries(t *testing.T) {
	b := newBacklog(5, newSDKLog(nil))
	b.put(backlogWire(t, `{"t":"om","norenordno":"1"}`))
	first := errors.New("first")
	b.end(first)
	b.end(errors.New("second"))
	b.put(backlogWire(t, `{"t":"om","norenordno":"2"}`)) // after the end: dropped
	if _, status := b.tryTake(); status != takeItem {
		t.Fatalf("status %v, want the entry put before the end", status)
	}
	if _, status := b.tryTake(); status != takeEnded {
		t.Fatalf("status %v, want ended", status)
	}
	if !errors.Is(b.terminalError(), first) {
		t.Errorf("terminal %v, want the first", b.terminalError())
	}
}

func TestBacklogNextWaitsForAnEntryOrItsDoneChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBacklog(5, newSDKLog(slog.New(newLogRecorder())))
		got := make(chan takeStatus, 1)
		go func() {
			_, status := b.next(nil)
			got <- status
		}()
		synctest.Wait()
		select {
		case s := <-got:
			t.Fatalf("next returned %v on an empty backlog", s)
		default:
		}
		time.Sleep(time.Second)
		b.put(backlogWire(t, `{"t":"om"}`))
		if s := <-got; s != takeItem {
			t.Errorf("status %v, want an item", s)
		}
		done := make(chan struct{})
		go func() {
			_, status := b.next(done)
			got <- status
		}()
		synctest.Wait()
		close(done)
		if s := <-got; s != takeCancelled {
			t.Errorf("status %v, want cancelled", s)
		}
		go func() {
			_, status := b.next(nil)
			got <- status
		}()
		synctest.Wait()
		b.end(nil)
		if s := <-got; s != takeEnded {
			t.Errorf("status %v, want ended", s)
		}
	})
}
