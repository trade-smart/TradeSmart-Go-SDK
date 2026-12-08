package tradesmart

import (
	"errors"
	"testing"
)

// TestConformanceChecksum runs every case of checksum.json through ComputeChecksum.
func TestConformanceChecksum(t *testing.T) {
	vectors := loadVectors(t, "checksum.json")
	if len(vectors.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vectors.Cases {
		runVector(t, "checksum.json", c.Name, func(t *testing.T) {
			input := mustObject(t, c.Input)
			expected := mustObject(t, c.Expected)
			appKey, _ := input.Get("app_key")
			secretKey, _ := input.Get("secret_key")
			code, _ := input.Get("code")
			got, err := ComputeChecksum(appKey.(string), secretKey.(string), code.(string))
			if wantErr, ok := expected.Get("error"); ok {
				var ce *ConfigurationError
				if wantErr != "ConfigurationError" || !errors.As(err, &ce) {
					t.Fatalf("ComputeChecksum = %q, %v; want %v", got, err, wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want, _ := expected.Get("checksum"); got != want {
				t.Errorf("checksum = %s, want %s", got, want)
			}
		})
	}
}
