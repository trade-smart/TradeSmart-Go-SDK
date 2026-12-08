package tradesmart

import (
	"context"
	"encoding/json"
	"strings"
)

// The order writes (contract sections 2.3, 2.4, 5.2 to 5.6) and OrderMargin. Each validates its parameters
// first (a failure is a *RequestValidationError, nothing is sent and no outcome line is logged), then runs
// through call: the writes are sent at most once and never retried, an ambiguous outcome is an
// *OrderStatusUnknownError (check Orders before acting, never resend), and each logs one outcome line.
// OrderMargin is a read and is retried like one.

// writeSpec is the call of a state-changing endpoint whose result is the acknowledged id.
func writeSpec(endpoint string, payload orderedValue, decode func(body any, resp rawResponse) (string, error)) callSpec[string] {
	return callSpec[string]{
		endpoint:      endpoint,
		payload:       payload,
		stateChanging: true,
		expect:        expectObject,
		decode:        decode,
		ackID:         func(id string) string { return id },
	}
}

// orderAck decodes an Ok acknowledgement of an order write; a reply that does not parse fails the decode,
// which the engine turns into an *OrderStatusUnknownError.
func orderAck(c *TradeSmart, endpoint string, body any) (*OrderAck, error) {
	return decodeOrderAck(body, c.parseContext(endpoint), false)
}

// noIDError is the unknown outcome of an Ok acknowledgement without the id the call returns.
func noIDError(endpoint, what string, resp rawResponse) error {
	return unknownError(endpoint, "the server accepted the request (stat Ok) but the acknowledgement carried no "+
		what+"; check "+checkHint(endpoint)+" before acting", nil, string(resp.Body))
}

// ackText is a non-blank string or integer acknowledgement value, trimmed; false for anything else.
func ackText(v any) (string, bool) {
	var text string
	switch v := v.(type) {
	case string:
		text = v
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			return "", false
		}
		text = string(v)
	default:
		return "", false
	}
	text = pyStrip(text)
	return text, text != ""
}

// placeOrderRead decodes a PlaceOrder acknowledgement: its norenordno as received (a number as its text,
// never trimmed); a missing or blank one is an unknown outcome.
func placeOrderRead(c *TradeSmart) func(any, rawResponse) (string, error) {
	const endpoint = "PlaceOrder"
	return func(body any, resp rawResponse) (string, error) {
		ack, err := orderAck(c, endpoint, body)
		if err != nil {
			return "", err
		}
		if ack.OrderID == nil || pyStrip(*ack.OrderID) == "" {
			return "", noIDError(endpoint, "order number", resp)
		}
		return *ack.OrderID, nil
	}
}

// modifyOrderRead decodes a ModifyOrder acknowledgement: its norenordno, else its result (trimmed, a blank
// one skipped), else orderID.
func modifyOrderRead(c *TradeSmart, orderID string) func(any, rawResponse) (string, error) {
	return func(body any, _ rawResponse) (string, error) {
		ack, err := orderAck(c, "ModifyOrder", body)
		if err != nil {
			return "", err
		}
		if ack.OrderID != nil {
			if id, ok := ackText(*ack.OrderID); ok {
				return id, nil
			}
		}
		if result, ok := ack.Raw.Get("result"); ok {
			if id, ok := ackText(result); ok {
				return id, nil
			}
		}
		return orderID, nil
	}
}

// callersIDRead decodes a cancel or exit acknowledgement: it must parse, and the result is orderID.
func callersIDRead(c *TradeSmart, endpoint, orderID string) func(any, rawResponse) (string, error) {
	return func(body any, _ rawResponse) (string, error) {
		if _, err := orderAck(c, endpoint, body); err != nil {
			return "", err
		}
		return orderID, nil
	}
}

// PlaceOrder places an order and returns its order id (norenordno as received). It is sent at most once and
// never retried: on an *OrderStatusUnknownError look the order up by its Tag in Orders before acting.
func (c *TradeSmart) PlaceOrder(ctx context.Context, p PlaceOrderParams) (string, error) {
	payload, err := placeOrderPayload(c.clientID, c.cfg.AlgoID, p)
	if err != nil {
		return "", err
	}
	decode := placeOrderRead(c) //nolint:contextcheck // parse warnings are not tied to ctx
	return call(ctx, c, writeSpec("PlaceOrder", payload, decode))
}

// ModifyOrder changes an open order and returns its order id: the acknowledgement's norenordno, else its
// result, else orderID. Sent at most once and never retried.
func (c *TradeSmart) ModifyOrder(ctx context.Context, orderID string, p ModifyOrderParams) (string, error) {
	payload, err := modifyOrderPayload(c.clientID, c.cfg.AlgoID, orderID, p)
	if err != nil {
		return "", err
	}
	decode := modifyOrderRead(c, orderID) //nolint:contextcheck // parse warnings are not tied to ctx
	return call(ctx, c, writeSpec("ModifyOrder", payload, decode))
}

// CancelOrder cancels an open order and returns orderID. An Ok reply means the request was accepted, not
// that the order is cancelled: check Orders or OrderHistory. Sent at most once and never retried.
func (c *TradeSmart) CancelOrder(ctx context.Context, orderID string) (string, error) {
	const endpoint = "CancelOrder"
	payload, err := cancelOrderPayload(c.clientID, orderID)
	if err != nil {
		return "", err
	}
	decode := callersIDRead(c, endpoint, orderID) //nolint:contextcheck // parse warnings are not tied to ctx
	return call(ctx, c, writeSpec(endpoint, payload, decode))
}

// ExitOrder exits a cover (ProductCO) or bracket (ProductBO) order and returns orderID. Sent at most once
// and never retried.
func (c *TradeSmart) ExitOrder(ctx context.Context, orderID string, product Product) (string, error) {
	const endpoint = "ExitSNOOrder"
	payload, err := exitOrderPayload(c.clientID, orderID, product)
	if err != nil {
		return "", err
	}
	decode := callersIDRead(c, endpoint, orderID) //nolint:contextcheck // parse warnings are not tied to ctx
	return call(ctx, c, writeSpec(endpoint, payload, decode))
}

// OrderMargin returns the margin an order would need (GetOrderMargin). It is a read: retried as reads are,
// and it logs no outcome line.
func (c *TradeSmart) OrderMargin(ctx context.Context, p OrderMarginParams) (*OrderMargin, error) {
	const endpoint = "GetOrderMargin"
	payload, err := orderMarginPayload(c.clientID, p)
	if err != nil {
		return nil, err
	}
	return call(ctx, c, callSpec[*OrderMargin]{endpoint: endpoint, payload: payload, expect: expectObject,
		decode: objectRead(c, endpoint, decodeOrderMargin)})
}
