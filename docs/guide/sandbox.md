# The TradeSmart sandbox

The sandbox is a test environment run by TradeSmart (its UAT server). It has its own login page, its own API
addresses and its own user id, and it is not your live account. The SDK reaches it with one switch:
you do not set any address by hand. Code blocks are _illustrative_ (the test suite still type-checks
them).

Contents: [What the sandbox is for](#what-the-sandbox-is-for) · [Get sandbox access](#get-sandbox-access) ·
[Log in](#log-in) · [Switch your code](#switch-your-code) · [Go live](#go-live) · [Production and the sandbox together](#production-and-the-sandbox-together) ·
[How the sandbox differs](#how-the-sandbox-differs) · [Sandbox or offline broker](#sandbox-or-offline-broker) ·
[Versions](#versions)

## What the sandbox is for

Use it to check, end to end and against TradeSmart's own systems, that your program logs in, reads
data, places, modifies and cancels orders and receives updates, before it touches your live account. It
is not for predicting fills or judging a strategy's results: an order fills only against a matching
opposite order (see [How the sandbox differs](#how-the-sandbox-differs)).

## Get sandbox access

Sandbox access is enabled by TradeSmart for each client; the SDK cannot do it for you.

1. **Ask for access.** Email `support@tradesmartonline.in` or call `022 6120 8000`. TradeSmart enables
   sandbox access and sends you the details: your **sandbox user id** and a login for the sandbox web
   terminal. The sandbox user id is **different from your production Client ID**.
2. **Log in to the sandbox web terminal** at <https://webuat.tradesmartonline.in/> and create an
   **App Key** and **Secret Key** there. Production keys do not work in the sandbox, and sandbox keys do
   not work in production.
3. **Register the Redirect URL** `http://127.0.0.1:8080/callback` on that App Key.
4. **Register your static IP** on it, as for production.

TradeSmart sets the sandbox account's limits to ₹10 lakh when it enables access.

## Log in

```bash
go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login --sandbox
```

(or `tradesmart login --sandbox` when the command is installed; this page writes the commands as
`tradesmart ...`, and with `go run` the same arguments follow `.../cmd/tradesmart@v2.3.0`). The command asks for your sandbox user
id and the sandbox App Key and Secret Key (or reads `TRADESMART_SANDBOX_CLIENT_ID`,
`TRADESMART_SANDBOX_APP_KEY` and `TRADESMART_SANDBOX_SECRET_KEY`), opens the sandbox login page,
receives the code on `http://127.0.0.1:8080/callback` and saves the token. Its first line is
`SANDBOX: logging in to the TradeSmart sandbox (UAT), not your live account.` and it prints `Logged in to the SANDBOX as <NAME> (<ID>).`, so you always see which account you logged in to.

Its prompts are `Sandbox client id: `, `Sandbox app key: ` and `Sandbox secret key: `. The production
variables are never read in the sandbox: when `TRADESMART_CLIENT_ID` is set and the command is about to
ask for the sandbox user id, it first prints `TRADESMART_CLIENT_ID is ignored in the sandbox; set
TRADESMART_SANDBOX_CLIENT_ID` on stderr (and the same for `TRADESMART_APP_KEY` and
`TRADESMART_SECRET_KEY` right before their prompts). When `TRADESMART_ENVIRONMENT=sandbox`, not
`--sandbox`, chose the sandbox, the line after the first one is
`(selected by TRADESMART_ENVIRONMENT=sandbox; unset it, or set it to production, for your live account)`;
`token-path` and `logout` print the same note first on stderr. After the login it prints
`Saved to <path>; tradesmart.FromEnv() uses it when the config sets environment sandbox or TRADESMART_ENVIRONMENT=sandbox.`

With Docker, the SDK's compose file logs in to the sandbox with
`docker compose run --rm --service-ports login --sandbox --client-id <ID>`. The container sees only the
variables compose passes to it (`TRADESMART_ENVIRONMENT` and the `TRADESMART_SANDBOX_*` client id, keys
and token are passed). A token-file variable names a path inside the container, so leave
`TRADESMART_TOKEN_FILE` and `TRADESMART_SANDBOX_TOKEN_FILE` unset for the Docker login.
Only the `login` service passes `TRADESMART_ENVIRONMENT` and the sandbox variables. In the other
services (`dev`, `live`, ...), select the sandbox in the config (`cfg.Environment = tradesmart.EnvironmentSandbox`),
pass `--sandbox` to `logout` and `token-path`, or add `-e TRADESMART_ENVIRONMENT` (and the sandbox
variables, such as `-e TRADESMART_SANDBOX_CLIENT_ID`) to `docker compose run`.

The sandbox login is kept apart from your production login:

| Item | Production | Sandbox |
| --- | --- | --- |
| Token file | `token.json` | `sandbox-token.json` (in the same per-user folder as the default `token.json`, even when `TRADESMART_TOKEN_FILE` moves the production file; holds `"environment": "sandbox"`) |
| Saved keys | `credentials.json` | `sandbox-credentials.json` |
| Variables | `TRADESMART_CLIENT_ID`, `TRADESMART_ACCESS_TOKEN`, `TRADESMART_APP_KEY`, `TRADESMART_SECRET_KEY`, `TRADESMART_TOKEN_FILE` | `TRADESMART_SANDBOX_CLIENT_ID`, `TRADESMART_SANDBOX_ACCESS_TOKEN`, `TRADESMART_SANDBOX_APP_KEY`, `TRADESMART_SANDBOX_SECRET_KEY`, `TRADESMART_SANDBOX_TOKEN_FILE` |

When you choose the environment with the switch (below), neither environment reads the other's
variables or files, so a production token is never sent to the sandbox and a sandbox token never to production. `tradesmart token-path --sandbox` shows the sandbox
file and `tradesmart logout --sandbox` removes it. The login command refuses to save over, or remove, a
file that holds the other environment's login, so copying `token.json` to `sandbox-token.json` does not
work: a sandbox client refuses the copy with a message naming `tradesmart login --sandbox`;
`tradesmart login --sandbox` refuses to save over it and `tradesmart logout --sandbox` refuses to remove
it. Both refusals name the logout of the copy's own environment, with the path quoted for your shell:
`<path> holds a production login; use another --token-file, or remove it with: go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 logout --token-file '<path>'`
(the logout's refusal reads `<path> holds a production login; not removed; remove it with: ...`). On
Windows, a path quoted for PowerShell only is followed by ` (PowerShell)`, and while
`TRADESMART_ENVIRONMENT` is set the refusal ends with ` (unset TRADESMART_ENVIRONMENT first)`: while it
says `sandbox`, the commands without `--sandbox` act on the sandbox too. Remove the copy with that
command (or delete the file), then run `tradesmart login --sandbox`. Like production, the sandbox token
is valid until 06:00 IST.

Every TradeSmart SDK's login command reads and writes the same `sandbox-token.json`, so one sandbox
login serves all six SDKs on the machine, as `token.json` does for production
(`python -m tradesmart login --sandbox`, `npx tradesmart login --sandbox`,
`java -jar tradesmart-<version>.jar login --sandbox`, `dnx TradeSmart.Tool login --sandbox`, and the
Go and Rust SDKs' `tradesmart login --sandbox`).

## Switch your code

Ask for the sandbox in the configuration, then build the client with `FromEnv`:

```go
cfg := tradesmart.DefaultConfig()
cfg.Environment = tradesmart.EnvironmentSandbox
sandboxClient, err := tradesmart.FromEnv(&cfg)
if err != nil {
	return err
}
defer sandboxClient.Close()
fmt.Println(sandboxClient.Environment()) // sandbox
profile, err := sandboxClient.Profile(ctx)
if err != nil {
	return err
}
if profile.Uname != nil {
	fmt.Println(*profile.Uname)
}
```

Or leave the code unchanged and set the variable in the shell that runs it:

```bash
export TRADESMART_ENVIRONMENT=sandbox        # PowerShell: $env:TRADESMART_ENVIRONMENT = "sandbox"
go run .                                     # tradesmart.FromEnv(nil) is now a sandbox client
```

The variable takes `production` or `sandbox` (spaces and letter case are ignored); anything else, such
as `uat` or `prod`, is a `*ConfigurationError`, never a silent fall-back to production. When the config
sets `Environment` and the variable names the other one, that is a `*ConfigurationError` too ("remove
one"). Only `FromEnv`, `FromEnvWith`, `StreamFromEnv` and the login command read
`TRADESMART_ENVIRONMENT`: building a client with `tradesmart.New(clientID, opts)` or a stream with
`tradesmart.NewStream` or `tradesmart.NewStreamWithToken` and a config does not (for a sandbox client's
stream, use `tradesmart.StreamFromClient`). `ClientConfig.Environment` is an `Environment` (a string
type): the empty value is "not set" and means production, except that `FromEnv`, `FromEnvWith` and
`StreamFromEnv` then read `TRADESMART_ENVIRONMENT`; its key for `ConfigFromMap` is `environment` (the text `production` or `sandbox`; nil, or no key,
is "not set"; an empty text is refused as `environment must be 'production' or 'sandbox'`).

The variable applies only where it is set: a new terminal, an IDE run configuration, a scheduled job or
a CI job without it gives a production client, and a misspelled name (such as `TRADESMART_ENVIROMENT`)
is not noticed. So a program that places orders should name the environment in its config, and check
it once at start-up, before any order:

```go
cfg := tradesmart.DefaultConfig()
cfg.Environment = tradesmart.EnvironmentSandbox
checked, err := tradesmart.FromEnv(&cfg)
if err != nil {
	return err
}
defer checked.Close()
if checked.Environment() != tradesmart.EnvironmentSandbox {
	return fmt.Errorf("not the sandbox: %v", checked) // stop before anything is sent
}
```

Versions before 2.3.0 know neither `ClientConfig.Environment` nor `TRADESMART_ENVIRONMENT` and the
`TRADESMART_SANDBOX_*` variables: they ignore the variables and run in production. A start-up check of
`client.Environment()` stops such a program too (the method does not exist there, so it does not
compile), so keep it in every program that places orders.

**Streams.** A stream built with `tradesmart.StreamFromEnv` takes its environment from its own
`StreamOptions.Config` or the variable, never from a client you built: a client made with
`cfg.Environment = tradesmart.EnvironmentSandbox` next to a `tradesmart.StreamFromEnv(nil)` (for example
in a second program) gives a production stream. Build the stream with
`tradesmart.StreamFromClient(client, nil)`, which uses the client's environment and login, or pass it
the same config, and print `stream.Environment()` before relying on its updates.

In the sandbox the SDK uses these addresses, which are also public constants of the package:

| Name | Value |
| --- | --- |
| `tradesmart.SandboxBaseURL` | `https://kambala-uat.tradesmartonline.in/NorenWClientAPIV2` |
| `tradesmart.SandboxWsURL` | `wss://kambala-uat.tradesmartonline.in/NorenWSAPIExtra/` |
| `tradesmart.SandboxAuthorizeURL` | `https://kambala-uat.tradesmartonline.in/OAuthlogin/authorize/oauth` |
| `tradesmart.SandboxScriptMasterBaseURL` | `https://v2api.tradesmartonline.in` (the sandbox uses production's script master) |

Use the switch; never type these addresses into `ClientConfig` yourself. If you do, without
`cfg.Environment = tradesmart.EnvironmentSandbox`, the client is a production client: it reads your
production login (`TRADESMART_*`, `token.json`), sends it to those addresses and reports `production`. A
sandbox client refuses the production host in `BaseURL`, `WsURL` or `AuthorizeURL` with a
`*ConfigurationError`, and also a host there holding a non-ASCII character or a `%` or `\` (an encoded
host, which a browser could decode to the production host).

`String()` (`TradeSmart(client_id=X, environment=sandbox)`), `client.Environment()` and
`stream.Environment()` always report the environment. A sandbox client or stream also logs one INFO
line, `sandbox environment: REST host <host>`, when it is built; you see it only if the client or
stream has a logger that shows INFO (a stream's is `StreamOptions.Logger`, or its client's with
`StreamFromClient`), for example
`tradesmart.FromEnvWith(&tradesmart.FromEnvOptions{Config: &cfg, Logger: slog.Default()})` (a client
from `FromEnv` logs nothing; see [Logging](logging.md)). Production logs no such line. A stream made with
`tradesmart.StreamFromClient(client, nil)` uses the client's environment (a `StreamOptions.Config` with
no environment set is resolved in it, and one that names the other environment is a
`*ConfigurationError` ending `; leave Environment unset in the stream's config (or pass no Config) and
the stream takes the client's`); `tradesmart.StreamFromEnv` follows the same rules as `FromEnv`. A configuration
read back with `client.Config()` has its environment set and its final addresses, so reusing it
(`reused := client.Config()`, then a changed field) builds another client in the same environment. Changing only its `Environment` keeps those addresses,
so build a production client from `tradesmart.DefaultConfig()`, never from a sandbox client's `Config()`.
A production client or stream whose `BaseURL`, `WsURL` or `AuthorizeURL` is on the sandbox host logs a
WARNING for each such field, for example `environment 'production' uses the sandbox host in base_url;
for the sandbox set environment sandbox; for production build the client from a default config, not
from a sandbox client's config` (shown only when its logger shows warnings).

When the server refuses the login of a call (`*AuthenticationError`), the message ends with the
client's environment and REST host: ` (this client: <environment>, <host>)`;
a refused stream login ends with ` (this stream: ...)`. A production login used against the sandbox,
or the other way round, shows up there.

A ready-to-run check is in
[`examples/sandbox`](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/examples/sandbox/main.go)
(from a clone: `go run ./examples/sandbox`):
it prints the environment, your profile name and cash, one quote and up to three live ticks (it waits
up to 30 s; a quiet sandbox is not a failure), and places no order. It exits with 1 when NSE
`RELIANCE-EQ` is not found, on purpose: the sandbox shares production's script master, so a missing
symbol means a broken setup.

## Go live

1. In the code, change `cfg.Environment = tradesmart.EnvironmentSandbox` to
   `cfg.Environment = tradesmart.EnvironmentProduction` (do not just delete it): a
   `TRADESMART_ENVIRONMENT=sandbox` left in a profile, `.env` file or job is then refused at start-up
   ("remove one") instead of quietly keeping the program in the sandbox. Unset `TRADESMART_ENVIRONMENT`
   (or set it to `production`), and remove any `BaseURL`, `WsURL` or `AuthorizeURL` you set by hand.
   Start from `tradesmart.DefaultConfig()`, not from a sandbox client's `Config()`: it holds the sandbox
   addresses, and changing only its `Environment` keeps them (such a client logs the WARNING
   `environment 'production' uses the sandbox host in base_url; ...`).
2. Log in to production with `tradesmart login`: your production Client ID and your production App Key
   and Secret Key, from the API dashboard (see [Getting started](getting-started.md), step 1). The first
   line must not say `SANDBOX` (if it does, `TRADESMART_ENVIRONMENT` is still set to `sandbox`), and the line
   `Logged in as <NAME> (<ID>).` (not `Logged in to the SANDBOX ...`) shows your production Client ID.
3. Check `client.Environment()` is `tradesmart.EnvironmentProduction` and `client.Config().BaseURL` is
   the production address (the default, on the host `v2api.tradesmartonline.in`).

Nothing else changes: the same calls and the same rules apply. Your sandbox login stays in
`sandbox-token.json` and is never used by a production client; the `TRADESMART_SANDBOX_*` variables may
stay set, since production never reads them. `tradesmart logout --sandbox --forget-keys` removes the
sandbox login and the saved sandbox keys if you no longer need them. Run a live program on a small
quantity first: the sandbox cannot tell you everything a real market does.

## Production and the sandbox together

One program can hold a production client and a sandbox client at the same time (so can two programs).
The environment belongs to the client, not to the process:

- **Hosts.** Each client sends its requests to its own host: the production client to the production
  address, the sandbox client to `tradesmart.SandboxBaseURL`.
- **Login.** Each reads its own saved login (`token.json` and `sandbox-token.json`) and its own
  variables (`TRADESMART_*` and `TRADESMART_SANDBOX_*`); a token of one is never sent to the other, as
  long as neither client has addresses set by hand or copied from the other's config.
- **Rate limits.** Each client has its own limiters, so calls on one never use up the other's allowance.
- **Instruments.** Both read the same instrument list: the sandbox uses production's script master, so
  trading symbols and instrument tokens are the same in both.

Name the environment in each client's config, not with `TRADESMART_ENVIRONMENT`. That variable
applies to every `FromEnv` call in the process, so on a client that does not name its environment it
would turn production into the sandbox:

```go
productionCfg := tradesmart.DefaultConfig()
productionCfg.Environment = tradesmart.EnvironmentProduction
production, err := tradesmart.FromEnv(&productionCfg)
if err != nil {
	return err
}
defer production.Close()
sandboxCfg := tradesmart.DefaultConfig()
sandboxCfg.Environment = tradesmart.EnvironmentSandbox
sandbox, err := tradesmart.FromEnv(&sandboxCfg)
if err != nil {
	return err
}
defer sandbox.Close()
fmt.Println(production.Environment(), sandbox.Environment()) // production sandbox
```

With both environments named, a stray `TRADESMART_ENVIRONMENT=sandbox` cannot move the production
client: it is refused with a `*ConfigurationError` ("remove one"), so the program stops before anything
is sent instead of trading in the wrong place. Unset the variable to run it. Build each client from its
own `tradesmart.DefaultConfig()`, never from the other client's `Config()`, which holds the other
environment's addresses even after you change its `Environment` (a production client built that way logs
the WARNING `environment 'production' uses the sandbox host in base_url; ...`).

## How the sandbox differs

- **Fills.** Orders are accepted, but an order fills only against a matching opposite order on the
  sandbox, so fills are not guaranteed and can differ from the live market: an order may stay
  unfilled, and a LIMIT order far from the market may fill.
- **Modifies.** An `Ok` on `ModifyOrder` acknowledges the request; it does not prove the change was
  applied. Confirm a modify with `OrderHistory` or the order's row in `Orders`.
- **Hours.** The sandbox is not available from 05:00 to 07:30 IST every day. Run tests and
  scheduled jobs outside that window.
- **Market feeds.** The NSE and BSE feeds are available during each exchange's market hours.
- **Positions.** Carry-forward positions are not kept: the end-of-day and beginning-of-day
  processes clear them, so the next day's positions do not include them.
- **Order types.** `MARKET` and `SL-MKT` orders are refused for API orders. Use `LIMIT` and `SL-LMT`.
- **Quote limit.** The sandbox may refuse quote calls above 120 a minute. The SDK does not keep you
  under that: its own limit allows up to 1000 quotes a minute, and the sandbox's refusal arrives as a
  plain `*APIError` saying the limit is exceeded. `OptionChainSnapshot` makes 1 + 4 × `count` requests
  (one option-chain call, then one quote per contract) and lists every contract whose quote was
  refused in `Missing`, so in the sandbox use a small `count`, call it at most once a minute, and check
  `Missing` before trusting the PCR or max pain.
- **Data.** Prices, quotes, market depth and candles may differ from production. Trading symbols and
  instrument tokens are the same (both use production's script master), but some contracts in that
  list may be unknown to the sandbox or have no prices there.
- **Account.** Your sandbox user id differs from your production Client ID, and the account limits are
  ₹10 lakh. The account's risk limits (for example a daily turnover limit) can refuse orders.
- **The SDK's own rules are the same.** The SDK treats the sandbox like production: it never retries a
  state-changing call (an unclear outcome is `*OrderStatusUnknownError`), applies the same rate limits,
  validation, success rules and log redaction.

## Sandbox or offline broker

The two answer different questions.

| Item | Offline broker | Sandbox |
| --- | --- | --- |
| What answers | `tradesmarttest`, a local server inside your test | TradeSmart's sandbox systems |
| Needs | nothing: no account, keys or network | sandbox access, keys, a static IP, a network |
| Fills | whenever your test says | only against an opposite order |
| Failures | on demand: lost replies, rejections, dropped streams | whatever really happens |
| Use it for | fast unit tests, failure drills, CI | an end-to-end check against TradeSmart's real systems |

Keep both: the offline broker for the many fast tests and the drills a real server cannot produce on
cue, the sandbox for a final end-to-end run. See [Testing your code](testing.md).

## Versions

The sandbox switch needs the Go SDK **2.3.0** or later. Earlier versions have no
`ClientConfig.Environment` setting and no `login --sandbox`, and they ignore `TRADESMART_ENVIRONMENT` and
the `TRADESMART_SANDBOX_*` variables: with an earlier version, setting the variable leaves the program in
production. A sandbox login made with a newer SDK's command does not change that. Check the version in
your `go.mod` and keep the start-up check of `client.Environment()` in programs that place orders (see
[Switch your code](#switch-your-code)).
