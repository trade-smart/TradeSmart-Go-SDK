package tradesmart

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// waitRecords decodes the JSON records in buf whose message is "rate limit wait".
func waitRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("not a JSON record: %v: %s", err, line)
		}
		if record["msg"] == "rate limit wait" {
			out = append(out, record)
		}
	}
	return out
}

func TestRateLimitWaitIsLoggedAtDebug(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		r := newRateLimiter(configWith(nil), newSDKLog(jsonLogger(&buf)))
		acquireAtOnce(t, r, rateGroupOptionChain, "GetOptionChain", 5)
		if got := waitRecords(t, &buf); len(got) != 0 {
			t.Fatalf("records without a wait: %v", got)
		}
		took, err := acquireTimed(context.Background(), r, rateGroupOptionChain, "GetOptionChain")
		if err != nil || took != time.Second {
			t.Fatalf("sixth call took %v, err %v; want a 1s wait", took, err)
		}
		records := waitRecords(t, &buf)
		if len(records) != 1 {
			t.Fatalf("%d wait records, want 1: %s", len(records), buf.String())
		}
		record := records[0]
		keys := make([]string, 0, len(record))
		for k := range record {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if want := []string{"endpoint", "level", "logger", "msg", "time", "wait"}; !slices.Equal(keys, want) {
			t.Errorf("record keys %q, want %q", keys, want)
		}
		if record["level"] != "DEBUG" || record["logger"] != "tradesmart.transport" ||
			record["endpoint"] != "GetOptionChain" || record["wait"] != float64(time.Second) {
			t.Errorf("record %v", record)
		}
	})
}

func TestRateLimitNoWaitRecordWhenRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		raise := newRateLimiter(configWith(func(c *ClientConfig) { c.RateLimitMode = RateLimitRaise }),
			newSDKLog(jsonLogger(&buf)))
		acquireAtOnce(t, raise, rateGroupOptionChain, "GetOptionChain", 5)
		if err := raise.acquire(context.Background(), rateGroupOptionChain, "GetOptionChain"); err == nil {
			t.Fatal("raise mode: the sixth call was allowed")
		}
		capped := newRateLimiter(configWith(func(c *ClientConfig) {
			c.OrderRateLimitPerSecond = 1
			c.OrderRateLimitMaxWait = 100 * time.Millisecond
		}), newSDKLog(jsonLogger(&buf)))
		acquireAtOnce(t, capped, rateGroupOrders, "PlaceOrder", 1)
		if err := capped.acquire(context.Background(), rateGroupOrders, "PlaceOrder"); err == nil {
			t.Fatal("an order over its maximum wait was allowed")
		}
		if got := waitRecords(t, &buf); len(got) != 0 {
			t.Errorf("wait records for refused calls: %v", got)
		}
	})
}
