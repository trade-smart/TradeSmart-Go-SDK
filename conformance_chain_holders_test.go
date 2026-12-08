package tradesmart

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

// The touchline key holders of contract sections 9.4 and 9.9 (chain_holders.json), run against the real
// stream engine over an in-memory WebSocket server: each step's t / u frames are read back from the server,
// and a tick of every key of the case is sent after each step to see which reach the client's sink.

// frameKeys returns the type and the keys (split at #) of a t or u frame; nil keys for any other frame.
func frameKeys(t testing.TB, frame string) (string, []string) {
	t.Helper()
	tree, err := parseJSON([]byte(frame))
	if err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	obj := tree.(*RawObject)
	kind := frameType(frame)
	if kind != "t" && kind != "u" {
		return kind, nil
	}
	k, _ := obj.Get("k")
	return kind, strings.Split(k.(string), "#")
}

// sortedCopy is keys sorted (nil and empty both give an empty list).
func sortedCopy(keys []string) []string {
	out := append([]string{}, keys...)
	slices.Sort(out)
	return out
}

// holderStepKeys reads the keys of a step.
func holderStepKeys(t *testing.T, step *RawObject, key string) []string {
	t.Helper()
	value, _ := step.Get(key)
	return vectorStrings(t, value)
}

func TestConformanceChainHolders(t *testing.T) {
	root := rawVectorFile(t, "chain_holders.json")
	cases := rawCases(t, root, "cases")
	if len(cases) != 9 {
		t.Fatalf("chain_holders.json has %d cases, want 9 (a case was added or removed: check this test)", len(cases))
	}
	for _, tc := range cases {
		runVector(t, "chain_holders.json", vectorText(tc, "name"), func(t *testing.T) {
			checkNoLeaks(t)
			steps := rawCases(t, tc, "steps")
			// Every key named anywhere in the case, sorted: each gets a tick after every step.
			var all []string
			for _, step := range steps {
				for _, k := range holderStepKeys(t, step, "keys") {
					if !slices.Contains(all, k) {
						all = append(all, k)
					}
				}
			}
			slices.Sort(all)
			synctest.Test(t, func(t *testing.T) {
				srv := newPipeWSServer(t)
				e, rec, _ := newTestEngine(t, srv, nil)
				connectOrFail(t, e)
				ctx := context.Background()
				seenFrames := len(srv.conn(0).received())
				seenEvents := len(rec.all())
				for i, step := range steps {
					keys := holderStepKeys(t, step, "keys")
					holder := vectorText(step, "holder")
					var err error
					switch op := vectorText(step, "op"); op {
					case "client_sub":
						err = e.subscribe(ctx, subTouchline, scripKeysOf(t, keys))
					case "client_unsub":
						err = e.unsubscribe(ctx, subTouchline, scripKeysOf(t, keys))
					case "chain_acquire":
						err = e.chainAcquire(holder, keys)
					case "chain_release":
						e.chainRelease(holder, keys)
					default:
						t.Fatalf("step %d: op %q", i, op)
					}
					if err != nil {
						t.Fatalf("step %d: %v", i, err)
					}
					synctest.Wait()
					frames := srv.conn(0).received()[seenFrames:]
					seenFrames += len(frames)
					var sentT, sentU []string
					for _, f := range frames {
						kind, fk := frameKeys(t, f)
						switch kind {
						case "t":
							sentT = append(sentT, fk...)
						case "u":
							sentU = append(sentU, fk...)
						default:
							t.Fatalf("step %d: unexpected frame %s", i, f)
						}
					}
					expectSent, _ := step.Get("expect_sent")
					wantT := holderStepKeys(t, expectSent.(*RawObject), "t")
					wantU := holderStepKeys(t, expectSent.(*RawObject), "u")
					if !slices.Equal(sortedCopy(sentT), sortedCopy(wantT)) || !slices.Equal(sortedCopy(sentU), sortedCopy(wantU)) {
						t.Fatalf("step %d: sent t %v u %v, want t %v u %v", i, sentT, sentU, wantT, wantU)
					}
					// A tick of every key of the case: those that reach the sink are the delivered ones.
					for _, k := range all {
						exchange, token, _ := strings.Cut(k, "|")
						srv.conn(0).send(`{"t":"tf","e":"` + exchange + `","tk":"` + token + `","lp":"1.00"}`)
					}
					synctest.Wait()
					events := rec.all()[seenEvents:]
					seenEvents += len(events)
					var delivered []string
					for _, ev := range events {
						if ev.kind != eventMessage {
							continue
						}
						if key, ok := instrumentOf(ev.wire); ok {
							delivered = append(delivered, key)
						}
					}
					want := holderStepKeys(t, step, "expect_client_delivered")
					if !slices.Equal(sortedCopy(delivered), sortedCopy(want)) {
						t.Fatalf("step %d: delivered %v, want %v", i, delivered, want)
					}
				}
			})
		})
	}
}

// scripKeysOf parses EXCH|TOKEN keys.
func scripKeysOf(t *testing.T, keys []string) []ScripKey {
	t.Helper()
	out := make([]ScripKey, 0, len(keys))
	for _, k := range keys {
		key, err := ParseScripKey(k)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, key)
	}
	return out
}

// The holder table alone: the 1000 limit counts a key held by the client and a chain once, and the replay
// is the sorted union of every holder's keys.
func TestHolderTableCountsSharedKeysOnceAndReplaysTheUnion(t *testing.T) {
	h := newHolderTable()
	h.clientAdd([]string{"NFO|1", "NFO|2"})
	if first := h.acquire("A", []string{"NFO|2", "NFO|3"}); !slices.Equal(first, []string{"NFO|3"}) {
		t.Fatalf("acquire first = %v", first)
	}
	if n := h.size(); n != 3 {
		t.Fatalf("size = %d, want 3", n)
	}
	if got := h.keys(); !slices.Equal(got, []string{"NFO|1", "NFO|2", "NFO|3"}) {
		t.Fatalf("keys = %v", got)
	}
	if got := h.heldBy("A"); !slices.Equal(got, []string{"NFO|2", "NFO|3"}) {
		t.Fatalf("heldBy = %v", got)
	}
	h.drop("A")
	if got := h.keys(); !slices.Equal(got, []string{"NFO|1", "NFO|2"}) || len(h.heldBy("A")) != 0 {
		t.Fatalf("after drop keys = %v", got)
	}
	if h.chainHolds("NFO|2") || !h.delivers("NFO|2") || !h.held("NFO|1") || h.held("NFO|3") {
		t.Fatal("holder flags after drop")
	}
}
