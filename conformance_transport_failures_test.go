package tradesmart

import (
	"context"
	"testing"
)

// Every row of transport_failures.json through the client: the failure kind, given by the in-memory
// transport, becomes the vector's error, and the number of requests that reached the transport is the
// vector's (a read is retried for the network and timeout kinds; a write and the caller's own errors never).
func TestConformanceTransportFailures(t *testing.T) {
	vectors := loadVectors(t, "transport_failures.json")
	if len(vectors.Cases) != 45 {
		t.Fatalf("transport_failures.json has %d cases, want 45 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "transport_failures.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			callName := vectorString(t, input, "call")
			run, ok := vectorRunners[callName]
			if !ok {
				t.Fatalf("no runner for call %q", callName)
			}
			kind := failureKindNamed(t, vectorString(t, input, "failure"))
			c, mem, _ := memClient(t, nil, memReply{failure: kind})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			mem.setInterrupt(cancel)

			err := run(ctx, c)

			wantErr, _ := expected.Get("error")
			checkVectorError(t, err, wantErr, callName != "limits")
			if got, want := mem.count(), vectorInt(t, expected, "requests"); got != want {
				t.Fatalf("%d request(s) reached the transport, want %d", got, want)
			}
		})
	}
}
