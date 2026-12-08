// Command tradesmart logs in to TradeSmart once a day and saves the access token for tradesmart.FromEnv(),
// shared with the other TradeSmart SDKs' login commands (the same token file and saved keys).
//
//	go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest
//	tradesmart login        # the default: log in in the browser and save the token
//	tradesmart token-path   # print the token file path
//	tradesmart logout       # delete the saved token (--forget-keys: also the saved keys)
//
// Run with --help for the options. Exit codes: 0 success, 1 login failed or cancelled, 2 usage or
// configuration error. It never prints the access token, the secret key, the checksum or the login code.
package main

import (
	"context"
	"os"
	"os/signal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := tradesmart.RunCommand(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
