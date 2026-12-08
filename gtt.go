package tradesmart

import (
	"context"
	"log/slog"
)

// The GTT writes (contract section 2.8). A GTT is an alert held on TradeSmart's server: when the value its
// alert type watches crosses TriggerValue, the server sends the order to the exchange; a GTT whose condition
// is already true fires at once. The writes are sent at most once and never retried; success is only the
// observed word with a non-blank al_id (section 4.2.1), "Invalid Oi" on a modify or cancel is an
// *OrderRejectedError, and anything ambiguous is an *OrderStatusUnknownError (check PendingGtts before
// acting, never resend).

// alertWrite is the call of a GTT or OCO write whose result is the acknowledged alert id, as received.
func alertWrite(endpoint string, payload orderedValue) callSpec[string] {
	return writeSpec(endpoint, payload, func(body any, resp rawResponse) (string, error) {
		if obj, ok := body.(*RawObject); ok {
			if id, ok := obj.Get(alertIDField); ok {
				if text, ok := id.(string); ok && pyStrip(text) != "" {
					return text, nil
				}
			}
		}
		// Not reached: classify accepts the success word only with a non-blank al_id.
		return "", noIDError(endpoint, "alert id", resp)
	})
}

// changeAlert runs a modify or cancel of alertID and returns the acknowledged alert id as the server sent
// it; when it differs from alertID one DEBUG line says so, without the ids.
func (c *TradeSmart) changeAlert(ctx context.Context, endpoint, alertID string, payload orderedValue) (string, error) {
	id, err := call(ctx, c, alertWrite(endpoint, payload))
	if err == nil && id != alertID {
		c.log.log(ctx, logRoot, slog.LevelDebug, safe(endpoint+": the acknowledged alert id differs from the one sent"))
	}
	return id, err
}

// PlaceGtt places a GTT and returns its alert id (al_id).
func (c *TradeSmart) PlaceGtt(ctx context.Context, p PlaceGttParams) (string, error) {
	payload, err := gttPayload(c.clientID, false, "", p)
	if err != nil {
		return "", err
	}
	return call(ctx, c, alertWrite("PlaceGTTOrder", payload))
}

// ModifyGtt changes the GTT alertID and returns the acknowledged alert id. Every field is sent again; a
// modify that makes the condition true fires the GTT at once.
func (c *TradeSmart) ModifyGtt(ctx context.Context, alertID string, p ModifyGttParams) (string, error) {
	payload, err := gttPayload(c.clientID, true, alertID, PlaceGttParams(p))
	if err != nil {
		return "", err
	}
	return c.changeAlert(ctx, "ModifyGTTOrder", alertID, payload)
}

// CancelGtt cancels the GTT alertID (one that has not triggered) and returns the acknowledged alert id.
func (c *TradeSmart) CancelGtt(ctx context.Context, alertID string) (string, error) {
	payload, err := cancelAlertPayload(c.clientID, alertID)
	if err != nil {
		return "", err
	}
	return c.changeAlert(ctx, "CancelGTTOrder", alertID, payload)
}
