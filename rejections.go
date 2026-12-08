package tradesmart

import "strings"

// Known order-refusal texts (contract section 4.2.2). TradeSmart sends no error codes for these refusals, so
// they are recognised by text, here only: one tested list shared by every SDK
// (specifications/conformance/rejection_texts.json). Only texts observed in TradeSmart responses are used; a
// marker is a specific phrase, never a single word, because a false positive is worse than a miss.

// priceBand is the kind RejectionKind returns for a price-band refusal.
const priceBand = "price_band"

// priceBandMarkers are the upper-case substrings of the observed price-band refusals:
//   - LPP RANGE: NSE, "17070: The Price is out of the current LPP range." (production).
//   - BEYOND LPP LIMIT: BSE, "SELL ORDER PRICE [...] IS BEYOND LPP LIMIT: [...]" (production).
//   - CHECK CIRCUIT LIMIT: RMS, "RED:RULE:{Check circuit limit including square off order}..." (production
//     mock sessions).
//   - BEYOND CIRCUIT LIMITS: exchange, "LIMIT PRICE: ... BEYOND CIRCUIT LIMITS, UPPER CIRCUIT = ..." (UAT).
var priceBandMarkers = [...]string{"LPP RANGE", "BEYOND LPP LIMIT", "CHECK CIRCUIT LIMIT", "BEYOND CIRCUIT LIMITS"}

// RejectionKind returns the kind of an order refusal text: "price_band" when it holds an observed price-band
// marker (LPP RANGE, BEYOND LPP LIMIT, CHECK CIRCUIT LIMIT or BEYOND CIRCUIT LIMITS; ASCII letter case
// ignored), else the empty string. Use it on an order-book row's rejection reason (Order.RejectReason, when
// not nil) or any error message; an empty text gives the empty string. A *PriceBandError carries the same
// verdict for the order calls that raise it.
func RejectionKind(text string) string {
	if text == "" {
		return ""
	}
	folded := asciiUpper(text)
	for _, marker := range priceBandMarkers {
		if strings.Contains(folded, marker) {
			return priceBand
		}
	}
	return ""
}

// asciiUpper returns s with the ASCII letters a-z in upper case and every other byte unchanged (contract
// section 4.2.2: ASCII case folding only). strings.ToUpper would also map non-ASCII look-alikes of marker
// letters (the dotless i, the long s) to ASCII ones, which another SDK's case mapping need not do.
func asciiUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - ('a' - 'A')
		}
	}
	return string(b)
}

// priceBandEndpoint reports whether a price-band refusal of endpoint (its canonical name) is a
// *PriceBandError: the four order calls PlaceOrder, PlaceMultiOrder, ModifyOrder and ExitSNOOrder. Every
// other call (GTT, OCO, iceberg, CancelOrder) keeps *OrderRejectedError.
func priceBandEndpoint(endpoint string) bool {
	switch endpoint {
	case "PlaceOrder", "PlaceMultiOrder", "ModifyOrder", "ExitSNOOrder":
		return true
	}
	return false
}
