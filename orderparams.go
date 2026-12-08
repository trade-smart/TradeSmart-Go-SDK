package tradesmart

// The parameters of the order, GTT and OCO writes and of OrderMargin (contract sections 2.4, 2.8 and 2.9).
// Every enum field resolves its value through the enum's Parse function (a wire code or an accepted word, any
// letter case), so ProductCNC, "CNC", "cnc" and "C" are the same product. The zero value of an optional
// field means "not given": a zero Price, a nil pointer, an empty string. Every rule is checked when the call
// is made; a parameter that breaks one is a *RequestValidationError naming its wire key, and nothing is sent.

// PlaceOrderParams are the parameters of PlaceOrder.
type PlaceOrderParams struct {
	// Exchange is the exchange (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym).
	Tradingsymbol string
	// Quantity is the order quantity in the exchange's trade units, at least 1 (qty). NFO and MCX count units
	// too: a whole multiple of the lot size.
	Quantity int64
	// TransactionType is BUY or SELL (trantype).
	TransactionType TransactionType
	// Product is the product (prd).
	Product Product
	// OrderType is the order type (prctyp).
	OrderType OrderType
	// Price is the limit price (prc): required and above 0 for LIMIT and SL, sent as "0" when not given on
	// MARKET and SL_M.
	Price Price
	// TriggerPrice is the stop trigger (trgprc): required and above 0 for SL and SL_M, refused for the other
	// order types.
	TriggerPrice Price
	// Validity is the retention (ret); empty is DAY.
	Validity Validity
	// DisclosedQuantity is the disclosed quantity (dscqty), from 0 to Quantity; nil is not sent.
	DisclosedQuantity *int64
	// Amo marks an after-market order (amo, always sent as "Yes" or "No").
	Amo bool
	// Tag is the order's own text (remarks), the key to find the order in Orders after an
	// *OrderStatusUnknownError; empty is not sent.
	Tag string
	// BookLossPrice is the stop-loss of a cover or bracket order (blprc): required for CO and BO.
	BookLossPrice Price
	// BookProfitPrice is the target of a bracket order (bpprc): required for BO, refused otherwise.
	BookProfitPrice Price
	// TrailPrice is the trailing stop of a cover or bracket order (trailprc).
	TrailPrice Price
	// MarketProtection is the market protection (mkt_protection).
	MarketProtection Price
	// AlgoID is the exchange-approved algo ID (algo_id), a non-blank string; nil sends ClientConfig.AlgoID
	// when that is set.
	AlgoID *string
}

// ModifyOrderParams are the parameters of ModifyOrder: the order's fields as they should be after the
// change.
type ModifyOrderParams struct {
	// Exchange is the exchange (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym).
	Tradingsymbol string
	// Quantity is the new quantity, at least 1 (qty).
	Quantity int64
	// Price is the new price (prc), with the rules of PlaceOrderParams.Price.
	Price Price
	// OrderType is the order type (prctyp); every order type is accepted, the server decides.
	OrderType OrderType
	// Product is the product (prd).
	Product Product
	// TriggerPrice is the stop trigger (trgprc), with the rules of PlaceOrderParams.TriggerPrice.
	TriggerPrice Price
	// Validity is the retention (ret); empty is not sent.
	Validity Validity
	// Tag is the order's text (remarks); empty is not sent.
	Tag string
	// BookLossPrice is the stop-loss of a cover or bracket order (blprc).
	BookLossPrice Price
	// BookProfitPrice is the target of a bracket order (bpprc).
	BookProfitPrice Price
	// TrailPrice is the trailing stop of a cover or bracket order (trailprc).
	TrailPrice Price
	// AlgoID is the exchange-approved algo ID (algo_id), a non-blank string; nil sends ClientConfig.AlgoID
	// when that is set.
	AlgoID *string
}

// OrderMarginParams are the parameters of OrderMargin.
type OrderMarginParams struct {
	// Exchange is the exchange (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym).
	Tradingsymbol string
	// Quantity is the quantity, at least 1 (qty).
	Quantity int64
	// Price is the price (prc), required and at least 0.
	Price Price
	// Product is the product (prd).
	Product Product
	// TransactionType is BUY or SELL (trantype).
	TransactionType TransactionType
	// OrderType is the order type (prctyp).
	OrderType OrderType
	// TriggerPrice is the stop trigger (trgprc); the zero Price is not sent.
	TriggerPrice Price
	// BookLossPrice is the stop-loss of a cover or bracket order (blprc); the zero Price is not sent.
	BookLossPrice Price
	// OrderID is the order being modified (norenordno); empty is not sent.
	OrderID string
	// SnoNumber is the cover or bracket leg number (snonum); empty is not sent.
	SnoNumber string
}

// PlaceGttParams are the parameters of PlaceGtt: the alert and the order it places when it triggers.
type PlaceGttParams struct {
	// Exchange is NSE, NFO, BSE, BFO or MCX (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym).
	Tradingsymbol string
	// AlertType is the alert family (ai_t); the two OCO codes are refused: use PlaceOco.
	AlertType GttAlertType
	// TriggerValue is the value the alert waits for (d), a finite number of any sign. It is not
	// TriggerPrice, the stop trigger of the order.
	TriggerValue Price
	// Quantity is the order quantity in the exchange's trade units, at least 1 (qty).
	Quantity int64
	// TransactionType is BUY or SELL (trantype).
	TransactionType TransactionType
	// Product is CNC, NRML or CO (prd).
	Product Product
	// OrderType is the order type (prctyp).
	OrderType OrderType
	// Tag is the GTT's text (remarks), required and non-blank: the key to find it in PendingGtts after an
	// *OrderStatusUnknownError.
	Tag string
	// Price is the order price (prc), with the rules of PlaceOrderParams.Price.
	Price Price
	// TriggerPrice is the order's stop trigger (trgprc), with the rules of PlaceOrderParams.TriggerPrice.
	TriggerPrice Price
	// Validity is the order's retention (ret); empty is DAY on PlaceGtt and refused on ModifyGtt.
	Validity Validity
	// AlertValidity is how long the alert lives (validity): GTT or DAY; empty is GTT on PlaceGtt and refused
	// on ModifyGtt.
	AlertValidity GttValidity
	// DisclosedQuantity is the disclosed quantity (dscqty), from 0 to Quantity; nil is not sent.
	DisclosedQuantity *int64
}

// ModifyGttParams are the parameters of ModifyGtt: every field of the GTT again, also the unchanged ones.
// Validity and AlertValidity have no default here: an empty one is refused, so a modify never silently
// changes them.
type ModifyGttParams struct {
	// Exchange is NSE, NFO, BSE, BFO or MCX (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym).
	Tradingsymbol string
	// AlertType is the alert family (ai_t); send the original (the server decides whether it may change).
	AlertType GttAlertType
	// TriggerValue is the value the alert waits for (d).
	TriggerValue Price
	// Quantity is the order quantity, at least 1 (qty).
	Quantity int64
	// TransactionType is BUY or SELL (trantype).
	TransactionType TransactionType
	// Product is CNC, NRML or CO (prd).
	Product Product
	// OrderType is the order type (prctyp).
	OrderType OrderType
	// Tag is the GTT's text (remarks), required and non-blank.
	Tag string
	// Price is the order price (prc).
	Price Price
	// TriggerPrice is the order's stop trigger (trgprc).
	TriggerPrice Price
	// Validity is the order's retention (ret), required.
	Validity Validity
	// AlertValidity is how long the alert lives (validity), GTT or DAY, required.
	AlertValidity GttValidity
	// DisclosedQuantity is the disclosed quantity (dscqty); nil is not sent (pass it again to keep it).
	DisclosedQuantity *int64
}

// OcoLeg is one side of an OCO: the trigger value and the order sent when the last price reaches it.
type OcoLeg struct {
	// TriggerValue is the value the last price must reach (the leg's oivariable d), above 0, sent with its
	// digits.
	TriggerValue Price
	// Price is the order price (prc): required and above 0 for LIMIT and SL, sent as "0" when not given on
	// MARKET and SL_M.
	Price Price
	// OrderType is the order type (prctyp); empty is LIMIT.
	OrderType OrderType
	// TriggerPrice is the stop trigger of the leg's order (trgprc): required for SL and SL_M, refused
	// otherwise. It is not the OCO trigger value.
	TriggerPrice Price
}

// PlaceOcoParams are the parameters of PlaceOco: a stop-loss and a target that close one position. The
// stop-loss is always sent first (x, place_order_params), the target second (y, place_order_params_leg2).
type PlaceOcoParams struct {
	// Exchange is NSE, NFO, BSE, BFO or MCX (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym).
	Tradingsymbol string
	// TransactionType is the side of both legs: BUY closes a short (the stop-loss trigger above the target
	// trigger), SELL closes a long (the stop-loss trigger below the target trigger).
	TransactionType TransactionType
	// Quantity is the quantity of both legs in trade units, at least 1 (qty).
	Quantity int64
	// Product is CNC, NRML or CO (prd).
	Product Product
	// StopLoss is the stop-loss leg.
	StopLoss OcoLeg
	// Target is the target leg.
	Target OcoLeg
	// Tag is the text of both legs (remarks), non-blank when given; empty is not sent.
	Tag string
	// Validity is the legs' retention (ret); empty is DAY on PlaceOco and refused on ModifyOco.
	Validity Validity
	// AlertValidity is how long the OCO lives (validity): GTT or DAY; empty is GTT on PlaceOco and refused
	// on ModifyOco.
	AlertValidity GttValidity
}

// ModifyOcoParams are the parameters of ModifyOco: the whole OCO again. Validity and AlertValidity have no
// default here: an empty one is refused, so a modify never silently changes them.
type ModifyOcoParams struct {
	// Exchange is NSE, NFO, BSE, BFO or MCX (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym).
	Tradingsymbol string
	// TransactionType is the side of both legs.
	TransactionType TransactionType
	// Quantity is the quantity of both legs, at least 1 (qty).
	Quantity int64
	// Product is CNC, NRML or CO (prd).
	Product Product
	// StopLoss is the stop-loss leg.
	StopLoss OcoLeg
	// Target is the target leg.
	Target OcoLeg
	// Tag is the text of both legs (remarks), non-blank when given; empty is not sent.
	Tag string
	// Validity is the legs' retention (ret), required.
	Validity Validity
	// AlertValidity is how long the OCO lives (validity), GTT or DAY, required.
	AlertValidity GttValidity
}
