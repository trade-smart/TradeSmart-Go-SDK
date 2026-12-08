package tradesmart

import "context"

// The OCO writes (contract section 2.9). An OCO is a multi-day exit held on TradeSmart's server: a
// stop-loss and a target order wait behind their own trigger values; when the last price reaches one, that
// order is sent and the other is cancelled. A trigger already crossed when the OCO is placed may fire at
// once. The writes follow the GTT rules: sent at most once, never retried, success only on the observed
// word with a non-blank al_id, "Invalid Oi" on a modify or cancel an *OrderRejectedError, anything
// ambiguous an *OrderStatusUnknownError (check PendingGtts before acting).

// PlaceOco places an OCO and returns its alert id (al_id).
func (c *TradeSmart) PlaceOco(ctx context.Context, p PlaceOcoParams) (string, error) {
	payload, err := ocoPayload(c.clientID, false, "", p)
	if err != nil {
		return "", err
	}
	return call(ctx, c, alertWrite("PlaceOCOOrder", payload))
}

// ModifyOco changes the OCO alertID (the whole OCO is sent again) and returns the acknowledged alert id.
func (c *TradeSmart) ModifyOco(ctx context.Context, alertID string, p ModifyOcoParams) (string, error) {
	payload, err := ocoPayload(c.clientID, true, alertID, PlaceOcoParams(p))
	if err != nil {
		return "", err
	}
	return c.changeAlert(ctx, "ModifyOCOOrder", alertID, payload)
}

// CancelOco cancels the OCO alertID and returns the acknowledged alert id.
func (c *TradeSmart) CancelOco(ctx context.Context, alertID string) (string, error) {
	payload, err := cancelAlertPayload(c.clientID, alertID)
	if err != nil {
		return "", err
	}
	return c.changeAlert(ctx, "CancelOCOOrder", alertID, payload)
}
