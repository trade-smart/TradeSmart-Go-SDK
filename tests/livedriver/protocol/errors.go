//go:build livedriver

package protocol

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// The error replies of the protocol and the masking of every text the driver writes to stderr or puts in a
// reply.

const (
	// unknownType is the contract name of an ambiguous outcome.
	unknownType = "OrderStatusUnknownError"
	// networkType is the contract name of a read whose outcome cannot be reported.
	networkType = "NetworkError"
	// maskText is what a masked secret becomes.
	maskText = "***"
)

// preSend are the errors that say nothing was sent; after a state-changing request was handed over they are
// not believed.
var preSend = []string{"ValueError", "RequestValidationError", "ConfigurationError"}

// unreplyable is an outcome the SDK gave but the driver cannot put in a reply: never a success, never a guess.
type unreplyable struct{ message string }

func (e *unreplyable) Error() string { return e.message }

// panicked is an SDK call that ended in a panic.
type panicked struct{ value any }

func (e *panicked) Error() string {
	return fmt.Sprintf("the SDK call ended in a panic (%T); its outcome is unknown", e.value)
}

// contractType is the contract name of an SDK error, most specific first; false when it is none of them.
func contractType(err error) (string, bool) {
	var (
		rejected   *tradesmart.OrderRejectedError
		auth       *tradesmart.AuthenticationError
		limited    *tradesmart.RateLimitError
		notFound   *tradesmart.NotFoundError
		server     *tradesmart.ServerError
		api        *tradesmart.APIError
		parse      *tradesmart.ResponseParseError
		unknown    *tradesmart.OrderStatusUnknownError
		timeout    *tradesmart.RequestTimeoutError
		network    *tradesmart.NetworkError
		validation *tradesmart.RequestValidationError
		config     *tradesmart.ConfigurationError
	)
	switch {
	case errors.As(err, &rejected):
		return "OrderRejectedError", true
	case errors.As(err, &auth):
		return "AuthenticationError", true
	case errors.As(err, &limited):
		return "RateLimitError", true
	case errors.As(err, &notFound):
		return "NotFoundError", true
	case errors.As(err, &server):
		return "ServerError", true
	case errors.As(err, &api):
		return "APIError", true
	case errors.As(err, &parse):
		return "ResponseParseError", true
	case errors.As(err, &unknown):
		return unknownType, true
	case errors.As(err, &timeout):
		return "RequestTimeoutError", true
	case errors.As(err, &network):
		return networkType, true
	case errors.As(err, &validation):
		return "RequestValidationError", true
	case errors.As(err, &config):
		return "ConfigurationError", true
	}
	return "", false
}

// isValueError reports the contract's ValueError: a refused argument, or a helper's invalid input.
func isValueError(err error) bool {
	var arg *argError
	return errors.As(err, &arg) || errors.Is(err, greeks.ErrInvalidInput) || errors.Is(err, analytics.ErrInvalidInput)
}

// errContext is what an error reply needs to know about its call.
type errContext struct {
	method string
	// write: the call is state-changing; sentAny / writeSent: a request / a state-changing request was handed
	// over during the call.
	write, sentAny, writeSent bool
	// partial builds the partial result of a sliced order with its wire bodies.
	partial func(*tradesmart.SlicedOrderResult) (*object, error)
}

// errorObject is the error object of a reply (live-driver.md, "Reply"). Its type is the contract name of the
// SDK's error, ValueError for a refused argument; anything else is OrderStatusUnknownError for a
// state-changing call (its outcome is ambiguous) and NetworkError for a read. An error that says nothing was
// sent, after a state-changing request was handed over, is not believed: the outcome is unknown.
func errorObject(err error, c errContext, m *masker) *object {
	named, isNamed := contractType(err)
	var typ, message string
	var unrep *unreplyable
	var pan *panicked
	switch {
	case errors.As(err, &unrep), errors.As(err, &pan):
		typ, message = otherType(c.write), err.Error()
		isNamed = false
	case isNamed:
		typ, message = named, err.Error()
	case isValueError(err):
		typ, message = "ValueError", err.Error()
	default:
		typ, message = otherType(c.write), fmt.Sprintf("%T: %s", err, err.Error())
	}
	if c.write && c.writeSent && slices.Contains(preSend, typ) {
		message = typ + " after the request was handed over, so the outcome is unknown: " + message
		typ = unknownType
	}
	message = m.mask(message)
	if message == "" {
		message = typ
	}

	var raw any
	var emsg any
	var status any
	if typ == named && isNamed {
		var api *tradesmart.APIError
		var unknown *tradesmart.OrderStatusUnknownError
		var parse *tradesmart.ResponseParseError
		switch {
		case errors.As(err, &api):
			if api.Raw != nil {
				if value, rawErr := rawValue(api.Raw, 0); rawErr == nil {
					raw = scrub(value)
				}
			}
			if api.Emsg != "" {
				emsg = m.mask(api.Emsg)
			}
			if api.HTTPStatus != nil {
				status = int64(*api.HTTPStatus)
			}
		case errors.As(err, &unknown):
			raw = bodyValue(unknown.Body, m)
			if unknown.HTTPStatus != nil {
				status = int64(*unknown.HTTPStatus)
			}
		case errors.As(err, &parse):
			raw = bodyValue(parse.Body, m)
		}
	}
	var stat any
	if o, ok := raw.(*object); ok {
		if word, ok := o.values["stat"].(string); ok {
			stat = word
		}
	}
	res := newObject().set("type", typ).set("message", message).set("stat", stat).set("emsg", emsg).
		set("http_status", status).set("raw", raw).set("sliced_result", nil).set("fields", fieldsOf(err, typ))
	if typ == "RateLimitError" {
		// false only when the SDK's own limiter refused before anything went out (no status).
		res.set("sent", status != nil)
	}
	var unknown *tradesmart.OrderStatusUnknownError
	if c.method == "place_sliced_order" && typ == unknownType && errors.As(err, &unknown) &&
		unknown.SlicedResult != nil && c.partial != nil {
		partial, partialErr := c.partial(unknown.SlicedResult)
		if partialErr != nil {
			res.set("message", "the partial sliced result could not be backed by its wire bodies: "+m.mask(message))
		} else {
			res.set("sliced_result", partial)
		}
	}
	return res
}

func otherType(write bool) string {
	if write {
		return unknownType
	}
	return networkType
}

// bodyValue is a kept body as the reply's raw: the JSON value it parses to (scrubbed), else the text itself
// (masked); nil when empty.
func bodyValue(body string, m *masker) any {
	if body == "" {
		return nil
	}
	if value, err := parseJSON([]byte(body)); err == nil {
		return scrub(value)
	}
	return m.mask(body)
}

// fieldsOf is the sorted wire keys a RequestValidationError names (the top-level key of each location).
func fieldsOf(err error, typ string) []any {
	var validation *tradesmart.RequestValidationError
	if typ != "RequestValidationError" || !errors.As(err, &validation) {
		return []any{}
	}
	var keys []string
	for _, field := range validation.Errors {
		if len(field.Loc) > 0 && !slices.Contains(keys, field.Loc[0]) {
			keys = append(keys, field.Loc[0])
		}
	}
	sort.Strings(keys)
	res := make([]any, len(keys))
	for i, key := range keys {
		res[i] = key
	}
	return res
}

// fallbackReply is the reply when even an error reply cannot be built: never a success.
func fallbackReply(id string, write bool) string {
	return `{"id":` + id + `,"error":{"type":"` + otherType(write) + `","message":"the driver could not write its reply",` +
		`"stat":null,"emsg":null,"http_status":null,"raw":null,"sliced_result":null,"fields":[]}}`
}

// ---- masking ----

// secretKeyNames are the key names whose values are masked in text (key=value, "key": "value"; a JSON pair
// inside a quoted log value, its quotes escaped, too).
const secretKeyNames = `susertoken|access_token|accesstoken|refresh_token|secret_key|app_key|api_secret|checksum|` +
	`jkey|password|authorization|auth_code`

var (
	bearerRE    = regexp.MustCompile(`(?i)bearer\s+[^\s"\\]+`)
	jsonPairRE  = regexp.MustCompile(`(?i)(\\?"(?:` + secretKeyNames + `)\\?"\s*:\s*\\?")[^"\\]*`)
	textPairRE  = regexp.MustCompile(`(?i)\b(` + secretKeyNames + `)=[^&\s"\\]*`)
	secretEnvRE = regexp.MustCompile(`(?i)TOKEN|SECRET|KEY|PASSWORD|CHECKSUM|AUTH|CODE|ACCOUNT|CLIENT_ID`)
)

// minSecret is the shortest known secret masked: a shorter value could match ordinary text.
const minSecret = 4

// masker masks the secrets in a text: bearer tokens and secret key=value / JSON pairs, and every known secret
// value (letter case ignored). Safe for concurrent use.
type masker struct {
	mu      sync.RWMutex
	values  []string
	pattern *regexp.Regexp
}

func newMasker(secrets ...string) *masker {
	m := &masker{}
	for _, s := range secrets {
		m.add(s)
	}
	return m
}

func (m *masker) add(secret string) {
	value := strings.TrimSpace(secret)
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(value) < minSecret || slices.Contains(m.values, value) {
		return
	}
	m.values = append(m.values, value)
	sorted := slices.Clone(m.values)
	slices.SortFunc(sorted, func(a, b string) int { return len(b) - len(a) }) // longest first
	quoted := make([]string, len(sorted))
	for i, v := range sorted {
		quoted[i] = regexp.QuoteMeta(v)
	}
	m.pattern = regexp.MustCompile(`(?i)` + strings.Join(quoted, "|"))
}

func (m *masker) mask(text string) string {
	if text == "" {
		return ""
	}
	res := bearerRE.ReplaceAllString(text, "Bearer "+maskText)
	res = jsonPairRE.ReplaceAllString(res, "${1}"+maskText)
	res = textPairRE.ReplaceAllString(res, "${1}="+maskText)
	m.mu.RLock()
	pattern := m.pattern
	m.mu.RUnlock()
	if pattern != nil {
		res = pattern.ReplaceAllLiteralString(res, maskText)
	}
	return res
}

// MaskingWriter masks each write before it reaches the writer it wraps: the driver's stderr. A slog handler
// writes one whole record per Write, so a secret is never split across two writes. Safe for concurrent use.
type MaskingWriter struct {
	mu     sync.Mutex
	w      io.Writer
	masker *masker
}

// NewMaskingWriter returns a MaskingWriter on w that also masks the given secret values (each at least four
// characters after trimming; shorter ones are ignored).
func NewMaskingWriter(w io.Writer, secrets ...string) *MaskingWriter {
	return &MaskingWriter{w: w, masker: newMasker(secrets...)}
}

// Add adds a secret value to mask from now on.
func (w *MaskingWriter) Add(secret string) { w.masker.add(secret) }

// Write writes p masked; it reports len(p) written unless the writer failed.
func (w *MaskingWriter) Write(p []byte) (int, error) {
	text := w.masker.mask(string(p))
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := io.WriteString(w.w, text); err != nil {
		return 0, err
	}
	return len(p), nil
}

// EnvSecrets returns the values of the variables whose names say token, secret, key, password, checksum, auth,
// code, account or client id: the values to mask in every log line.
func EnvSecrets(env map[string]string) []string {
	var res []string
	for name, value := range env {
		if secretEnvRE.MatchString(name) {
			res = append(res, value)
		}
	}
	return res
}

// idText is a request id as its reply writes it.
func idText(id int64) string { return strconv.FormatInt(id, 10) }
