package tradesmart

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The shared specifications/test-fixtures/errors.json and gen_acs_tok_success.json, each answered by the
// in-memory transport and checked for the classification it stands for (contract sections 4.2, 4.3 and 6.4),
// so a later edit of a shared fixture is seen by the Go suite.

// errorFixture returns the body of one case of errors.json.
func errorFixture(t *testing.T, name string) string {
	t.Helper()
	var cases map[string]json.RawMessage
	if err := json.Unmarshal([]byte(fixture(t, "errors.json")), &cases); err != nil {
		t.Fatalf("errors.json: %v", err)
	}
	body, ok := cases[name]
	if !ok {
		t.Fatalf("errors.json has no case %q", name)
	}
	return string(body)
}

// errorFixtureEmsg returns the emsg of one case of errors.json.
func errorFixtureEmsg(t *testing.T, name string) string {
	t.Helper()
	var body struct {
		Emsg string `json:"emsg"`
	}
	if err := json.Unmarshal([]byte(errorFixture(t, name)), &body); err != nil {
		t.Fatalf("errors.json %s: %v", name, err)
	}
	return body.Emsg
}

func TestSharedErrorFixturesMapToTheirErrors(t *testing.T) {
	ctx := context.Background()
	margins := func(c *TradeSmart) error { _, err := c.Margins(ctx); return err }
	cancel := func(c *TradeSmart) error { _, err := c.CancelOrder(ctx, "123"); return err }
	for _, tc := range []struct {
		name, fixture string
		status        int
		call          func(*TradeSmart) error
		class         string
	}{
		{"invalid token on a read", "invalid_token", http.StatusOK, margins, "AuthenticationError"},
		{"expired session on a read", "session_expired", http.StatusOK, margins, "AuthenticationError"},
		{"rejected cancel", "order_reject", http.StatusOK, cancel, "OrderRejectedError"},
		{"the reject words on a read", "order_reject", http.StatusOK, margins, "APIError"},
		{"no match on a 404 read", "search_no_data", http.StatusNotFound, margins, "NotFoundError"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, mem, _ := memClient(t, nil, memReply{status: tc.status, body: errorFixture(t, tc.fixture)})
			err := tc.call(c)
			if got := errorClassName(err); got != tc.class {
				t.Fatalf("error %v (%s), want %s", err, got, tc.class)
			}
			var api *APIError
			if !errors.As(err, &api) || api.Emsg != errorFixtureEmsg(t, tc.fixture) ||
				api.HTTPStatus == nil || *api.HTTPStatus != tc.status {
				t.Fatalf("APIError %+v, want emsg %q and status %d", api, errorFixtureEmsg(t, tc.fixture), tc.status)
			}
			if mem.count() != 1 {
				t.Fatalf("%d requests, want exactly 1 (never resent)", mem.count())
			}
		})
	}
}

func TestSharedErrorFixtureKeepsTheRequestTime(t *testing.T) {
	c, _, _ := memClient(t, nil, okReply(errorFixture(t, "invalid_token")))
	_, err := c.Margins(context.Background())
	var auth *AuthenticationError
	if !errors.As(err, &auth) || auth.RequestTime == nil {
		t.Fatalf("error %v, want an *AuthenticationError with the fixture's request_time", err)
	}
}

func TestSharedNoDataFixturesAreEmptyLists(t *testing.T) {
	ctx := context.Background()
	c, _, _ := memClient(t, nil, okReply(errorFixture(t, "no_data")))
	positions, err := c.Positions(ctx)
	if err != nil || len(positions) != 0 {
		t.Fatalf("Positions = %v, %v; want an empty list", positions, err)
	}
	c2, _, _ := memClient(t, nil, memReply{status: http.StatusNotFound, body: errorFixture(t, "search_no_data")})
	matches, err := c2.SearchInstruments(ctx, "zzzz")
	if err != nil || len(matches) != 0 {
		t.Fatalf("SearchInstruments = %v, %v; want an empty list", matches, err)
	}
}

func TestGenerateSessionReadsTheSharedGenAcsTokFixture(t *testing.T) {
	c, mem := sessionClient(t, okReply(fixture(t, "gen_acs_tok_success.json")))
	token, err := c.GenerateSession(context.Background(), "synthetic-code")
	if err != nil {
		t.Fatal(err)
	}
	if token.Value().Reveal() != "test-access-token" || token.Susertoken().Reveal() != "test-access-token" ||
		token.RefreshToken().Reveal() != "test-refresh-token" {
		t.Fatal("token secrets do not match the fixture")
	}
	if deref(token.UserID()) != "TEST123" || deref(token.AccountID()) != "TEST123" ||
		deref(token.Uname()) != "Test User" || deref(token.ExpiresIn()) != "1789723906" {
		t.Fatalf("token fields %v %v %v %v", token.UserID(), token.AccountID(), token.Uname(), token.ExpiresIn())
	}
	mem.script(okReply(`{"stat":"Ok"}`))
	if _, err := c.Request(context.Background(), "UserDetails", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := mem.sent()[0].Header.Get("Authorization"); got != "Bearer test-access-token" {
		t.Fatalf("Authorization = %q, want the fixture's token", got)
	}
}

func TestGenerateSessionAnsweredTheSharedNoDataIsAnAuthenticationError(t *testing.T) {
	c, mem := sessionClient(t, okReply(errorFixture(t, "no_data")))
	_, err := c.GenerateSession(context.Background(), "synthetic-code")
	var auth *AuthenticationError
	if !errors.As(err, &auth) || mem.count() != 1 || c.AccessToken() != nil {
		t.Fatalf("error %v after %d requests, want one *AuthenticationError and no token", err, mem.count())
	}
	if strings.Contains(err.Error(), "synthetic-code") {
		t.Fatalf("the error names the auth code: %v", err)
	}
}
