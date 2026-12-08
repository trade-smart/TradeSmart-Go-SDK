package tradesmart

import "strings"

// The client-side rate groups of contract section 3.4 a request name belongs to. The orders group counts
// PlaceOrder, PlaceMultiOrder, ModifyOrder, CancelOrder and ExitSNOOrder (not the GTT, OCO and iceberg calls).
const (
	rateGroupOrders      = "orders"
	rateGroupQuotes      = "quotes"
	rateGroupTPSeries    = "tpseries"
	rateGroupOptionChain = "option_chain"
)

// requestName is what the safety and rate-limit rules know about an endpoint name (contract section 2.5).
type requestName struct {
	// Endpoint is the name to send: the documented spelling of a known name, else the trimmed name as given.
	Endpoint string
	// StateChanging reports whether the name itself changes state (never retried); a caller may still mark
	// any call state-changing.
	StateChanging bool
	// RateGroup is the client-side rate group, or "" for none.
	RateGroup string
}

// canonicalRequestName normalises a Request endpoint name: surrounding whitespace (as Python's str.strip()
// defines it) and then surrounding slashes are removed, the rest must be ASCII letters only, and a known
// name matches ignoring letter case and takes its documented spelling (" /placeorder/ " is PlaceOrder), so
// the safety and rate-limit rules cannot be bypassed by another spelling. Any other name is kept as given
// ("limits" stays "limits"). A name that is not ASCII letters is a *ConfigurationError that does not
// repeat the name.
func canonicalRequestName(name string) (requestName, error) {
	trimmed := strings.Trim(pyStrip(name), "/")
	if trimmed == "" || !isASCIILetters(trimmed) {
		return requestName{}, newConfigurationError("endpoint must be a TradeSmart endpoint name made of " +
			"ASCII letters only (for example Limits), without slashes, dots or spaces")
	}
	if known, ok := knownRequestName(strings.ToLower(trimmed)); ok {
		return known, nil
	}
	return requestName{Endpoint: trimmed}, nil
}

func isASCIILetters(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// knownRequestName returns the names the safety and rate-limit rules know, by their lower-case spelling:
// the state-changing names (PlaceOrder, PlaceMultiOrder, ModifyOrder, CancelOrder, ExitSNOOrder,
// GenAcsTok, the GTT, OCO and iceberg writes) and the rate-limited reads.
func knownRequestName(lower string) (requestName, bool) {
	switch lower {
	case "placeorder":
		return requestName{"PlaceOrder", true, rateGroupOrders}, true
	case "placemultiorder":
		return requestName{"PlaceMultiOrder", true, rateGroupOrders}, true
	case "modifyorder":
		return requestName{"ModifyOrder", true, rateGroupOrders}, true
	case "cancelorder":
		return requestName{"CancelOrder", true, rateGroupOrders}, true
	case "exitsnoorder":
		return requestName{"ExitSNOOrder", true, rateGroupOrders}, true
	case "genacstok":
		return requestName{"GenAcsTok", true, ""}, true
	case "placegttorder":
		return requestName{"PlaceGTTOrder", true, ""}, true
	case "modifygttorder":
		return requestName{"ModifyGTTOrder", true, ""}, true
	case "cancelgttorder":
		return requestName{"CancelGTTOrder", true, ""}, true
	case "placeocoorder":
		return requestName{"PlaceOCOOrder", true, ""}, true
	case "modifyocoorder":
		return requestName{"ModifyOCOOrder", true, ""}, true
	case "cancelocoorder":
		return requestName{"CancelOCOOrder", true, ""}, true
	case "placeicebergorder":
		return requestName{"PlaceIceBergOrder", true, ""}, true
	case "modifyicebergorder":
		return requestName{"ModifyIceBergOrder", true, ""}, true
	case "cancelicebergorder":
		return requestName{"CancelIceBergOrder", true, ""}, true
	case "getquotes":
		return requestName{"GetQuotes", false, rateGroupQuotes}, true
	case "getquotesmultiple":
		return requestName{"GetQuotesMultiple", false, rateGroupQuotes}, true
	case "tpseries":
		return requestName{"TPSeries", false, rateGroupTPSeries}, true
	case "getoptionchain":
		return requestName{"GetOptionChain", false, rateGroupOptionChain}, true
	default:
		return requestName{}, false
	}
}
