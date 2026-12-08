//go:build livedriver

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// The value encoding of the protocol (the conformance vectors' encoding): the JSON the driver reads and
// writes, the strict conversion of a request's arguments to the SDK's own types before any call, and the
// results it writes. Account-id keys are removed from every value written, at any depth.

// maxDepth is the deepest nesting read or written.
const maxDepth = 200

// object is a JSON object with its keys in order.
type object struct {
	keys   []string
	values map[string]any
}

func newObject() *object { return &object{values: map[string]any{}} }

func (o *object) set(key string, value any) *object {
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
	return o
}

func (o *object) get(key string) (any, bool) {
	value, ok := o.values[key]
	return value, ok
}

// ---- reading JSON ----

// parseJSON reads exactly one JSON value: an object is an *object, an array a []any, a number its exact
// text (json.Number), then strings, booleans and nil.
func parseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := parseValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return value, nil
}

func parseValue(dec *json.Decoder, depth int) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil
	}
	if depth >= maxDepth {
		return nil, errors.New("JSON nested too deeply")
	}
	switch delim {
	case '{':
		o := newObject()
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, errors.New("an object key that is not a string")
			}
			value, err := parseValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			o.set(key, value)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return o, nil
	case '[':
		items := []any{}
		for dec.More() {
			value, err := parseValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return items, nil
	}
	return nil, errors.New("unexpected JSON delimiter")
}

// ---- writing JSON ----

var jsonNumberRE = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)

// writeJSON returns value as compact JSON, ASCII only (every other character a \u escape), so a line means
// the same in any encoding. It takes nil, bool, string, json.Number, int, int64, *object and []any.
func writeJSON(value any) (string, error) {
	var b strings.Builder
	if err := writeValue(&b, value, 0); err != nil {
		return "", err
	}
	return b.String(), nil
}

func writeValue(b *strings.Builder, value any, depth int) error {
	if depth > maxDepth {
		return errors.New("a value nested too deeply to write")
	}
	switch v := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(v))
	case string:
		writeString(b, v)
	case json.Number:
		if !jsonNumberRE.MatchString(string(v)) {
			return errors.New("a JSON number whose text is not a number")
		}
		b.WriteString(string(v))
	case int:
		b.WriteString(strconv.Itoa(v))
	case int64:
		b.WriteString(strconv.FormatInt(v, 10))
	case *object:
		b.WriteByte('{')
		for i, key := range v.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, key)
			b.WriteByte(':')
			if err := writeValue(b, v.values[key], depth+1); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeValue(b, item, depth+1); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	default:
		return fmt.Errorf("no JSON form for a %T", value)
	}
	return nil
}

func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r >= 0x20 && r <= 0x7e:
			b.WriteRune(r)
		case r > 0xffff:
			r -= 0x10000
			fmt.Fprintf(b, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
		default: // control characters, non-ASCII, and an invalid byte (decoded as U+FFFD)
			fmt.Fprintf(b, `\u%04x`, r)
		}
	}
	b.WriteByte('"')
}

// ---- scrubbing ----

// accountKeys hold an account id; they are removed at any depth (letter case ignored).
var accountKeys = []string{"client_id", "user_id", "account_id", "uid", "actid"}

// secretKeys hold a secret; their values become "***" at any depth (letter case ignored).
var secretKeys = []string{
	"susertoken", "access_token", "accesstoken", "refresh_token", "secret_key", "app_key", "api_secret",
	"checksum", "jkey", "password", "authorization", "code",
}

// scrub returns value with the account-id keys removed and the secret keys' values masked, at any depth.
func scrub(value any) any {
	switch v := value.(type) {
	case *object:
		res := newObject()
		for _, key := range v.keys {
			lower := strings.ToLower(key)
			switch {
			case slices.Contains(accountKeys, lower):
			case slices.Contains(secretKeys, lower):
				res.set(key, maskText)
			default:
				res.set(key, scrub(v.values[key]))
			}
		}
		return res
	case []any:
		res := make([]any, len(v))
		for i, item := range v {
			res[i] = scrub(item)
		}
		return res
	}
	return value
}

// wireBody is a response body as the protocol's raw: parsed (numbers exact), account ids removed, secrets
// masked. A body that is not JSON is an error (the reply cannot carry it).
func wireBody(body []byte) (any, error) {
	parsed, err := parseJSON(body)
	if err != nil {
		return nil, errors.New("the response body is not JSON")
	}
	return scrub(parsed), nil
}

// ---- results ----

// ist is India Standard Time, the offset of every instant written.
var ist = time.FixedZone("IST", 5*3600+30*60)

// encodeResult returns an SDK result in the protocol's encoding, scrubbed: a model is an object of its
// contract field names, decimals are strings, instants ISO 8601 at the IST offset, raw and extra kept.
func encodeResult(value any) (any, error) {
	encoded, err := encodeValue(reflect.ValueOf(value), 0)
	if err != nil {
		return nil, err
	}
	return scrub(encoded), nil
}

var (
	decimalType = reflect.TypeFor[decimal.Decimal]()
	timeType    = reflect.TypeFor[time.Time]()
	rawType     = reflect.TypeFor[*tradesmart.RawObject]()
)

func encodeValue(v reflect.Value, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("a result nested too deeply to encode")
	}
	if !v.IsValid() {
		return nil, nil
	}
	switch v.Type() {
	case rawType:
		if v.IsNil() {
			return nil, nil
		}
		return rawValue(v.Interface().(*tradesmart.RawObject), depth)
	case decimalType:
		return decimalText(v.Interface().(decimal.Decimal)), nil
	case timeType:
		return v.Interface().(time.Time).In(ist).Format("2006-01-02T15:04:05.999999999-07:00"), nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil, nil
		}
		return encodeValue(v.Elem(), depth)
	case reflect.String:
		return v.String(), nil
	case reflect.Bool:
		return v.Bool(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), nil
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, nil
		}
		return json.Number(strconv.FormatFloat(f, 'g', -1, 64)), nil
	case reflect.Slice, reflect.Array:
		items := make([]any, v.Len())
		for i := range items {
			item, err := encodeValue(v.Index(i), depth+1)
			if err != nil {
				return nil, err
			}
			items[i] = item
		}
		return items, nil
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return nil, fmt.Errorf("no protocol encoding for a %s", v.Type())
		}
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
		res := newObject()
		for _, key := range keys {
			item, err := encodeValue(v.MapIndex(key), depth+1)
			if err != nil {
				return nil, err
			}
			res.set(key.String(), item)
		}
		return res, nil
	case reflect.Struct:
		res := newObject()
		t := v.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			if !field.IsExported() {
				continue
			}
			if field.Type.Implements(reflect.TypeFor[error]()) {
				return nil, fmt.Errorf("no protocol encoding for the error field %s", field.Name)
			}
			item, err := encodeValue(v.Field(i), depth+1)
			if err != nil {
				return nil, err
			}
			res.set(contractName(field.Name), item)
		}
		return res, nil
	}
	return nil, fmt.Errorf("no protocol encoding for a %s", v.Type())
}

// rawValue is a *RawObject as an object (keys in wire order, numbers exact).
func rawValue(o *tradesmart.RawObject, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("a raw value nested too deeply to encode")
	}
	res := newObject()
	for _, key := range o.Keys() {
		item, _ := o.Get(key)
		value, err := rawItem(item, depth+1)
		if err != nil {
			return nil, err
		}
		res.set(key, value)
	}
	return res, nil
}

func rawItem(item any, depth int) (any, error) {
	switch v := item.(type) {
	case *tradesmart.RawObject:
		if v == nil {
			return nil, nil
		}
		return rawValue(v, depth)
	case []any:
		res := make([]any, len(v))
		for i, x := range v {
			value, err := rawItem(x, depth+1)
			if err != nil {
				return nil, err
			}
			res[i] = value
		}
		return res, nil
	case nil, string, bool, json.Number:
		return v, nil
	}
	return nil, fmt.Errorf("no protocol encoding for a raw %T", item)
}

// decimalText is d as plain text with its own scale ("101.10" stays "101.10").
func decimalText(d decimal.Decimal) string {
	if exp := d.Exponent(); exp < 0 {
		return d.StringFixed(-exp)
	}
	return d.String()
}

// initialismTokens are the Go initialisms of field names (the model generator's), longest first.
var initialismTokens = []string{"HTML", "HTTP", "JSON", "API", "IDs", "IST", "LTP", "UID", "URL", "UTC", "ID", "IP",
	"IV", "OI", "UI"}

// nameExceptions are the field names whose contract name the plain rule does not give.
var nameExceptions = map[string]string{"C": "C", "CstFrm": "cstFrm", "High52w": "high_52w", "Low52w": "low_52w"}

// contractName is the contract (snake_case) name of a model field: OrderID is order_id, MNum m_num.
func contractName(name string) string {
	if known, ok := nameExceptions[name]; ok {
		return known
	}
	upper := func(i int) bool { return i < len(name) && name[i] >= 'A' && name[i] <= 'Z' }
	var parts []string
	for i := 0; i < len(name); {
		matched := false
		for _, token := range initialismTokens {
			next := i + len(token)
			if strings.HasPrefix(name[i:], token) && (next == len(name) || upper(next) ||
				(name[next] >= '0' && name[next] <= '9')) {
				parts = append(parts, strings.ToLower(token))
				i, matched = next, true
				break
			}
		}
		if matched {
			continue
		}
		j := i + 1
		for j < len(name) && !upper(j) {
			j++
		}
		parts = append(parts, strings.ToLower(name[i:j]))
		i = j
	}
	return strings.Join(parts, "_")
}

// ---- arguments ----

// argError is an argument the driver cannot convert: a ValueError, and nothing is called.
type argError struct{ message string }

func (e *argError) Error() string { return e.message }

var (
	integerRE = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)$`)
	dateRE    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	offsetRE  = regexp.MustCompile(`(?:Z|z|[+-][0-9]{2}:[0-9]{2})$`)
)

// args are the arguments of one request, converted strictly before the SDK call: a value of the wrong JSON
// type, a price that is a JSON fraction (never a binary float) and an argument the method does not take are
// refused. The first problem is kept (err); finish reports it, or the arguments that were never taken. A
// null argument is an absent one.
type args struct {
	values *object
	used   map[string]bool
	err    error
}

func newArgs(values *object) *args {
	if values == nil {
		values = newObject()
	}
	return &args{values: values, used: map[string]bool{}}
}

func (a *args) fail(format string, v ...any) {
	if a.err == nil {
		a.err = &argError{message: fmt.Sprintf(format, v...)}
	}
}

func (a *args) take(name string) any {
	a.used[name] = true
	value, _ := a.values.get(name)
	return value
}

// finish returns the first conversion problem, else an error naming every argument not taken.
func (a *args) finish() error {
	if a.err != nil {
		return a.err
	}
	var unknown []string
	for _, key := range a.values.keys {
		if a.values.values[key] != nil && !a.used[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return &argError{message: "arguments this method does not take: " + strings.Join(unknown, ", ")}
	}
	return nil
}

func (a *args) text(name string) string {
	switch v := a.take(name).(type) {
	case nil:
		return ""
	case string:
		return v
	}
	a.fail("%s must be a string", name)
	return ""
}

func (a *args) required(name string) string {
	if v, ok := a.take(name).(string); ok && v != "" {
		return v
	}
	a.fail("%s must be a non-empty string", name)
	return ""
}

func (a *args) optionalText(name string) *string {
	switch v := a.take(name).(type) {
	case nil:
		return nil
	case string:
		return &v
	}
	a.fail("%s must be a string", name)
	return nil
}

func wholeOf(name string, value any) (int64, error) {
	number, ok := value.(json.Number)
	if ok && integerRE.MatchString(string(number)) {
		if n, err := strconv.ParseInt(string(number), 10, 64); err == nil {
			return n, nil
		}
	}
	return 0, &argError{message: name + " must be a whole number"}
}

func (a *args) whole(name string) int64 {
	value := a.take(name)
	if value == nil {
		return 0
	}
	n, err := wholeOf(name, value)
	if err != nil {
		a.fail("%s", err.Error())
	}
	return n
}

func (a *args) optionalWhole(name string) *int64 {
	if a.take(name) == nil {
		return nil
	}
	n := a.whole(name)
	return &n
}

func (a *args) count(name string, required bool) int {
	value := a.take(name)
	if value == nil {
		if required {
			a.fail("%s is required", name)
		}
		return 0
	}
	n, err := wholeOf(name, value)
	if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
		a.fail("%s must be a whole number", name)
		return 0
	}
	return int(n)
}

func (a *args) flag(name string) bool {
	switch v := a.take(name).(type) {
	case nil:
		return false
	case bool:
		return v
	}
	a.fail("%s must be true or false", name)
	return false
}

func (a *args) requiredFlag(name string) bool {
	if v, ok := a.take(name).(bool); ok {
		return v
	}
	a.fail("%s must be true or false", name)
	return false
}

// price is a price: decimal text, or a whole JSON number (a fraction must be text).
func (a *args) price(name string) tradesmart.Price {
	switch v := a.take(name).(type) {
	case nil:
		return tradesmart.Price{}
	case string:
		text := strings.TrimSpace(v)
		if _, err := decimal.NewFromString(text); err != nil {
			a.fail("%s is not a decimal number", name)
			return tradesmart.Price{}
		}
		return tradesmart.PriceText(text) // the text that was checked
	case json.Number:
		if integerRE.MatchString(string(v)) {
			return tradesmart.PriceText(string(v))
		}
	}
	a.fail("%s must be a decimal string", name)
	return tradesmart.Price{}
}

func (a *args) requiredPrice(name string) tradesmart.Price {
	if a.take(name) == nil {
		a.fail("%s is required", name)
		return tradesmart.Price{}
	}
	return a.price(name)
}

// timeInput is a date (YYYY-MM-DD), an ISO 8601 instant with its offset, or epoch seconds.
func (a *args) timeInput(name string, required bool) tradesmart.TimeInput {
	switch v := a.take(name).(type) {
	case nil:
		if required {
			a.fail("%s is required", name)
		}
		return tradesmart.TimeInput{}
	case string:
		if dateRE.MatchString(v) {
			if t, err := time.Parse(time.DateOnly, v); err == nil {
				return tradesmart.Date(t.Year(), t.Month(), t.Day())
			}
		} else if offsetRE.MatchString(v) {
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				return tradesmart.At(t)
			}
			if t, err := time.Parse("2006-01-02T15:04Z07:00", v); err == nil {
				return tradesmart.At(t)
			}
		}
		a.fail("%s is not a date or an ISO 8601 instant with an offset", name)
		return tradesmart.TimeInput{}
	default:
		n, err := wholeOf(name, v)
		if err != nil {
			a.fail("%s must be a date, an instant or epoch seconds", name)
		}
		return tradesmart.Epoch(n)
	}
}

// leg is an OCO leg: {"trigger_value", "price", "order_type", "trigger_price"}, prices as strings.
func (a *args) leg(name string) tradesmart.OcoLeg {
	value := a.take(name)
	if value == nil {
		return tradesmart.OcoLeg{}
	}
	fields, ok := value.(*object)
	if !ok {
		a.fail("%s must be an object (an OCO leg)", name)
		return tradesmart.OcoLeg{}
	}
	l := newArgs(fields)
	leg := tradesmart.OcoLeg{
		TriggerValue: l.price("trigger_value"),
		Price:        l.price("price"),
		OrderType:    tradesmart.ParseOrderType(l.text("order_type")),
		TriggerPrice: l.price("trigger_price"),
	}
	if err := l.finish(); err != nil {
		a.fail("%s: %s", name, err.Error())
	}
	return leg
}

func (a *args) exchange(name string) tradesmart.Exchange {
	return tradesmart.ParseExchange(a.text(name))
}

func (a *args) requiredExchange(name string) tradesmart.Exchange {
	return tradesmart.ParseExchange(a.required(name))
}

func (a *args) product(name string) tradesmart.Product { return tradesmart.ParseProduct(a.text(name)) }

func (a *args) orderType(name string) tradesmart.OrderType {
	return tradesmart.ParseOrderType(a.text(name))
}

func (a *args) side(name string) tradesmart.TransactionType {
	return tradesmart.ParseTransactionType(a.text(name))
}

func (a *args) validity(name string) tradesmart.Validity {
	return tradesmart.ParseValidity(a.text(name))
}

func (a *args) gttValidity(name string) tradesmart.GttValidity {
	return tradesmart.ParseGttValidity(a.text(name))
}

func (a *args) alertType(name string) tradesmart.GttAlertType {
	return tradesmart.ParseGttAlertType(a.text(name))
}

// payload is the request payload: an object with JSON numbers as exact SDK values, nested objects and lists
// kept (keys in order).
func (a *args) payload(name string) any {
	value, ok := a.take(name).(*object)
	if !ok {
		a.fail("%s must be an object", name)
		return nil
	}
	return payloadValue(value)
}

func payloadValue(value any) any {
	switch v := value.(type) {
	case *object:
		res := make(tradesmart.Payload, 0, len(v.keys))
		for _, key := range v.keys {
			res = append(res, tradesmart.Field{Key: key, Value: payloadValue(v.values[key])})
		}
		return res
	case []any:
		res := make([]any, len(v))
		for i, item := range v {
			res[i] = payloadValue(item)
		}
		return res
	case json.Number:
		if n, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return n
		}
		if d, err := decimal.NewFromString(string(v)); err == nil {
			return d
		}
	}
	return value
}

// interval is the candle interval: text, or a whole JSON number.
func (a *args) interval(name string) string {
	switch v := a.take(name).(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		n, err := wholeOf(name, v)
		if err != nil {
			a.fail("%s must be text or a whole number", name)
		}
		return strconv.FormatInt(n, 10)
	}
}

// expectList is the request's expect argument: "object" (the default) or "list".
func (a *args) expectList() bool {
	switch a.take("expect") {
	case nil, "object":
		return false
	case "list":
		return true
	}
	a.fail(`expect must be "object" or "list"`)
	return false
}
