package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// The order outcome log of contract section 5.6 (logger tradesmart.orders): one INFO line per call to an
// order endpoint, "<Endpoint> <word> order_id=<id> in <ms> ms" (al_id=<id> for the GTT and OCO writes), and
// one WARNING for an unknown outcome. Only the endpoint, the word, the id and the time are logged: never a
// payload, price, symbol or token.

// isOrderEndpoint reports whether endpoint (a canonical name) gets an outcome line: the order writes, the
// GTT, OCO and iceberg writes, typed or through Request; not GenAcsTok and no other Request call.
func isOrderEndpoint(endpoint string) bool {
	switch endpoint {
	case "PlaceOrder", "PlaceMultiOrder", "ModifyOrder", "CancelOrder", "ExitSNOOrder",
		"PlaceGTTOrder", "ModifyGTTOrder", "CancelGTTOrder", "PlaceOCOOrder", "ModifyOCOOrder", "CancelOCOOrder",
		"PlaceIceBergOrder", "ModifyIceBergOrder", "CancelIceBergOrder":
		return true
	}
	return false
}

// outcomeIDKey is the id the line names: al_id for the GTT and OCO writes, else order_id.
func outcomeIDKey(endpoint string) string {
	if successRuleOf(endpoint).ackField == alertIDField {
		return alertIDField
	}
	return "order_id"
}

// outcomeID is the id of the line: the acknowledged id (trimmed), else the payload's norenordno (al_id for
// the GTT and OCO writes) when it is non-empty text, else "-".
func outcomeID(endpoint string, payload orderedValue, ack string) string {
	if id := pyStrip(ack); id != "" {
		return id
	}
	key := "norenordno"
	if outcomeIDKey(endpoint) == alertIDField {
		key = alertIDField
	}
	for i, k := range payload.keys {
		if k == key && payload.items[i].kind == orderedString && payload.items[i].text != "" {
			return payload.items[i].text
		}
	}
	return "-"
}

// logOutcome writes the outcome of one order call that ended with err (nil: accepted). The words, in this
// order: accepted (the call returned); unknown with the WARNING "<Endpoint>: outcome unknown - check
// <read>" for a cancellation after the request was handed over (timed from the send); unknown with the
// WARNING "<Endpoint>: order status unknown; check <read> before acting" for an *OrderStatusUnknownError;
// rejected for any other SDK error after the request was sent, not_sent before. A cancellation before
// anything was sent logs nothing.
func (c *TradeSmart) logOutcome(ctx context.Context, endpoint string, payload orderedValue, p *callProgress, ack string,
	err error) {
	sent, sentAt := p.state()
	line := func(word, id string, since time.Time) {
		c.log.log(ctx, logOrders, slog.LevelInfo, safe(endpoint+" "+word+" "+outcomeIDKey(endpoint)+"="+id+" in "+
			milliseconds(time.Since(since))+" ms"))
	}
	var unknown *OrderStatusUnknownError
	var base *TradeSmartError
	switch {
	case err == nil:
		line("accepted", outcomeID(endpoint, payload, ack), p.started)
	case sent && isContextError(err):
		line("unknown", outcomeID(endpoint, payload, ""), sentAt)
		c.log.log(ctx, logOrders, slog.LevelWarn, safe(endpoint+": outcome unknown - check "+checkHint(endpoint)))
	case errors.As(err, &unknown):
		line("unknown", outcomeID(endpoint, payload, ""), p.started)
		c.log.log(ctx, logOrders, slog.LevelWarn,
			safe(endpoint+": order status unknown; check "+checkHint(endpoint)+" before acting"))
	case errors.As(err, &base) && sent:
		line("rejected", outcomeID(endpoint, payload, ""), p.started)
	case errors.As(err, &base):
		line("not_sent", outcomeID(endpoint, payload, ""), p.started)
	}
}
