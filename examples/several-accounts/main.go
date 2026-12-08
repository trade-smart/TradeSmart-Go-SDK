// Command several-accounts reads the positions of several accounts at once, one client per account
// (read-only). Clients share nothing: each has its own token, rate limits, connections and logger, so the
// accounts never slow each other down.
//
// Give the accounts as CLIENT_ID=TOKEN pairs in TRADESMART_ACCOUNTS, separated by commas:
//
//	TRADESMART_ACCOUNTS="AB1234=...,CD5678=..." go run ./examples/several-accounts
package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var clients []*tradesmart.TradeSmart
	for _, pair := range strings.Split(os.Getenv("TRADESMART_ACCOUNTS"), ",") {
		id, token, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if !ok {
			log.Fatal("TRADESMART_ACCOUNTS: each entry is CLIENT_ID=TOKEN")
		}
		client, err := tradesmart.New(id, &tradesmart.Options{
			AccessToken: tradesmart.NewSecret(token),
			Logger:      slog.Default().With("account", id),
		})
		if err != nil {
			log.Fatal(err)
		}
		defer func() { _ = client.Close() }()
		clients = append(clients, client)
	}

	var wg sync.WaitGroup
	for _, client := range clients {
		wg.Go(func() {
			positions, err := client.Positions(ctx)
			if err != nil {
				fmt.Println(client.ClientID(), "error:", err)
				return
			}
			fmt.Println(client.ClientID(), len(positions), "positions")
		})
	}
	wg.Wait()
}
