package tradesmart

import (
	"strconv"
	"strings"
	"time"
)

// Response classification (contract sections 4.2, 4.2.1 and 4.3), the sans-IO step between the transport
// and the models. The body is parsed whatever the HTTP status; stat and emsg decide. On a state-changing
// call a body that neither confirms nor definitely rejects the request is an *OrderStatusUnknownError,
// never a success or a rejection. No error wraps the parser's error, and every body or reply kept on an
// error is redacted.

// expectShape is the top-level JSON shape a call expects on success.
type expectShape int

const (
	// expectObject is a success object (most endpoints).
	expectObject expectShape = iota
	// expectList is a success list (the books, Request with ExpectList).
	expectList
)

// classKind is the outcome of classify.
type classKind int

const (
	// classOK is a success; body is the parsed reply (*RawObject or []any).
	classOK classKind = iota
	// classEmpty is the empty signal: a Not_Ok "no data" reply on an endpoint that allows empty; body is an
	// empty []any.
	classEmpty
	// classFailed is a failure; err is the error to return and body is nil.
	classFailed
)

// classified is the result of classify.
type classified struct {
	kind classKind
	body any
	err  error
}

// classify classifies one response of endpoint (its canonical name) at HTTP status. stateChanging marks a
// call that is never retried, so an ambiguous answer is an *OrderStatusUnknownError; expect is the shape
// asked for; allowEmpty makes a Not_Ok "no data" reply the empty signal and a bare [] a success where an
// object is expected (contract section 4.3; it never applies to the GTT, OCO and iceberg writes). A 3xx
// status is classified like a 2xx. On a 429 the *RateLimitError has no RetryAfter: the caller sets it from
// the response headers.
func classify(endpoint string, status int, body []byte, stateChanging bool, expect expectShape, allowEmpty bool) classified {
	c := classification{endpoint: endpoint, status: status, text: string(body), stateChanging: stateChanging}
	tree, err := parseJSON(body)
	if err != nil {
		// Rows 1-3 (a body nested too deeply to parse counts as not valid JSON).
		return c.unexpected("response is not valid JSON", nil)
	}
	rule := successRuleOf(endpoint)
	switch data := tree.(type) {
	case []any:
		return c.list(data, rule, expect, allowEmpty)
	case *RawObject:
		return c.object(data, rule, expect, allowEmpty)
	default:
		// Rows 17-18: a JSON scalar.
		return c.unexpected("unexpected response shape", nil)
	}
}

// classification is one response being classified.
type classification struct {
	endpoint      string
	status        int
	text          string
	stateChanging bool
}

// list classifies a JSON array (rows 4-7). An endpoint with its own success words acknowledges with an
// object, whatever expect says.
func (c classification) list(data []any, rule successRule, expect expectShape, allowEmpty bool) classified {
	if rule.ownWords() || (c.stateChanging && (c.status >= 400 || expect == expectObject)) {
		return c.unknown("expected a JSON object but received a list")
	}
	if c.status >= 400 {
		class, ok := statusClass(c.status)
		if !ok {
			class = apiPlain
			if c.status == 404 {
				class = apiNotFound
			}
		}
		return c.failed(class, c.endpoint+" failed: HTTP "+strconv.Itoa(c.status), "", nil, nil)
	}
	if expect == expectList || (allowEmpty && len(data) == 0) {
		return classified{kind: classOK, body: data}
	}
	return c.parseFailure("expected a JSON object but received a list")
}

// object classifies a JSON object (rows 8-18 with the success words of section 4.2.1).
func (c classification) object(data *RawObject, rule successRule, expect expectShape, allowEmpty bool) classified {
	stat, _ := data.Get("stat")
	if rule.isInvalidOi(stat) {
		// A definite failure decided by the stat alone (al_id, emsg and the HTTP status do not matter),
		// before the success check; emsg is the stat as received.
		text, _ := stat.(string)
		return c.failed(apiRejected, statInvalidOi, text, requestTimeOf(data), data)
	}
	what := "unexpected response shape"
	success := rule.isSuccess(stat)
	if success && rule.ackField != "" {
		if problem := ackProblem(data, rule.ackField); problem != "" {
			success = false
			what = "success word " + problem
		}
	}
	if success {
		// Rows 8-9.
		if expect == expectObject {
			return classified{kind: classOK, body: data}
		}
		const wrong = "expected a JSON list but received an object"
		if c.stateChanging {
			return c.unknown(wrong)
		}
		return c.parseFailure(wrong)
	}
	if stat == statNotOk {
		return c.notOk(data, []string{"emsg"}, allowEmpty && !rule.ownWords())
	}
	if rule.iceberg && stat == statIcebergFalse {
		return c.notOk(data, []string{"rejreason", "emsg"}, false)
	}
	// Rows 17-18: an object without a valid stat.
	return c.unexpected(what, data)
}

// notOk classifies a definite failure (rows 10-16); its text is the first non-blank string among keys.
func (c classification) notOk(data *RawObject, keys []string, allowEmpty bool) classified {
	emsg, hasEmsg := reasonOf(data, keys)
	if allowEmpty && hasEmsg && strings.Contains(asciiLower(emsg), "no data") {
		return classified{kind: classEmpty, body: []any{}}
	}
	var class apiClass
	switch {
	case c.status == 401 || c.status == 403 || (hasEmsg && isAuthenticationMessage(emsg)):
		class = apiAuthentication
	case c.status == 429:
		class = apiRateLimit
	case c.status >= 500:
		// A JSON Not_Ok is a definite answer: a write was not accepted.
		class = apiServer
		if c.stateChanging {
			class = apiRejected
		}
	case c.status == 404:
		class = apiNotFound
	case c.stateChanging:
		class = apiRejected
	default:
		class = apiPlain
	}
	if class == apiRejected && priceBandEndpoint(c.endpoint) && RejectionKind(emsg) == priceBand {
		class = apiPriceBand
	}
	message := c.endpoint + " failed (no error message from the server)"
	if hasEmsg && pyStrip(emsg) != "" {
		message = c.endpoint + " failed: " + emsg
	}
	return c.failed(class, message, emsg, requestTimeOf(data), data)
}

// unexpected is rows 1-3 and 17-18: unknown on a write; on a read the status class, else a parse error.
// reply is the object to keep as Raw on a status-class error, or nil.
func (c classification) unexpected(what string, reply *RawObject) classified {
	if c.stateChanging {
		return c.unknown(what)
	}
	if class, ok := statusClass(c.status); ok {
		return c.failed(class, c.endpoint+" failed: HTTP "+strconv.Itoa(c.status), "", nil, reply)
	}
	return c.parseFailure(what)
}

// unknown is an *OrderStatusUnknownError: the request may have been executed.
func (c classification) unknown(what string) classified {
	status := c.status
	return classified{kind: classFailed, err: unknownError(c.endpoint,
		what+" (HTTP "+strconv.Itoa(c.status)+"); the request may have been executed, check "+
			checkHint(c.endpoint)+" before retrying", &status, c.text)}
}

// parseFailure is a *ResponseParseError on a read.
func (c classification) parseFailure(what string) classified {
	return classified{kind: classFailed, err: parseError(c.endpoint+": "+what, c.text)}
}

// failed is an API error of class.
func (c classification) failed(class apiClass, message, emsg string, requestTime *time.Time, raw *RawObject) classified {
	status := c.status
	return classified{kind: classFailed, err: newAPIClassError(class, apiErrorOf(message, c.endpoint, &status, emsg,
		requestTime, raw))}
}

// apiClass names the API error classes a response maps to.
type apiClass int

const (
	apiPlain apiClass = iota
	apiAuthentication
	apiRateLimit
	apiNotFound
	apiServer
	apiRejected
	// apiPriceBand is apiRejected for a price-band refusal of an order call (a *PriceBandError).
	apiPriceBand
)

// newAPIClassError wraps base in the error type of class.
func newAPIClassError(class apiClass, base APIError) error {
	switch class {
	case apiAuthentication:
		return &AuthenticationError{APIError: base}
	case apiRateLimit:
		return &RateLimitError{APIError: base}
	case apiNotFound:
		return &NotFoundError{APIError: base}
	case apiServer:
		return &ServerError{APIError: base}
	case apiRejected:
		return &OrderRejectedError{APIError: base}
	case apiPriceBand:
		return &PriceBandError{OrderRejectedError{APIError: base}}
	default:
		return &base
	}
}

// statusClass is the status class of section 4.2: 429, 401/403 and 5xx; false for any other status (404
// and 3xx included).
func statusClass(status int) (apiClass, bool) {
	switch {
	case status == 429:
		return apiRateLimit, true
	case status == 401 || status == 403:
		return apiAuthentication, true
	case status >= 500:
		return apiServer, true
	default:
		return apiPlain, false
	}
}

// ackProblem says why a success word is not a success, or "" when it is: the ack field must be a non-blank
// string and emsg missing, null or a blank string.
func ackProblem(data *RawObject, ackField string) string {
	ack, _ := data.Get(ackField)
	if id, ok := ack.(string); !ok || pyStrip(id) == "" {
		return "without a non-blank " + ackField
	}
	switch emsg, _ := data.Get("emsg"); v := emsg.(type) {
	case nil:
		return ""
	case string:
		if pyStrip(v) == "" {
			return ""
		}
	}
	return "with an error message"
}

// reasonOf returns the first non-blank string among keys, else the first string; false when none is a
// string (a missing, null or non-string emsg).
func reasonOf(data *RawObject, keys []string) (string, bool) {
	first, found := "", false
	for _, key := range keys {
		value, _ := data.Get(key)
		text, ok := value.(string)
		if !ok {
			continue
		}
		if pyStrip(text) != "" {
			return text, true
		}
		if !found {
			first, found = text, true
		}
	}
	return first, found
}

// requestTimeOf reads the reply's request_time (IST text), or nil when it is missing or not a known form.
func requestTimeOf(data *RawObject) *time.Time {
	value, _ := data.Get("request_time")
	t, _ := fieldISTDateTime(value, nil) // never an error: an unknown form is nil
	return t
}

// isAuthenticationMessage reports whether emsg holds an authentication word of row 11, ignoring case as
// Python's re.IGNORECASE does for these ASCII words.
func isAuthenticationMessage(emsg string) bool {
	authWords := [...]string{"session expired", "invalid access token", "invalid session", "invalid user id",
		"invalid acct id"}
	folded := authFold(emsg)
	for _, word := range authWords {
		if strings.Contains(folded, word) {
			return true
		}
	}
	return false
}

// authFold is the case equivalence of Python's re.IGNORECASE on a str pattern, for the ASCII words of row
// 11: ASCII letters lower-cased, and the non-ASCII characters that match an ASCII letter there (the dotted
// capital I and the dotless i match i, the long s matches s, the Kelvin sign matches k, as in "invalid
// access token"). Any other character is kept and so never matches.
func authFold(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r == 0x0130 || r == 0x0131:
			return 'i'
		case r == 0x017F:
			return 's'
		case r == 0x212A:
			return 'k'
		default:
			return r
		}
	}, s)
}

// asciiLower lower-cases ASCII letters only. For finding the ASCII text "no data" it equals Python's
// str.lower(): no other character lowers to one of its letters.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}
