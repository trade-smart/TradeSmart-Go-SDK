package tradesmart

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// syntheticClientID is the client id of every test login (synthetic).
const syntheticClientID = "SYNTH01"

// writeRawTokenFile writes a token file holding the given field texts, owner-only.
func writeRawTokenFile(t *testing.T, path string, fields map[string]any) {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestConformanceTokenFile runs every case of token_file.json. write: writeTokenFile stores a login issued
// at the case's instant (expiring at the next 06:00 IST) and the file holds the expected texts. read: a file
// with the case's texts, as another SDK may write them, is read with this computer's clock.
func TestConformanceTokenFile(t *testing.T) {
	vectors := loadVectors(t, "token_file.json")
	if len(vectors.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vectors.Cases {
		runVector(t, "token_file.json", c.Name, func(t *testing.T) {
			input := mustObject(t, c.Input)
			expected := mustObject(t, c.Expected)
			function, _ := input.Get("function")
			issuedText, _ := input.Get("issued_at")
			path := filepath.Join(t.TempDir(), "token.json")
			switch function {
			case "write":
				issued := mustTime(t, issuedText.(string))
				login := storedLogin{ClientID: syntheticClientID, AccessToken: NewSecret(tokenValue), IssuedAt: issued,
					ExpiresAt: nextExpiry(issued)}
				if err := writeTokenFile(path, login, hostPlatform(), EnvironmentProduction); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var stored map[string]string
				if err := json.Unmarshal(data, &stored); err != nil {
					t.Fatalf("the file is not JSON: %v", err)
				}
				for _, key := range []string{"issued_at", "expires_at"} {
					if want, _ := expected.Get(key); stored[key] != want {
						t.Errorf("%s = %q, want %q", key, stored[key], want)
					}
				}
				if stored["client_id"] != syntheticClientID || stored["access_token"] != tokenValue || len(stored) != 4 {
					t.Errorf("file = %s", data)
				}
			case "read":
				expiresText, _ := input.Get("expires_at")
				writeRawTokenFile(t, path, map[string]any{"client_id": syntheticClientID, "access_token": tokenValue,
					"issued_at": issuedText, "expires_at": expiresText})
				login, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
				if wantErr, ok := expected.Get("error"); ok {
					var ce *ConfigurationError
					if wantErr != "invalid" || !errors.As(err, &ce) {
						t.Fatalf("readTokenFile = %+v, %v; want %v", login, err, wantErr)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				for key, got := range map[string]time.Time{"issued_at": login.IssuedAt, "expires_at": login.ExpiresAt} {
					wantText, _ := expected.Get(key)
					if want := mustTime(t, wantText.(string)); !got.Equal(want) {
						t.Errorf("%s = %s, want %s", key, got.Format(time.RFC3339Nano), wantText)
					}
				}
				if login.ClientID != syntheticClientID || login.AccessToken.Reveal() != tokenValue {
					t.Errorf("login = %+v", login)
				}
			default:
				t.Fatalf("unknown function %v", function)
			}
		})
	}
}
