package tradesmart

import "context"

// Request calls any endpoint (contract section 2.5): the escape hatch for endpoints without a method of
// their own. It returns the parsed JSON body as it came: a *RawObject (an object, keys in order, numbers as
// their exact text) or a []any (a list), with no endpoint-specific decoding.
//
// The endpoint is trimmed of whitespace and slashes and must then be ASCII letters only, else a
// *ConfigurationError. The names the safety and rate-limit rules know (PlaceOrder, PlaceMultiOrder,
// ModifyOrder, CancelOrder, ExitSNOOrder, GenAcsTok, the GTT, OCO and iceberg writes, GetQuotes,
// GetQuotesMultiple, TPSeries, GetOptionChain) match ignoring letter case and take their documented
// spelling, so "placeorder" is PlaceOrder: state-changing (sent at most once, never retried, logged in the
// order outcome log) and in the orders rate group. Every other name is sent as given.
//
// payload is nil, a Payload (keys sent in order), a []Field or a map[string]any (keys sent sorted); values
// are strings, decimal.Decimal, Price, integers, bools ("Yes"/"No"), the SDK's enums, nested payloads and
// []any. A float, a nil value or any other type is a *RequestValidationError and nothing is sent. uid (the
// client id) is added last when the payload has none.
//
// The call is always authenticated (use GenerateSession to log in) and a Not_Ok "no data" reply is an
// *APIError (never an empty list). A state-changing call that expects a list and gets an Ok object is an
// *OrderStatusUnknownError: the request may have been executed. The success words of contract section 4.2.1
// apply by name (the GTT and OCO writes need their word and a non-blank al_id).
//
// Cancelling ctx before the request is handed over (during a rate-limit or connection wait) sends nothing
// and returns ctx's error; cancelling it after a state-changing request was sent returns an
// *OrderStatusUnknownError for which errors.Is(err, context.Canceled) (or context.DeadlineExceeded) holds.
func (c *TradeSmart) Request(ctx context.Context, endpoint string, payload any, opts *RequestOptions) (any, error) {
	spec, err := c.requestSpec(endpoint, payload, opts)
	if err != nil {
		return nil, err
	}
	return call(ctx, c, spec)
}

// requestSpec builds the call of Request, normalised: nothing is sent when it fails.
func (c *TradeSmart) requestSpec(endpoint string, payload any, opts *RequestOptions) (callSpec[any], error) {
	if opts == nil {
		opts = &RequestOptions{}
	}
	name, err := canonicalRequestName(endpoint)
	if err != nil {
		return callSpec[any]{}, err
	}
	wire, err := requestPayload(payload)
	if err != nil {
		return callSpec[any]{}, err
	}
	hasUID := false
	for _, key := range wire.keys {
		hasUID = hasUID || key == "uid"
	}
	if !hasUID {
		wire.keys = append(wire.keys, "uid")
		wire.items = append(wire.items, orderedValue{text: c.clientID})
	}
	expect := expectObject
	if opts.ExpectList {
		expect = expectList
	}
	spec := callSpec[any]{
		endpoint:      name.Endpoint,
		payload:       wire,
		stateChanging: opts.StateChanging,
		expect:        expect,
		decode:        func(body any, _ rawResponse) (any, error) { return body, nil },
		ackID:         requestAckID(name.Endpoint),
	}
	return spec.normalized()
}

// requestPayload converts a Request payload to its wire form, an object.
func requestPayload(payload any) (orderedValue, error) {
	switch payload.(type) {
	case nil:
		return orderedValue{kind: orderedObject}, nil
	case Payload, []Field, map[string]any:
		return toOrdered(payload)
	default:
		return orderedValue{}, validationError("", "type_error",
			"the payload must be a Payload, []Field or map[string]any")
	}
}

// requestAckID reads the acknowledged id of a Request result for the outcome line: its al_id for the GTT
// and OCO writes, else its norenordno, when that is text.
func requestAckID(endpoint string) func(any) string {
	key := "norenordno"
	if outcomeIDKey(endpoint) == alertIDField {
		key = alertIDField
	}
	return func(result any) string {
		obj, ok := result.(*RawObject)
		if !ok {
			return ""
		}
		value, _ := obj.Get(key)
		text, _ := value.(string)
		return text
	}
}
