package tradesmart

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Several clients for several accounts in one process, placing orders from many goroutines at once: each
// client keeps its own rate windows, connection pool, token and logger, so one account's 11th order in a
// second waits while the other account's orders go through.

// arrival is one order request as the server saw it.
type arrival struct {
	at            time.Time
	authorization string
	body          string
}

func TestTwoClientsKeepTheirOwnRateWindowsAndTokens(t *testing.T) {
	checkNoLeaks(t)
	var mu sync.Mutex
	arrivals := map[string][]arrival{} // by the uid in the body
	orderIDs := map[string]string{"SYNTHA1": "26111000000001", "SYNTHB1": "26111000000002", "?": "26111000000009"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "unreadable body", http.StatusBadRequest)
			return
		}
		body := string(raw)
		uid := "?"
		for _, id := range []string{"SYNTHA1", "SYNTHB1"} {
			if strings.Contains(body, `"uid":"`+id+`"`) {
				uid = id
			}
		}
		mu.Lock()
		arrivals[uid] = append(arrivals[uid], arrival{at: time.Now(), authorization: r.Header.Get("Authorization"), body: body})
		mu.Unlock()
		// Each account gets its own order id back, so each client's outcome lines name its own orders.
		_, _ = w.Write([]byte(`{"stat":"Ok","norenordno":"` + orderIDs[uid] + `"}`))
	}))
	defer srv.Close()

	accounts := map[string]string{"SYNTHA1": "synthetic-token-a", "SYNTHB1": "synthetic-token-b"}
	clients := map[string]*TradeSmart{}
	logs := map[string]*logRecorder{} // each client its own logger
	for id, token := range accounts {
		cfg := DefaultConfig()
		cfg.BaseURL = loopbackURL(t, srv.URL)
		logs[id] = newLogRecorder()
		c, err := newWithDeps(id, &Options{AccessToken: NewSecret(token), Config: &cfg, Logger: slog.New(logs[id])}, nil, testEnv(t))
		if err != nil {
			t.Fatal(err)
		}
		clients[id] = c
	}

	const orders, workers = 11, 8
	start := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, 2*orders)
	for _, c := range clients {
		jobs := make(chan int, orders)
		for i := range orders {
			jobs <- i
		}
		close(jobs)
		for range workers {
			wg.Go(func() {
				for range jobs {
					if _, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}, {"qty", "1"}}, nil); err != nil {
						errs <- err
					}
				}
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("an order failed: %v", err)
	}
	for _, c := range clients {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	for id, token := range accounts {
		got := arrivals[id]
		if len(got) != orders {
			t.Fatalf("%s: %d orders arrived, want %d", id, len(got), orders)
		}
		for _, a := range got {
			if a.authorization != "Bearer "+token {
				t.Errorf("%s: an order carried another client's token", id)
			}
		}
		slices.SortFunc(got, func(a, b arrival) int { return a.at.Compare(b.at) })
		// The first ten fit this client's window at once, whatever the other client sends.
		if tenth := got[9].at.Sub(start); tenth > 700*time.Millisecond {
			t.Errorf("%s: the 10th order arrived %v after the start; the other client's orders held it up", id, tenth)
		}
		// The 11th waited for this client's own one-second window.
		if eleventh := got[10].at.Sub(start); eleventh < time.Second {
			t.Errorf("%s: the 11th order arrived %v after the start, inside the first second", id, eleventh)
		}
	}
	// Each client's logger saw exactly its own 11 outcome lines.
	for id := range accounts {
		lines := logs[id].of(logOrders, slog.LevelInfo)
		if len(lines) != orders {
			t.Fatalf("%s: %d outcome lines, want %d: %q", id, len(lines), orders, lines)
		}
		for _, line := range lines {
			if !strings.HasPrefix(line, "PlaceOrder accepted order_id="+orderIDs[id]+" in ") {
				t.Errorf("%s: outcome line %q is not one of its own orders", id, line)
			}
		}
	}
	if stray := arrivals["?"]; len(stray) != 0 {
		t.Fatalf("%d orders carried no known uid", len(stray))
	}
}
