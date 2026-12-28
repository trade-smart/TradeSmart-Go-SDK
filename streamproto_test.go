package tradesmart

import (
	"log/slog"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// loadWSMessages reads specifications/test-fixtures/ws_messages.json: each key names one message, with the
// message's JSON text (as the server would send it) and its tree.
func loadWSMessages(t *testing.T) (map[string]string, []string) {
	t.Helper()
	data, err := os.ReadFile(specPath(t, "test-fixtures/ws_messages.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	tree, err := parseJSON(data)
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	root := tree.(*RawObject)
	frames := map[string]string{}
	for _, key := range root.Keys() {
		value, _ := root.Get(key)
		frames[key] = value.(*RawObject).String()
	}
	return frames, root.Keys()
}

func testParse(t *testing.T, text string) (inbound, *logRecorder) {
	t.Helper()
	rec := newLogRecorder()
	return parseInbound([]byte(text), newStreamParseContext(newSDKLog(slog.New(rec))), newSDKLog(slog.New(rec))), rec
}

func TestEveryFixtureMessageParsesToItsType(t *testing.T) {
	want := map[string]string{
		"ak": "*tradesmart.ConnectAck", "ak_upper_ok": "*tradesmart.ConnectAck",
		"tk": "*tradesmart.TouchlineAck", "tf": "*tradesmart.TouchlineFeed",
		"dk": "*tradesmart.DepthAck", "df": "*tradesmart.DepthFeed",
		"om": "*tradesmart.OrderUpdate", "pk": "*tradesmart.PositionAck", "pm": "*tradesmart.PositionUpdate",
		"uk": "*tradesmart.UnsubscribeAck", "udk": "*tradesmart.UnsubscribeAck",
		"uok": "*tradesmart.UnsubscribeAck", "upk": "*tradesmart.UnsubscribeAck",
		"hk": "*tradesmart.HeartbeatAck",
	}
	frames, keys := loadWSMessages(t)
	if !slices.Equal(slices.Sorted(maps.Keys(want)), slices.Sorted(slices.Values(keys))) {
		t.Fatalf("fixture keys %q, want %q (a message was added or removed: check this test)", keys,
			slices.Sorted(maps.Keys(want)))
	}
	for _, key := range keys {
		in, rec := testParse(t, frames[key])
		if got := reflect.TypeOf(in.msg).String(); got != want[key] {
			t.Errorf("%s parses to %s, want %s", key, got, want[key])
		}
		if in.wire == nil {
			t.Errorf("%s: no wire object kept", key)
		}
		if warnings := rec.of(logStream, slog.LevelWarn); len(warnings) != 0 {
			t.Errorf("%s: warnings %q", key, warnings)
		}
	}
	in, _ := testParse(t, frames["tf"])
	feed := in.msg.(*TouchlineFeed)
	if feed.LastPrice == nil || feed.LastPrice.String() != "1156.5" || *feed.Exchange != "NSE" || *feed.Token != "22" {
		t.Errorf("tf fields: %+v", feed)
	}
}

func TestParseNeverFailsAndGivesUnknownMessage(t *testing.T) {
	cases := map[string]string{
		"not json":       `not json`,
		"not an object":  `[1,2]`,
		"unknown type":   `{"t":"zz","x":"1"}`,
		"no type":        `{"x":"1"}`,
		"model failure":  `{"t":"tf","e":"NSE","tk":"22","lp":{"a":1}}`,
		"truncated json": `{"t":"tf"`,
	}
	for name, text := range cases {
		in, rec := testParse(t, text)
		unknown, ok := in.msg.(*UnknownMessage)
		if !ok {
			t.Errorf("%s: parsed to %T, want *UnknownMessage", name, in.msg)
			continue
		}
		if unknown.Raw == nil {
			t.Errorf("%s: no Raw", name)
		}
		warnings := rec.of(logStream, slog.LevelWarn)
		if name == "model failure" {
			if unknown.T != "tf" || len(warnings) != 1 || !strings.Contains(warnings[0], `"tf"`) ||
				!strings.Contains(warnings[0], "lp") || strings.Contains(warnings[0], "NSE") {
				t.Errorf("model failure: T %q, warnings %q", unknown.T, warnings)
			}
		} else if len(warnings) != 0 {
			t.Errorf("%s: warnings %q", name, warnings)
		}
	}
	in, _ := testParse(t, `not json`)
	text, _ := in.msg.(*UnknownMessage).Raw.Get("text")
	if text != "not json" || in.wire != nil {
		t.Errorf("a frame that is not an object: Raw text %v, wire %v", text, in.wire)
	}
	in, _ = testParse(t, `{"t":"zz","x":"1"}`)
	if in.msg.MessageType() != "zz" || in.wire == nil {
		t.Errorf("unknown type: %q, wire %v", in.msg.MessageType(), in.wire)
	}
}

func TestKeyedFramesHoldAtMost100Keys(t *testing.T) {
	keys := make([]string, 201)
	for i := range keys {
		keys[i] = "NSE|" + strconv.Itoa(i+1)
	}
	for n, sizes := range map[int][]int{0: nil, 1: {1}, 99: {99}, 100: {100}, 101: {100, 1}, 200: {100, 100}, 201: {100, 100, 1}} {
		var got []int
		var joined []string
		for _, f := range keyedFrames("d", keys[:n]) {
			part := splitKeys(t, []string{string(f)}, "d")
			got = append(got, len(part))
			joined = append(joined, part...)
		}
		if !slices.Equal(got, sizes) || !slices.Equal(joined, keys[:n]) {
			t.Errorf("%d keys: frames of %v, want %v with every key in order", n, got, sizes)
		}
	}
}

func TestOutboundFrames(t *testing.T) {
	cases := map[string]struct{ got, want string }{
		"connect": {string(connectFrame("TEST123", "tok-1")),
			`{"t":"a","uid":"TEST123","actid":"TEST123","source":"API","accesstoken":"tok-1"}`},
		"touchline":   {string(keyedFrame("t", []string{"NSE|22", "NFO|43650"})), `{"t":"t","k":"NSE|22#NFO|43650"}`},
		"untouchline": {string(keyedFrame("u", []string{"NSE|22"})), `{"t":"u","k":"NSE|22"}`},
		"depth":       {string(keyedFrame("d", []string{"NSE|22"})), `{"t":"d","k":"NSE|22"}`},
		"undepth":     {string(keyedFrame("ud", []string{"NSE|22"})), `{"t":"ud","k":"NSE|22"}`},
		"orders":      {string(ordersFrame("TEST123")), `{"t":"o","actid":"TEST123"}`},
		"unorders":    {string(unsubscribeOrdersFrame()), `{"t":"uo"}`},
		"positions":   {string(positionsFrame("TEST123")), `{"t":"p","uid":"TEST123"}`},
		"unpositions": {string(unsubscribePositionsFrame()), `{"t":"up"}`},
		"heartbeat":   {string(heartbeatFrame()), `{"t":"h"}`},
	}
	for name, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", name, c.got, c.want)
		}
	}
}

func TestSnapshotsMergeTheFieldsOfAcksAndFeeds(t *testing.T) {
	frames, _ := loadWSMessages(t)
	store := newSnapshotStore()
	if _, ok := store.get("NSE|22"); ok {
		t.Fatal("a snapshot before any message")
	}
	for _, key := range []string{"tk", "tf"} {
		in, _ := testParse(t, frames[key])
		store.update(in.wire)
	}
	snap, ok := store.get("NSE|22")
	if !ok {
		t.Fatal("no snapshot after tk and tf")
	}
	checks := map[string]string{"lp": "1156.50", "ts": "ACC-EQ", "v": "819900", "bq1": "5", "o": "1166.00", "e": "NSE",
		"tk": "22", "ft": "1730966401"}
	for k, want := range checks {
		if snap[k] != want {
			t.Errorf("snapshot[%s] = %q, want %q", k, snap[k], want)
		}
	}
	if _, has := snap["t"]; has {
		t.Error("the snapshot keeps the message type t")
	}
	snap["lp"] = "changed"
	if again, _ := store.get("NSE|22"); again["lp"] != "1156.50" {
		t.Error("get returned the stored map, not a copy")
	}
	// Depth merges into the same instrument; a number keeps its exact text, a nested value is JSON, and a
	// secret key is masked.
	in, _ := testParse(t, `{"t":"df","e":"NSE","tk":"22","sp1":1156.55,"x":{"a":[1,"b"]},"accesstoken":"zz"}`)
	store.update(in.wire)
	snap, _ = store.get("NSE|22")
	if snap["sp1"] != "1156.55" || snap["x"] != `{"a":[1,"b"]}` || snap["accesstoken"] != "***" || snap["ts"] != "ACC-EQ" {
		t.Errorf("after df: %v", snap)
	}
	// A message without e and tk is ignored.
	in, _ = testParse(t, `{"t":"tf","lp":"1"}`)
	store.update(in.wire)
	if len(store.entries) != 1 {
		t.Errorf("entries %v", store.entries)
	}
}

func TestStreamParseContextIsOnePerStream(t *testing.T) {
	log := newSDKLog(nil)
	a, b := newStreamParseContext(log), newStreamParseContext(log)
	if a == b || a.shapes == b.shapes || a.shapes == nil {
		t.Fatal("two streams share a parse context or its shape registry")
	}
}
