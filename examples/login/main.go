// Command login logs in from your own program: it prints the TradeSmart login page address, reads the
// address your browser is sent to after the login (or just the code in it), exchanges the code for an
// access token and reads your profile with it.
//
// It needs TRADESMART_CLIENT_ID, TRADESMART_APP_KEY and TRADESMART_SECRET_KEY. The token is valid until
// the next 06:00 IST; this program does not save it (any TradeSmart SDK's login command saves a login
// that tradesmart.FromEnv reads).
//
//	go run ./examples/login
package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	client, err := tradesmart.New(os.Getenv("TRADESMART_CLIENT_ID"), &tradesmart.Options{
		AppKey:    tradesmart.NewSecret(os.Getenv("TRADESMART_APP_KEY")),
		SecretKey: tradesmart.NewSecret(os.Getenv("TRADESMART_SECRET_KEY")),
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	loginURL, err := client.LoginURL()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("1. Open this page and log in:")
	fmt.Println("  ", loginURL)
	fmt.Println("2. Paste the address the browser was sent to (or the code in it), then press Enter:")

	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		log.Fatal(err)
	}
	code := codeFrom(strings.TrimSpace(line))

	token, err := client.GenerateSession(ctx, code) // single-use: never retried
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Logged in; the token is valid until", token.ExpiresAt().In(tradesmart.IST).Format(time.DateTime), "IST")

	profile, err := client.Profile(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if profile.Uname != nil {
		fmt.Println("Hello,", *profile.Uname)
	}
}

// codeFrom returns the code query parameter of a pasted address, or the text itself.
func codeFrom(text string) string {
	if u, err := url.Parse(text); err == nil && u.Query().Get("code") != "" {
		return u.Query().Get("code")
	}
	return text
}
