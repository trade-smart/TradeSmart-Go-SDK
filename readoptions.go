package tradesmart

// HoldingsOptions are the options of Holdings; nil means the defaults.
type HoldingsOptions struct {
	// Product is the product whose holdings are read: a member or its word in any letter case ("nrml" is
	// ProductNRML); empty means ProductCNC. An unknown product is a *RequestValidationError on field prd.
	Product Product
}

// HistoricalDataOptions are the options of HistoricalData; nil means no time range and the server's
// default interval (1 minute).
type HistoricalDataOptions struct {
	// From is the start time (wire st); the zero TimeInput leaves it out.
	From TimeInput
	// To is the end time (wire et); the zero TimeInput leaves it out.
	To TimeInput
	// Interval is the candle interval in minutes as text: one of 1, 3, 5, 10, 15, 30, 60, 120 or 240
	// (wire intrv); empty leaves it out. Any other text is a *RequestValidationError on field intrv.
	Interval string
}
