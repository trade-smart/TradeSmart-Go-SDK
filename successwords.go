package tradesmart

import "strings"

// The per-endpoint success words of contract section 4.2.1. Only the documented or the observed word is a
// success: the three GTT and three OCO writes succeed on their word compared ignoring letter case only
// (nothing trimmed or normalised) and need a non-blank string al_id and no emsg other than a blank string;
// both cancels succeed on the observed "OI deleted" (the documented "Oi delete success" is an unknown
// outcome). "Invalid Oi" (the same comparison) on the GTT and OCO modify and cancel is a definite failure.
// The three iceberg writes succeed on the string "true", exact, and "false" is their definite failure;
// every other endpoint succeeds only on "Ok", exact. Endpoint names are the canonical spellings
// (PlaceGTTOrder): a call reaches classify through canonicalRequestName or a typed method.

const (
	// statOk is the success word of every endpoint without its own.
	statOk = "Ok"
	// statNotOk is the definite failure word of every endpoint.
	statNotOk = "Not_Ok"
	// statInvalidOi is the definite failure word of the GTT and OCO modify and cancel, and that error's
	// message.
	statInvalidOi = "Invalid Oi"
	// statIcebergFalse is the definite failure word of the iceberg writes (exact).
	statIcebergFalse = "false"
	// alertIDField is the field a GTT or OCO write's success reply must carry as a non-blank string.
	alertIDField = "al_id"
)

// successRule is what classify needs to know about an endpoint's own words.
type successRule struct {
	// word is the success stat.
	word string
	// foldCase compares word ignoring letter case only (the GTT and OCO writes).
	foldCase bool
	// ackField is the field a success must carry as a non-blank string ("" for none).
	ackField string
	// invalidOi makes statInvalidOi a definite failure (the GTT and OCO modify and cancel).
	invalidOi bool
	// iceberg makes statIcebergFalse a definite failure (the iceberg writes).
	iceberg bool
}

// ownWords reports whether the endpoint has a success word of its own (the GTT, OCO and iceberg writes):
// such an endpoint acknowledges with an object, so a JSON array is never its answer.
func (r successRule) ownWords() bool { return r.word != statOk }

// isSuccess reports whether stat (any JSON value) is the success word; a stat that is not a string never is.
func (r successRule) isSuccess(stat any) bool {
	text, ok := stat.(string)
	if !ok {
		return false
	}
	if r.foldCase {
		return foldWord(text) == foldWord(r.word)
	}
	return text == r.word
}

// isInvalidOi reports whether stat is the definite failure word "Invalid Oi" of this endpoint.
func (r successRule) isInvalidOi(stat any) bool {
	text, ok := stat.(string)
	return ok && r.invalidOi && foldWord(text) == foldWord(statInvalidOi)
}

// successRuleOf returns the rule of a canonical endpoint name; any other name answers "Ok".
func successRuleOf(endpoint string) successRule {
	switch endpoint {
	case "PlaceGTTOrder":
		return successRule{word: "Oi created", foldCase: true, ackField: alertIDField}
	case "ModifyGTTOrder":
		return successRule{word: "Oi replaced", foldCase: true, ackField: alertIDField, invalidOi: true}
	case "CancelGTTOrder":
		return successRule{word: "OI deleted", foldCase: true, ackField: alertIDField, invalidOi: true}
	case "PlaceOCOOrder":
		return successRule{word: "OI created", foldCase: true, ackField: alertIDField}
	case "ModifyOCOOrder":
		return successRule{word: "OI replaced", foldCase: true, ackField: alertIDField, invalidOi: true}
	case "CancelOCOOrder":
		return successRule{word: "OI deleted", foldCase: true, ackField: alertIDField, invalidOi: true}
	case "PlaceIceBergOrder", "ModifyIceBergOrder", "CancelIceBergOrder":
		return successRule{word: "true", iceberg: true}
	default:
		return successRule{word: statOk}
	}
}

// checkHint is the read that tells what an ambiguous call did: pending_gtts() for the GTT and OCO writes,
// else orders() (the contract's words, as the outcome log uses them).
func checkHint(endpoint string) string {
	if successRuleOf(endpoint).ackField == alertIDField {
		return "pending_gtts()"
	}
	return "orders()"
}

// foldWord is case folding for comparing against an ASCII word: equal to Python's str.casefold() whenever
// that result is ASCII. ASCII letters are lower-cased, and the non-ASCII characters whose Python case fold
// is pure ASCII expand (the sharp s in both cases, the long s, the Kelvin sign and the ff, fi, fl, ffi, ffl
// and st ligatures). Any other character is kept: its Python fold is not ASCII, so it cannot match an ASCII
// word either way. Not a general Unicode case fold.
func foldWord(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		case r == 0x00DF || r == 0x1E9E: // sharp s, capital sharp s
			b.WriteString("ss")
		case r == 0x017F: // long s
			b.WriteByte('s')
		case r == 0x212A: // Kelvin sign
			b.WriteByte('k')
		case r == 0xFB00:
			b.WriteString("ff")
		case r == 0xFB01:
			b.WriteString("fi")
		case r == 0xFB02:
			b.WriteString("fl")
		case r == 0xFB03:
			b.WriteString("ffi")
		case r == 0xFB04:
			b.WriteString("ffl")
		case r == 0xFB05 || r == 0xFB06:
			b.WriteString("st")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
