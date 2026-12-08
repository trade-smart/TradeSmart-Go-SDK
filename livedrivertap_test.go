//go:build livedriver

package tradesmart

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
)

// tapLog records what a WireTap was told, in order. Safe for concurrent use (OnSend runs on a net/http
// goroutine).
type tapLog struct {
	mu      sync.Mutex
	sends   []string
	writes  []bool
	entries []WireEntry
}

func (l *tapLog) tap() WireTap {
	return WireTap{
		OnSend: func(endpoint string, stateChanging bool) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.sends = append(l.sends, endpoint)
			l.writes = append(l.writes, stateChanging)
		},
		OnResponse: func(e WireEntry) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.entries = append(l.entries, e)
		},
	}
}

const (
	tapPlaceBody  = `{"request_time":"10:00:00 01-01-2026","stat":"Ok","norenordno":"240101000000001"}`
	tapCancelBody = `{"request_time":"10:00:01 01-01-2026","stat":"Not_Ok","emsg":"Order not found"}`
	tapUserBody   = `{"request_time":"10:00:02 01-01-2026","stat":"Ok","uname":"TEST","uid":"TAPTEST"}`
)

func TestTapRecordsEveryResponseAndSendsNothingExtra(t *testing.T) {
	c, srv, _ := orderClient(t,
		ok(tapPlaceBody), ok(tapUserBody), orderReply{status: http.StatusOK, body: tapCancelBody})
	log := &tapLog{}
	if err := TapResponses(c, log.tap()); err != nil {
		t.Fatalf("TapResponses: %v", err)
	}
	ctx := context.Background()
	id, err := c.PlaceOrder(ctx, limitBuy(PriceText("300")))
	if err != nil || id != "240101000000001" {
		t.Fatalf("PlaceOrder = %q, %v", id, err)
	}
	if _, err := c.Profile(ctx); err != nil {
		t.Fatalf("Profile: %v", err)
	}
	var rejected *OrderRejectedError
	if _, err := c.CancelOrder(ctx, "240101000000001"); !errors.As(err, &rejected) {
		t.Fatalf("CancelOrder error = %v, want *OrderRejectedError", err)
	}
	if got := len(srv.requests()); got != 3 {
		t.Fatalf("the server saw %d requests, want 3 (the tap adds none)", got)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if want := []string{"PlaceOrder", "UserDetails", "CancelOrder"}; !slices.Equal(log.sends, want) {
		t.Errorf("OnSend endpoints = %q, want %q", log.sends, want)
	}
	if want := []bool{true, false, true}; !slices.Equal(log.writes, want) {
		t.Errorf("OnSend stateChanging = %v, want %v", log.writes, want)
	}
	want := []WireEntry{
		{Endpoint: "PlaceOrder", Status: 200, Body: []byte(tapPlaceBody)},
		{Endpoint: "UserDetails", Status: 200, Body: []byte(tapUserBody)},
		{Endpoint: "CancelOrder", Status: 200, Body: []byte(tapCancelBody)},
	}
	if len(log.entries) != len(want) {
		t.Fatalf("%d entries, want %d", len(log.entries), len(want))
	}
	for i, w := range want {
		got := log.entries[i]
		if got.Endpoint != w.Endpoint || got.Status != w.Status || !bytes.Equal(got.Body, w.Body) {
			t.Errorf("entry %d = %s %d %q, want %s %d %q", i, got.Endpoint, got.Status, got.Body,
				w.Endpoint, w.Status, w.Body)
		}
	}
}

func TestTapRecordsAnErrorStatusAndEachReadAttempt(t *testing.T) {
	c, srv, _ := orderClient(t,
		orderReply{status: http.StatusServiceUnavailable, body: `{"stat":"Not_Ok","emsg":"busy"}`}, ok(tapUserBody))
	log := &tapLog{}
	if err := TapResponses(c, log.tap()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Profile(context.Background()); err != nil {
		t.Fatalf("Profile: %v", err)
	}
	attempts := len(srv.requests())
	log.mu.Lock()
	defer log.mu.Unlock()
	if attempts != 2 || len(log.sends) != attempts || len(log.entries) != attempts {
		t.Fatalf("server %d, OnSend %d, entries %d: want one of each per attempt (2)", attempts, len(log.sends),
			len(log.entries))
	}
	if log.entries[0].Status != http.StatusServiceUnavailable || log.entries[1].Status != http.StatusOK {
		t.Errorf("statuses %d, %d", log.entries[0].Status, log.entries[1].Status)
	}
}

func TestTapEntryBodyIsTheTapsOwnCopy(t *testing.T) {
	c, _, _ := orderClient(t, ok(tapPlaceBody), ok(tapPlaceBody))
	var bodies [][]byte
	tap := WireTap{OnResponse: func(e WireEntry) {
		bodies = append(bodies, e.Body)
		for i := range e.Body {
			e.Body[i] = 'x' // the SDK must not see this
		}
	}}
	if err := TapResponses(c, tap); err != nil {
		t.Fatal(err)
	}
	id, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("300")))
	if err != nil || id != "240101000000001" {
		t.Fatalf("PlaceOrder = %q, %v: a tap that changes its copy changed the SDK's body", id, err)
	}
	if len(bodies) != 1 {
		t.Fatalf("%d bodies", len(bodies))
	}
}

func TestTapAnOnResponsePanicReachesTheCallerAndTheClientGoesOn(t *testing.T) {
	c, srv, _ := orderClient(t, ok(tapPlaceBody), ok(tapUserBody))
	armed := true
	if err := TapResponses(c, WireTap{OnResponse: func(WireEntry) {
		if armed {
			armed = false
			panic("tap failed")
		}
	}}); err != nil {
		t.Fatal(err)
	}
	recovered := func() (r any) {
		defer func() { r = recover() }()
		_, _ = c.PlaceOrder(context.Background(), limitBuy(PriceText("300")))
		return nil
	}()
	if recovered != "tap failed" {
		t.Fatalf("recovered %v, want the tap's panic on the caller's goroutine", recovered)
	}
	if _, err := c.Profile(context.Background()); err != nil {
		t.Fatalf("the next call after a tap panic: %v", err)
	}
	if got := len(srv.requests()); got != 2 {
		t.Errorf("server saw %d requests, want 2", got)
	}
}

func TestTapAnOnSendPanicIsRaisedOnTheCaller(t *testing.T) {
	c, srv, _ := orderClient(t, ok(tapPlaceBody))
	if err := TapResponses(c, WireTap{OnSend: func(string, bool) { panic("send hook failed") }}); err != nil {
		t.Fatal(err)
	}
	recovered := func() (r any) {
		defer func() { r = recover() }()
		_, _ = c.PlaceOrder(context.Background(), limitBuy(PriceText("300")))
		return nil
	}()
	if recovered != "send hook failed" {
		t.Fatalf("recovered %v, want the OnSend panic moved to the caller (never a crash on a net/http goroutine)",
			recovered)
	}
	if got := len(srv.requests()); got != 1 {
		t.Errorf("server saw %d requests, want 1", got)
	}
}

func TestTapResponsesRefusesANilClosedOrTappedClient(t *testing.T) {
	if err := TapResponses(nil, WireTap{}); err == nil {
		t.Error("a nil client: no error")
	}
	c, _, _ := orderClient(t, ok(tapPlaceBody))
	if err := TapResponses(c, WireTap{}); err != nil {
		t.Fatalf("first tap: %v", err)
	}
	var cfgErr *ConfigurationError
	if err := TapResponses(c, WireTap{}); !errors.As(err, &cfgErr) {
		t.Errorf("a second tap: %v, want *ConfigurationError", err)
	}
	closed, _, _ := orderClient(t)
	_ = closed.Close()
	if err := TapResponses(closed, WireTap{}); !errors.As(err, &cfgErr) {
		t.Errorf("a closed client: %v, want *ConfigurationError", err)
	}
}

func TestTapCloseClosesTheWrappedTransport(t *testing.T) {
	c, _, _ := orderClient(t, ok(tapPlaceBody))
	if err := TapResponses(c, WireTap{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	var cfgErr *ConfigurationError
	if _, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("300"))); !errors.As(err, &cfgErr) {
		t.Errorf("a call after Close: %v, want the closed-client *ConfigurationError", err)
	}
}
