package tradesmart

import "testing"

func TestConformanceWSConnectAck(t *testing.T) {
	vectors := loadVectors(t, "ws_connect_ack.json")
	if len(vectors.Cases) != 11 {
		t.Fatalf("ws_connect_ack.json has %d cases, want 11 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "ws_connect_ack.json", tc.Name, func(t *testing.T) {
			status, _ := tc.Input.(*RawObject).Get("s")
			want, _ := tc.Expected.(*RawObject).Get("accepted")
			if got := ackAccepted(status.(string)); got != want.(bool) {
				t.Errorf("ackAccepted(%q) = %v, want %v", status, got, want)
			}
		})
	}
}
