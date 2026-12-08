package tradesmart

import "github.com/shopspring/decimal"

// The OCO readers of the GTT rows (contract section 2.9): IsOco, StopLoss and Target on Gtt (PendingGtts)
// and TriggeredGtt (TriggeredGtts). The sides are chosen by the row's alert type and the trigger values,
// never by slot or by a leg's own transaction type: for an OCO_BUY row the leg with the higher trigger is
// the stop-loss, for an OCO_SELL row the leg with the lower one. A leg pairs with its trigger by var_name
// (x for the first leg, y for the second), never by list position.

// IsOco reports whether the row is an OCO (its alert type is one of the two OCO codes).
func (g *Gtt) IsOco() bool { return g != nil && isOcoRow(g.AlertType) }

// StopLoss is the stop-loss side of an OCO row, or nil when the row is not an OCO, its two triggers are
// equal, or a leg or trigger is missing.
func (g *Gtt) StopLoss() *OcoSide {
	if g == nil {
		return nil
	}
	stopLoss, _ := ocoSides(g.AlertType, g.OcoFirst, g.OcoSecond, g.OcoTriggers)
	return stopLoss
}

// Target is the target side of an OCO row, or nil as StopLoss.
func (g *Gtt) Target() *OcoSide {
	if g == nil {
		return nil
	}
	_, target := ocoSides(g.AlertType, g.OcoFirst, g.OcoSecond, g.OcoTriggers)
	return target
}

// IsOco reports whether the row is an OCO (its alert type is one of the two OCO codes).
func (g *TriggeredGtt) IsOco() bool { return g != nil && isOcoRow(g.AlertType) }

// StopLoss is the stop-loss side of an OCO row, or nil as Gtt.StopLoss.
func (g *TriggeredGtt) StopLoss() *OcoSide {
	if g == nil {
		return nil
	}
	stopLoss, _ := ocoSides(g.AlertType, g.OcoFirst, g.OcoSecond, g.OcoTriggers)
	return stopLoss
}

// Target is the target side of an OCO row, or nil as Gtt.StopLoss.
func (g *TriggeredGtt) Target() *OcoSide {
	if g == nil {
		return nil
	}
	_, target := ocoSides(g.AlertType, g.OcoFirst, g.OcoSecond, g.OcoTriggers)
	return target
}

func isOcoRow(alertType *GttAlertType) bool {
	return alertType != nil && isOcoAlertType(*alertType)
}

// ocoSides returns (stop-loss, target) of a row, or (nil, nil) when no side can be decided: not an OCO, a
// var_name given twice, a leg or a trigger missing, or equal triggers.
func ocoSides(alertType *GttAlertType, first, second *OcoLegRow, triggers []OcoTrigger) (*OcoSide, *OcoSide) {
	if !isOcoRow(alertType) || first == nil || second == nil {
		return nil, nil
	}
	var x, y *decimal.Decimal
	var xs, ys int
	for _, t := range triggers {
		if t.VarName == nil {
			continue
		}
		switch *t.VarName {
		case "x":
			xs++
			x = t.TriggerValue
		case "y":
			ys++
			y = t.TriggerValue
		}
	}
	if xs > 1 || ys > 1 || x == nil || y == nil || x.Equal(*y) {
		return nil, nil
	}
	firstSide := &OcoSide{Leg: *first, TriggerValue: *x}
	secondSide := &OcoSide{Leg: *second, TriggerValue: *y}
	higher, lower := firstSide, secondSide
	if x.LessThan(*y) {
		higher, lower = secondSide, firstSide
	}
	if *alertType == GttAlertTypeOCOBuy {
		return higher, lower
	}
	return lower, higher
}
