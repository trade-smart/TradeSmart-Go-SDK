package tradesmart

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestNewStreamRefusesMissingValues(t *testing.T) {
	var cfgErr *ConfigurationError
	if _, err := NewStream("", "synthetic-token", nil); !errors.As(err, &cfgErr) {
		t.Errorf("empty client id: %v", err)
	}
	if _, err := NewStream("SYNTH01", "  ", nil); !errors.As(err, &cfgErr) {
		t.Errorf("blank token: %v", err)
	}
	if _, err := NewStreamWithToken("SYNTH01", AccessToken{}, nil); !errors.As(err, &cfgErr) {
		t.Errorf("zero AccessToken: %v", err)
	}
	bad := DefaultConfig()
	bad.StreamBacklogLimit = 0
	if _, err := NewStream("SYNTH01", "synthetic-token", &StreamOptions{Config: &bad}); !errors.As(err, &cfgErr) {
		t.Errorf("invalid configuration: %v", err)
	}
}

func TestNewStreamShowsNoToken(t *testing.T) {
	s, err := NewStream("SYNTH01", "synthetic-stream-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	want := "TradeSmartStream(client_id=SYNTH01, environment=production, state=DISCONNECTED)"
	for _, got := range []string{s.String(), fmt.Sprintf("%v", s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s)} {
		if got != want {
			t.Errorf("formatted %q, want %q", got, want)
		}
	}
	var b strings.Builder
	slog.New(slog.NewTextHandler(&b, nil)).Info("x", "stream", s)
	if strings.Contains(b.String(), "synthetic-stream-token") || !strings.Contains(b.String(), "SYNTH01") {
		t.Errorf("logged %q", b.String())
	}
}

func TestNewStreamWithTokenChecksItsExpiry(t *testing.T) {
	checkNoLeaks(t)
	token, err := NewAccessToken("synthetic-stream-token", time.Now().Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStreamWithToken("SYNTH01", token, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var auth *AuthenticationError
	if err := s.Start(context.Background()); !errors.As(err, &auth) {
		t.Errorf("Start with an expired token = %v, want an *AuthenticationError", err)
	}
}

func TestStreamFromEnvUsesTheSavedLoginAndTheLogger(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, "SYNTH01", time.Now())
	env.vars["TRADESMART_APP_KEY"] = "synthetic-app-key"
	logs := newLogRecorder()
	s, err := streamFromEnvWithDeps(&StreamOptions{Logger: slog.New(logs)}, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if s.engine.creds.clientID != "SYNTH01" || s.engine.creds.access == nil || s.engine.creds.token.Reveal() != tokenValue {
		t.Errorf("credentials %v", s.engine.creds)
	}
	s.log.log(context.Background(), logStream, slog.LevelInfo, safe("probe"))
	if got := logs.of(logStream, slog.LevelInfo); len(got) != 1 {
		t.Errorf("the stream does not log to the given logger: %q", got)
	}

	env = testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = "SYNTH02"
	env.vars["TRADESMART_ACCESS_TOKEN"] = "synthetic-env-token"
	s2, err := streamFromEnvWithDeps(nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if s2.engine.creds.clientID != "SYNTH02" || s2.engine.creds.access != nil || s2.engine.creds.token.Reveal() != "synthetic-env-token" {
		t.Errorf("credentials %v", s2.engine.creds)
	}

	var cfgErr *ConfigurationError
	env = testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = "SYNTH03"
	env.vars["TRADESMART_APP_KEY"] = "synthetic-app-key" // a stream ignores it: still no token
	if _, err := streamFromEnvWithDeps(nil, env); !errors.As(err, &cfgErr) {
		t.Errorf("no token: %v", err)
	}
}

func TestStreamFromClientSharesTheTokenConfigAndLogger(t *testing.T) {
	logs := newLogRecorder()
	cfg := DefaultConfig()
	cfg.HeartbeatInterval = 7 * time.Second
	c, err := New("SYNTH01", &Options{AccessToken: NewSecret("synthetic-client-token"), Config: &cfg, Logger: slog.New(logs)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	s, err := StreamFromClient(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if s.engine.creds.clientID != "SYNTH01" || s.engine.creds.token.Reveal() != "synthetic-client-token" ||
		s.engine.creds.access != nil || s.engine.cfg.HeartbeatInterval != 7*time.Second {
		t.Errorf("credentials %v, heartbeat %v", s.engine.creds, s.engine.cfg.HeartbeatInterval)
	}
	s.log.log(context.Background(), logStream, slog.LevelInfo, safe("probe"))
	if got := logs.of(logStream, slog.LevelInfo); len(got) != 1 {
		t.Errorf("the stream does not log to the client's logger: %q", got)
	}

	token, err := NewAccessToken("synthetic-typed-token", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetToken(token); err != nil {
		t.Fatal(err)
	}
	other := DefaultConfig()
	s2, err := StreamFromClient(c, &StreamOptions{Config: &other})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if s2.engine.creds.access == nil || s2.engine.creds.token.Reveal() != "synthetic-typed-token" ||
		s2.engine.cfg.HeartbeatInterval != 30*time.Second {
		t.Errorf("credentials %v, heartbeat %v", s2.engine.creds, s2.engine.cfg.HeartbeatInterval)
	}

	empty, err := New("SYNTH01", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = empty.Close() }()
	var auth *AuthenticationError
	if _, err := StreamFromClient(empty, nil); !errors.As(err, &auth) {
		t.Errorf("a client without a token: %v", err)
	}
	var cfgErr *ConfigurationError
	if _, err := StreamFromClient(nil, nil); !errors.As(err, &cfgErr) {
		t.Errorf("a nil client: %v", err)
	}
}

func TestStreamSnapshotValidatesTheKey(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, nil)
		startOrFail(t, s)
		srv.conn(0).send(frames["tk"])
		synctest.Wait()
		snap, err := s.Snapshot("nse|22")
		if err != nil || snap["ts"] != "ACC-EQ" {
			t.Errorf("Snapshot(nse|22) = %v, %v", snap, err)
		}
		snap["ts"] = "changed" // a copy
		if again, _ := s.Snapshot("NSE|22"); again["ts"] != "ACC-EQ" {
			t.Error("Snapshot returned the stream's own map")
		}
		if snap, err := s.Snapshot("NSE|99"); err != nil || snap != nil {
			t.Errorf("an instrument never seen: %v, %v", snap, err)
		}
		var invalid *RequestValidationError
		for _, key := range []string{"bad key", "NSE|", "XYZ|1", "NSE|1#2"} {
			if snap, err := s.Snapshot(key); !errors.As(err, &invalid) || snap != nil {
				t.Errorf("Snapshot(%q) = %v, %v; want a *RequestValidationError", key, snap, err)
			}
		}
	})
}

func TestStreamSubscriptionMethodsSendTheirFrames(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		srv := newPipeWSServer(t)
		s, _ := newTestStream(t, srv, nil, nil)
		startOrFail(t, s)
		ctx := context.Background()
		k := ScripKey{Exchange: "nse", Token: "22"}
		for _, call := range []func() error{
			func() error { return s.SubscribeTouchline(ctx, k) },
			func() error { return s.UnsubscribeTouchline(ctx, k) },
			func() error { return s.SubscribeDepth(ctx, k) },
			func() error { return s.UnsubscribeDepth(ctx, k) },
			func() error { return s.SubscribeOrders(ctx) },
			func() error { return s.UnsubscribeOrders(ctx) },
			func() error { return s.SubscribePositions(ctx) },
			func() error { return s.UnsubscribePositions(ctx) },
		} {
			if err := call(); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		want := []string{
			`{"t":"t","k":"NSE|22"}`, `{"t":"u","k":"NSE|22"}`, `{"t":"d","k":"NSE|22"}`, `{"t":"ud","k":"NSE|22"}`,
			`{"t":"o","actid":"TEST123"}`, `{"t":"uo"}`, `{"t":"p","uid":"TEST123"}`, `{"t":"up"}`,
		}
		got := srv.conn(0).received()[1:] // after the connect frame
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("frames %q, want %q", got, want)
		}
		var invalid *RequestValidationError
		if err := s.SubscribeDepth(ctx, ScripKey{Exchange: "NSE", Token: ""}); !errors.As(err, &invalid) {
			t.Errorf("an invalid key: %v", err)
		}
	})
}
