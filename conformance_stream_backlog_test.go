package tradesmart

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// backlogWarningNames maps the backlog's WARNING texts to the names the vectors use.
func backlogWarningNames(logs *logRecorder) []string {
	names := []string{}
	for _, msg := range logs.of(logStream, slog.LevelWarn) {
		switch {
		case strings.HasPrefix(msg, "Stream consumer is falling behind"):
			names = append(names, "merging_started")
		case strings.HasPrefix(msg, "Stream consumer caught up"):
			names = append(names, "caught_up")
		default:
			names = append(names, msg)
		}
	}
	return names
}

// rawObjectMap returns the keys and values of a wire object, for comparing objects whatever their key order.
func rawObjectMap(o *RawObject) map[string]any {
	m := map[string]any{}
	for _, k := range o.Keys() {
		m[k], _ = o.Get(k)
	}
	return m
}

func TestConformanceStreamBacklog(t *testing.T) {
	vectors := loadVectors(t, "stream_backlog.json")
	if len(vectors.Cases) != 15 {
		t.Fatalf("stream_backlog.json has %d cases, want 15 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "stream_backlog.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			limitValue, _ := input.Get("limit")
			limit, err := strconv.Atoi(string(limitValue.(json.Number)))
			if err != nil {
				t.Fatal(err)
			}
			logs := newLogRecorder()
			b := newBacklog(limit, newSDKLog(slog.New(logs)))
			pc := newParseContext()
			var delivered []backlogItem
			ops, _ := input.Get("ops")
			for i, op := range ops.([]any) {
				o := op.(*RawObject)
				if put, ok := o.Get("put"); ok {
					wire := put.(*RawObject)
					msg, _ := parseStreamMessage(wire, pc)
					b.put(msg, wire)
				}
				if take, ok := o.Get("take"); ok {
					n, _ := strconv.Atoi(string(take.(json.Number)))
					for range n {
						item, status := b.tryTake()
						if status != takeItem {
							t.Fatalf("op %d: take found no entry (status %v)", i, status)
						}
						delivered = append(delivered, item)
					}
				}
			}
			delivered = append(delivered, b.drain()...)

			wantValue, _ := expected.Get("delivered")
			want := wantValue.([]any)
			if len(delivered) != len(want) {
				var got []string
				for _, item := range delivered {
					got = append(got, item.wire.String())
				}
				t.Fatalf("delivered %d messages %v, want %d", len(delivered), got, len(want))
			}
			for i, item := range delivered {
				if item.msg == nil || item.wire == nil {
					t.Fatalf("delivered %d is not a message: %+v", i, item)
				}
				w := want[i].(*RawObject)
				if got := rawObjectMap(item.wire); !reflect.DeepEqual(got, rawObjectMap(w)) {
					t.Errorf("delivered %d = %s, want %s", i, item.wire, w)
				}
				wantType, _ := w.Get("t")
				if item.msg.MessageType() != wantType {
					t.Errorf("delivered %d is a %q message, want %q", i, item.msg.MessageType(), wantType)
				}
			}
			mergedValue, _ := expected.Get("merged")
			merged, _ := strconv.ParseInt(string(mergedValue.(json.Number)), 10, 64)
			if b.mergedCount() != merged {
				t.Errorf("merged %d, want %d", b.mergedCount(), merged)
			}
			warningsValue, _ := expected.Get("warnings")
			wantWarnings := []string{}
			for _, w := range warningsValue.([]any) {
				wantWarnings = append(wantWarnings, w.(string))
			}
			if got := backlogWarningNames(logs); !slices.Equal(got, wantWarnings) {
				t.Errorf("warnings %q, want %q", got, wantWarnings)
			}
		})
	}
}
