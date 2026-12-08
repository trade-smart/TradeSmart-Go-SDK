# The login command

TradeSmart access tokens are valid until the next 06:00 IST, so you log in once a trading day. The
`tradesmart` command does it in your browser and saves the token where `tradesmart.FromEnv` finds it.
The token file and the saved keys are the same files every TradeSmart SDK's login command uses, so a
login made with any of them works for all.

## Install or run

```bash
go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest
tradesmart login
```

or, without installing, a pinned version:

```bash
go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.2.0 login
```

`go install` puts the program in `$(go env GOBIN)`, or `$(go env GOPATH)/bin`; add that folder to your
`PATH`.

## What `login` does

1. Asks for your **Client ID** (or reads `--client-id` or `TRADESMART_CLIENT_ID`), then your **App
   Key** and **Secret Key** (from `TRADESMART_APP_KEY` and `TRADESMART_SECRET_KEY`, the saved keys, or
   a prompt that does not echo).
2. Opens the TradeSmart login page in your browser and waits up to two minutes for the redirect to
   `http://127.0.0.1:8080/callback` (your app's Redirect URL) on a local server.
3. Exchanges the code for the access token once (a code is single-use; it is never retried), checks
   that the token belongs to the Client ID, and saves it.
4. Saves the keys you typed, so the next login asks only for the browser step (`--no-save-keys` saves
   nothing; keys from environment variables are never saved).

The local server serves at most 8 connections at once (a ninth waits until one closes) and refuses
request headers over about 16 KiB. Each connection must send its whole request within 10 s, gets its
reply within 10 s and may stay idle for 10 s, so another program's connections can delay the redirect
by about 10 s per phase; a client that keeps sending valid keep-alive requests keeps its slot.

When no browser opens, the port is busy, or no redirect comes in time, it prints the login URL and asks
you to paste the code, or the whole address the browser was sent to.

## Commands and options

| Command | What it does |
| --- | --- |
| `tradesmart login` (the default) | Log in and save the token |
| `tradesmart token-path` | Print the token file's path |
| `tradesmart logout` | Delete the saved token; `--forget-keys` also forgets the saved keys (of `--client-id` only, or of every client id) |

| Option | Meaning |
| --- | --- |
| `--token-file PATH` | Use this token file instead of `TRADESMART_TOKEN_FILE` or the per-user default |
| `--client-id ID` | Your TradeSmart client id (else `TRADESMART_CLIENT_ID`) |
| `--app-key KEY` | Your App Key; prefer `TRADESMART_APP_KEY` or the prompt (other local users can see command lines) |
| `--port PORT` | The local port of the Redirect URL; it must match the one registered (default 8080) |
| `--listen-host IP` | The IPv4 address the local server binds (default `127.0.0.1`); in a container use `0.0.0.0` with the port published to the host's loopback only (`-p 127.0.0.1:8080:8080`) |
| `--no-browser` | Open no browser and listen on no port: print the URL and ask for the code |
| `--no-save-keys` | Do not save the keys typed at the prompt |

`tradesmart --help` prints the same. Exit codes: `0` success, `1` login failed or cancelled (Ctrl+C),
`2` usage or configuration error. The command never prints the access token, the Secret Key, the
checksum or the login code.

## Where the files are

The token file is `%APPDATA%\tradesmart\token.json` on Windows and
`$XDG_CONFIG_HOME/tradesmart/token.json` (or `~/.config/tradesmart/token.json`) elsewhere;
`TRADESMART_TOKEN_FILE` or `--token-file` moves it. The saved keys are `credentials.json` in the same
folder. Both are private to you: on Linux and macOS the folder is `0700` and the files `0600`, and a
file another user owns or others can read is refused; on Windows each file is created with an access
list for your account only (a save that cannot set it fails, and nothing is written). The keys are
**not encrypted**: whoever can read the file can read them. Use
`tradesmart logout --forget-keys` on a shared machine.

## From your own program

`RunCommand` is the command as a function, for a program that wants to offer the same login (for
example as a sub-command of its own):

```go
code := tradesmart.RunCommand(ctx, []string{"login", "--no-browser"}, os.Stdin, os.Stdout, os.Stderr)
if code != 0 {
	return fmt.Errorf("login failed (exit code %d)", code)
}
client, err := tradesmart.FromEnv(nil)
if err != nil {
	return err
}
defer client.Close()
```

A `nil` stdin is an empty input (every prompt ends); a `nil` stdout or stderr discards that output.

To build your own login flow instead, use `LoginURL` and `GenerateSession`
([Getting started](getting-started.md#your-own-login-flow), `examples/login`).
