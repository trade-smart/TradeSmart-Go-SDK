package tradesmart

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The sans-IO stream protocol (contract sections 9.1 and 9.2): the outbound frames, the acceptance of the
// connect acknowledgement and the parsing of inbound frames. Nothing here does I/O, and no frame is ever
// logged: the connect frame carries the token (section 13).

const (
	// streamReadLimit is the largest inbound message the stream reads (1 MiB, as the other SDKs): the largest
	// documented message (a depth acknowledgement) is about 1 KiB, a snapshot-sized frame stays far below.
	// A larger message drops the connection, which then reconnects.
	streamReadLimit = 1 << 20
	// maxSubscriptions is the subscription limit per connection (contract section 9.4).
	maxSubscriptions = 5000
	// maxKeysPerFrame is the most instruments one (un)subscribe message names; a longer list goes out as
	// several messages (contract section 9.4).
	maxKeysPerFrame = 100
	// closeTimeout bounds the closing handshake (CLOSE_TIMEOUT, contract section 9.7).
	closeTimeout = 2 * time.Second
)

// frame builds one outbound JSON object from key, value pairs, in order.
func frame(pairs ...string) []byte {
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		writeJSONString(&b, pairs[i])
		b.WriteByte(':')
		writeJSONString(&b, pairs[i+1])
	}
	b.WriteByte('}')
	return []byte(b.String())
}

// connectFrame is the connect message (section 9.1 step 3). It carries the token: never log it.
func connectFrame(uid, accessToken string) []byte {
	return frame("t", "a", "uid", uid, "actid", uid, "source", "API", "accesstoken", accessToken)
}

// keyedFrame is a touchline or depth (un)subscription: {"t":<t>,"k":"EXCH|TOKEN#..."}.
func keyedFrame(t string, keys []string) []byte { return frame("t", t, "k", strings.Join(keys, "#")) }

// keyedFrames is the (un)subscription of any number of keys: one keyedFrame per maxKeysPerFrame keys, in
// order; none for no keys.
func keyedFrames(t string, keys []string) [][]byte {
	var frames [][]byte
	for part := range slices.Chunk(keys, maxKeysPerFrame) {
		frames = append(frames, keyedFrame(t, part))
	}
	return frames
}

// ordersFrame subscribes to order updates.
func ordersFrame(actid string) []byte { return frame("t", "o", "actid", actid) }

// unsubscribeOrdersFrame unsubscribes from order updates.
func unsubscribeOrdersFrame() []byte { return frame("t", "uo") }

// positionsFrame subscribes to position updates.
func positionsFrame(uid string) []byte { return frame("t", "p", "uid", uid) }

// unsubscribePositionsFrame unsubscribes from position updates.
func unsubscribePositionsFrame() []byte { return frame("t", "up") }

// heartbeatFrame is the heartbeat (section 9.5).
func heartbeatFrame() []byte { return frame("t", "h") }

// ackAccepted reports whether the s of an ak accepts the connection (section 9.1 step 5, vectors
// ws_connect_ack.json): trimmed, it equals ok in any letter case. The docs say Ok; the live server sends OK.
func ackAccepted(status string) bool { return strings.EqualFold(pyStrip(status), "ok") }

// inbound is one parsed inbound frame: the typed message (an *UnknownMessage when it could not be typed) and
// the frame's JSON object, or nil when the frame was not one.
type inbound struct {
	msg  StreamMessage
	wire *RawObject
}

// newStreamParseContext returns the parse context of one stream: its own registry of unknown timestamp
// shapes, with the reports logged at WARNING on the stream logger (never a value).
func newStreamParseContext(log sdkLog) *parseContext {
	pc := newParseContext()
	pc.onUnknownShape = func(shape string) {
		log.log(context.Background(), logStream, slog.LevelWarn,
			safe("Unrecognised timestamp format "+strconv.Quote(shape)+"; value left as nil"))
		if pc.shapes.full() {
			log.log(context.Background(), logStream, slog.LevelWarn,
				safe(strconv.Itoa(maxUnknownShapes)+" unrecognised timestamp formats logged; further ones are not logged"))
		}
	}
	pc.onLenientFields = func(subject string, keys []string) {
		sorted := slices.Sorted(slices.Values(keys))
		log.log(context.Background(), logStream, slog.LevelWarn,
			safe("Could not parse field(s) "+strings.Join(sorted, ", ")+" of a "+subject+
				" record; set to nil (original value kept in Raw)"))
	}
	return pc
}

// parseInbound parses one inbound frame (section 9.2). It never fails: text that is not JSON, or JSON that
// is not an object, is an *UnknownMessage whose Raw is {"text": <frame>}; an unknown or missing t is an
// *UnknownMessage holding the object; a model failure is an *UnknownMessage too, with one WARNING naming the
// failing fields only.
func parseInbound(data []byte, pc *parseContext, log sdkLog) inbound {
	tree, err := parseJSON(data)
	wire, isObject := tree.(*RawObject)
	if err != nil || !isObject {
		text := newRawObject()
		text.set("text", strings.ToValidUTF8(string(data), "�"))
		msg, uerr := parseUnknownMessage(text, pc)
		if uerr != nil {
			msg = &UnknownMessage{Raw: newRawObject(), Extra: newRawObject()}
		}
		return inbound{msg: msg}
	}
	msg, err := parseStreamMessage(wire, pc)
	if err != nil {
		t, _ := wire.Get("t")
		name, _ := t.(string)
		log.log(context.Background(), logStream, slog.LevelWarn,
			safe("Unparseable "+strconv.Quote(name)+" stream message delivered as UnknownMessage: "+err.Error()))
	}
	if msg == nil {
		msg = &UnknownMessage{Raw: newRawObject(), Extra: newRawObject()}
	}
	return inbound{msg: msg, wire: wire}
}
