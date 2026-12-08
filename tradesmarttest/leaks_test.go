package tradesmarttest

import (
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The module path: a goroutine whose stack names it runs code of the SDK or of this package.
const modulePath = "github.com/trade-smart/TradeSmart-Go-SDK/v2"

// leakWait is how long checkNoLeaks waits for goroutines to end.
const leakWait = 2 * time.Second

// checkNoLeaks fails the test if, when it ends, a goroutine started during the test still runs code of this
// module or of coder/websocket (polling for up to leakWait first). Register it before the broker, so its
// cleanup runs after the broker's.
func checkNoLeaks(t testing.TB) {
	t.Helper()
	before := goroutineStacks()
	t.Cleanup(func() {
		deadline := time.Now().Add(leakWait)
		for {
			leaked := newSDKGoroutines(before, goroutineStacks())
			if len(leaked) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("%d goroutine(s) left behind:\n\n%s", len(leaked), strings.Join(leaked, "\n\n"))
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// newSDKGoroutines returns the stacks of now that were not in before and run SDK code.
func newSDKGoroutines(before, now map[string]string) []string {
	var leaked []string
	for id, stack := range now {
		if _, old := before[id]; !old && sdkGoroutine(stack) {
			leaked = append(leaked, stack)
		}
	}
	return leaked
}

// goroutineStacks returns the stack of every goroutine, by goroutine id.
func goroutineStacks() map[string]string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	stacks := map[string]string{}
	for _, stack := range strings.Split(string(buf), "\n\n") {
		header, _, _ := strings.Cut(stack, "\n")
		if fields := strings.Fields(header); len(fields) >= 2 && fields[0] == "goroutine" {
			stacks[fields[1]] = stack
		}
	}
	return stacks
}

// sdkGoroutine reports whether a stack runs code of this module or of coder/websocket, or is a goroutine of
// an HTTP server (the broker's httptest server and its connections, which name neither), ignoring the
// goroutines the testing package starts.
func sdkGoroutine(stack string) bool {
	if strings.Contains(stack, "\ncreated by testing.") {
		return false
	}
	return strings.Contains(stack, modulePath+".") || strings.Contains(stack, modulePath+"/") ||
		strings.Contains(stack, "github.com/coder/websocket") ||
		strings.Contains(stack, "\ncreated by net/http/httptest.") ||
		strings.Contains(stack, "\ncreated by net/http.(*Server)")
}

func TestLeakCheckerFindsANewSDKGoroutine(t *testing.T) {
	before := map[string]string{"1": "goroutine 1 [running]:\nmain.main()"}
	now := map[string]string{
		"1": before["1"],
		"7": "goroutine 7 [select]:\n" + modulePath + "/tradesmarttest.(*OfflineBroker).serve()",
		"8": "goroutine 8 [chan receive]:\nnet/http.(*persistConn).readLoop()",
		"9": "goroutine 9 [running]:\n" + modulePath + ".x()\ncreated by testing.(*T).Run",
		"10": "goroutine 10 [IO wait]:\nnet/http.(*Server).Serve()\n" +
			"created by net/http/httptest.(*Server).goServe in goroutine 6",
		"11": "goroutine 11 [IO wait]:\nnet/http.(*conn).serve()\ncreated by net/http.(*Server).Serve in goroutine 10",
	}
	leaked := newSDKGoroutines(before, now)
	slices.Sort(leaked)
	if len(leaked) != 3 || !strings.HasPrefix(leaked[0], "goroutine 10 ") ||
		!strings.HasPrefix(leaked[1], "goroutine 11 ") || !strings.HasPrefix(leaked[2], "goroutine 7 ") {
		t.Errorf("leaked = %q, want goroutines 10, 11 and 7", leaked)
	}
	if len(goroutineStacks()) == 0 {
		t.Error("goroutineStacks found no goroutine")
	}
}
