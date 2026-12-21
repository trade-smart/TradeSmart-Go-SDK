# Configuration

## Creating a client

| Function | Credentials |
| --- | --- |
| `tradesmart.FromEnv(cfg)` | the `TRADESMART_*` variables, else the saved login; logs nothing |
| `tradesmart.FromEnvWith(&tradesmart.FromEnvOptions{Config, Logger})` | the same, with a logger |
| `tradesmart.New(clientID, &tradesmart.Options{...})` | what you pass: `AccessToken` (the token text as a `Secret`) or `Token` (an `AccessToken`), `AppKey` and `SecretKey` (each a `Secret`, `tradesmart.NewSecret(text)`), `Config`, `Logger` |

A `nil` config means `tradesmart.DefaultConfig()`. The client checks the configuration when it is
created (a `*ConfigurationError` names the setting, never the value) and keeps its own copy:
changing your `ClientConfig` afterwards changes nothing.

```go
cfg := tradesmart.DefaultConfig()
cfg.ReadTimeout = 20 * time.Second
cfg.MaxRetries = 3
c, err := tradesmart.New("YOUR_CLIENT_ID", &tradesmart.Options{
	AccessToken: tradesmart.NewSecret(os.Getenv("TRADESMART_ACCESS_TOKEN")),
	Config:      &cfg,
	Logger:      slog.New(slog.NewTextHandler(os.Stderr, nil)),
})
if err != nil {
	return err
}
defer c.Close()
```

Start from `DefaultConfig()`: a zero `ClientConfig` is not valid (a zero duration or count is refused
like any invalid value).

## Environment variables

| Variable | Used by | Meaning |
| --- | --- | --- |
| `TRADESMART_CLIENT_ID` | `FromEnv`, `StreamFromEnv` | the client id; else the saved login's |
| `TRADESMART_ACCESS_TOKEN` | `FromEnv`, `StreamFromEnv` | the token (only together with `TRADESMART_CLIENT_ID`) |
| `TRADESMART_APP_KEY` | `FromEnv` | the app key, for `LoginURL` and `GenerateSession` |
| `TRADESMART_SECRET_KEY` | `FromEnv` | the secret key, for `GenerateSession` |
| `TRADESMART_TOKEN_FILE` | `FromEnv`, `StreamFromEnv` | the saved login's file, instead of the per-user one |
| `TRADESMART_ENVIRONMENT` | `FromEnv`, `FromEnvWith`, `StreamFromEnv`, the login command | `production` or `sandbox` (spaces and letter case ignored); chooses the environment when the config does not set one |
| `TRADESMART_SANDBOX_CLIENT_ID`, `_ACCESS_TOKEN`, `_APP_KEY`, `_SECRET_KEY`, `_TOKEN_FILE` | `FromEnv`, `FromEnvWith`, `StreamFromEnv` | the same five as above, read instead in the sandbox |

Every value is stripped of surrounding whitespace, and a blank one counts as unset. The saved login is
used only when its client id matches (ignoring letter case) and it has not expired.

In the sandbox (`ClientConfig.Environment` set to `EnvironmentSandbox`, or `TRADESMART_ENVIRONMENT=sandbox`) `FromEnv` reads the `TRADESMART_SANDBOX_` variants instead (`TRADESMART_SANDBOX_CLIENT_ID`, `TRADESMART_SANDBOX_ACCESS_TOKEN`, `TRADESMART_SANDBOX_APP_KEY`, `TRADESMART_SANDBOX_SECRET_KEY`, `TRADESMART_SANDBOX_TOKEN_FILE`) and the saved sandbox login `sandbox-token.json`; neither environment reads the other's. A value other than `production` or `sandbox` in `TRADESMART_ENVIRONMENT`, or one that contradicts the config, is a `*ConfigurationError`. When the variable, not the config, chose the sandbox, a `FromEnv` error ends with `(selected by TRADESMART_ENVIRONMENT=sandbox; unset it, or set it to production, for your live account)`. Build a production client from `tradesmart.DefaultConfig()`, never from a sandbox client's `Config()`: a production client with an address on the sandbox host logs the WARNING `environment 'production' uses the sandbox host in base_url; for the sandbox set environment sandbox; for production build the client from a default config, not from a sandbox client's config` (one per field). See [The sandbox](sandbox.md).

## Settings from a file

`tradesmart.ConfigFromMap` builds a `ClientConfig` from untyped values keyed by the contract's setting
names, as read from a JSON or YAML file. Decode JSON with `UseNumber`, so integers stay integers:

```go
dec := json.NewDecoder(strings.NewReader(`{"read_timeout": 20, "max_retries": 3}`))
dec.UseNumber()
var values map[string]any
if err := dec.Decode(&values); err != nil {
	return err
}
cfg, err := tradesmart.ConfigFromMap(values)
if err != nil {
	return err // names the setting, never the value
}
fmt.Println(cfg.ReadTimeout) // 20s
```

A duration is a number of seconds; a count an integer (`2.0` is refused); an unknown name fails with
`unknown setting <name>`.

## Every setting

| Field (setting name) | Default | Meaning |
| --- | --- | --- |
| `BaseURL` (`base_url`) | `https://v2api.tradesmartonline.in/NorenWClientAPIv2` | REST base address; in the sandbox `tradesmart.SandboxBaseURL` (use the switch, never hand-set the sandbox addresses: [The sandbox](sandbox.md)) |
| `WsURL` (`ws_url`) | `wss://v2api.tradesmartonline.in/NorenWSAPI/` | stream address; in the sandbox `tradesmart.SandboxWsURL` (use the switch, never hand-set the sandbox addresses) |
| `AuthorizeURL` (`authorize_url`) | `https://v2api.tradesmartonline.in/OAuthlogin/authorize/oauth` | login page; in the sandbox `tradesmart.SandboxAuthorizeURL` (use the switch, never hand-set the sandbox addresses) |
| `ScriptMasterBaseURL` (`script_master_base_url`) | `https://v2api.tradesmartonline.in` | script-master host; the sandbox keeps this one (use the switch, never hand-set the sandbox addresses) |
| `ConnectTimeout` (`connect_timeout`) | 5 s | opening a connection |
| `ReadTimeout` (`read_timeout`) | 10 s | waiting for a response |
| `MaxRetries` (`max_retries`) | 2 | retries of a safe read; state-changing calls are never retried |
| `BackoffBase`, `BackoffCap` (`backoff_base`, `backoff_cap`) | 0.5 s, 8 s | retry delays (exponential, with jitter) |
| `RateLimitMode` (`rate_limit_mode`) | `RateLimitWait` | wait for a slot, or `RateLimitRaise` to fail at once |
| `OrderRateLimitMaxWait` (`order_rate_limit_max_wait`) | 1 s | longest wait of an order call (place, modify, cancel, exit) for the rate limiter |
| `OrderRateLimitPerSecond` (`order_rate_limit_per_second`) | 10 | order calls (place, modify, cancel, exit) per second, 1 to 30; above 10 only with `AlgoID` |
| `OrderRateLimitPerMinute` (`order_rate_limit_per_minute`) | 600 | order calls (place, modify, cancel, exit) per rolling 60 s, 1 to 600; lower it if your account is still on a lower limit |
| `AlgoID` (`algo_id`) | none | exchange-approved algo ID for every order and modify |
| `UserAgent` (`user_agent`) | `tradesmart-go/2.3.0` | printable ASCII |
| `LogPayloads` (`log_payloads`) | false | request and response bodies, redacted, at DEBUG |
| `CheckTokenExpiry` (`check_token_expiry`) | true | refuse a call with an expired `AccessToken` before sending |
| `HeartbeatInterval` (`heartbeat_interval`) | 30 s | stream heartbeat |
| `WsAuthTimeout` (`ws_auth_timeout`) | 10 s | stream login answer |
| `ReconnectMaxAttempts` (`reconnect_max_attempts`) | 20 | stream reconnects; `nil` for unlimited |
| `ReconnectBackoffBase`, `ReconnectBackoffCap` (`reconnect_backoff_base`, `reconnect_backoff_cap`) | 1 s, 60 s | stream reconnect delays |
| `KeepaliveExpiry` (`keepalive_expiry`) | 50 s | how long an idle connection is kept |
| `MaxConnections` (`max_connections`) | 10 | connections open at once, per client |
| `MaxKeepaliveConnections` (`max_keepalive_connections`) | 5 | idle connections kept, per client |
| `StreamBacklogLimit` (`stream_backlog_limit`) | 1000 | stream messages waiting before ticks merge |
| `ScriptMasterRefreshTime` (`script_master_refresh_time`) | `07:00` | daily refresh, IST |
| `ScriptMasterRecheckMinutes` (`script_master_recheck_minutes`) | 15 | re-check of a cached file |
| `InstrumentsDir` (`instruments_dir`) | the user cache folder | script-master folder |
| `Environment` (`environment`) | not set (production) | `tradesmart.EnvironmentProduction` or `tradesmart.EnvironmentSandbox`; not set means `TRADESMART_ENVIRONMENT` in `FromEnv`, else production ([The sandbox](sandbox.md)) |

A plain `http://` or `ws://` URL is accepted, but the access token, orders and login codes then travel
unencrypted: a client or stream built with one to a host other than loopback (`localhost`, `127.0.0.0/8`,
`::1`) logs one WARN `unencrypted connection` on `tradesmart.transport` (client) or `tradesmart.stream`
(stream), whose attribute `url_kind` names the plain settings as a comma-separated list of `rest`, `authorize`,
`script_master` and `stream` (for example `rest,authorize`), never the URL.

`ClientConfig` prints without `AlgoID`'s value. Proxies come from the standard `HTTPS_PROXY`,
`HTTP_PROXY` and `NO_PROXY` variables; the SDK has no option for your own `*http.Client` (it keeps
control of redirects and re-sends, which order safety needs).

## Rate limits, retries and connections

Each client has its own rate windows, connection pool (HTTP/1.1, at most `MaxConnections`) and retry
schedule. A read is retried after a dropped connection, a timeout, an HTTP 429 (after its
`Retry-After`) or a 5xx, at most `MaxRetries` times. A state-changing call is sent at most once. See
[Orders](orders.md#rate-limits) for the order windows.

## The token's expiry

TradeSmart tokens expire at the next 06:00 IST. A token held as an `AccessToken` (from
`GenerateSession`, the saved login or `Options.Token`) knows its expiry, and with `CheckTokenExpiry`
on, a call after it fails at once with an `*AuthenticationError`, nothing sent. A token given as text
(`Options.AccessToken`, `TRADESMART_ACCESS_TOKEN`) has no known expiry: the server refuses it instead.
`SetAccessToken` and `SetToken` replace the token of a running client.
