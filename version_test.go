package tradesmart

import "testing"

func TestVersion(t *testing.T) {
	if Version != "2.3.0" {
		t.Fatalf("Version = %q, want %q", Version, "2.3.0")
	}
}
