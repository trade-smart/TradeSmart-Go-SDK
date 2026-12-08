package tradesmart

import (
	"strconv"
	"strings"
)

// ScripKey is one stream instrument: an exchange and a token, written EXCH|TOKEN on the wire (contract
// section 9.2). The exchange may be given in any letter case and with surrounding whitespace; it must be a
// known exchange and is sent as its upper-case wire code. The token must be non-empty, without |, # or
// whitespace. ParseScripKey reads the text form; a stream checks every key it is given and refuses an invalid
// one with a *RequestValidationError that names the key's position, never its value.
type ScripKey struct {
	// Exchange is the exchange, for example "NSE".
	Exchange string
	// Token is the instrument token, for example "22".
	Token string
}

// ParseScripKey parses one "EXCH|TOKEN" key, such as "NSE|22" or "nse|22", split at the first |. The result
// holds the exchange's wire code ("NSE"). An invalid key is a *RequestValidationError, for example
// "Invalid request parameters: instruments.0 (unknown exchange)".
func ParseScripKey(s string) (ScripKey, error) {
	return scripKeyFromText(s, 0)
}

// String returns the key as EXCH|TOKEN, with the fields as they are held.
func (k ScripKey) String() string { return k.Exchange + "|" + k.Token }

// scripKeyFromText parses item index of an instruments argument; a refusal names instruments.<index>.
func scripKeyFromText(text string, index int) (ScripKey, error) {
	exchange, token, found := strings.Cut(text, "|")
	if !found {
		return ScripKey{}, invalidInstrument(index, "expected EXCH|TOKEN")
	}
	return checkedScripKey(ScripKey{Exchange: exchange, Token: token}, index)
}

// checkedScripKey returns k with the exchange's wire code, or the refusal of item index.
func checkedScripKey(k ScripKey, index int) (ScripKey, error) {
	exchange := ParseExchange(k.Exchange)
	if !exchange.IsKnown() {
		return ScripKey{}, invalidInstrument(index, "unknown exchange")
	}
	if !validScripToken(k.Token) {
		return ScripKey{}, invalidInstrument(index, "invalid token")
	}
	return ScripKey{Exchange: string(exchange), Token: k.Token}, nil
}

// validScripToken reports whether token is non-empty and holds no |, # or whitespace (Python's isspace).
func validScripToken(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r == '|' || r == '#' || isPySpace(r) {
			return false
		}
	}
	return true
}

// normaliseScripKeys checks every key and returns their EXCH|TOKEN wire keys, duplicates removed (the first
// kept) and in order (contract section 9.2, vectors scrip_keys.json).
func normaliseScripKeys(keys []ScripKey) ([]string, error) {
	wire := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for i, k := range keys {
		checked, err := checkedScripKey(k, i)
		if err != nil {
			return nil, err
		}
		key := checked.String()
		if _, dup := seen[key]; !dup {
			seen[key] = struct{}{}
			wire = append(wire, key)
		}
	}
	return wire, nil
}

// invalidInstrument is the refusal of item index of an instruments argument: loc ["instruments", "<index>"],
// type value_error, reason as msg (a fixed text, never a value).
func invalidInstrument(index int, reason string) *RequestValidationError {
	position := strconv.Itoa(index)
	return &RequestValidationError{
		TradeSmartError: TradeSmartError{Message: "Invalid request parameters: instruments." + position + " (" + reason + ")"},
		Errors:          []FieldError{{Type: "value_error", Loc: []string{"instruments", position}, Msg: reason}},
	}
}
