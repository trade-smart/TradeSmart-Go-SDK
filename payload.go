package tradesmart

import (
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/shopspring/decimal"
)

// Field is one key and value of a Payload.
type Field struct {
	// Key is the wire key.
	Key string
	// Value is the value: a string, a decimal.Decimal (sent with its scale: "101.10" stays "101.10"), a
	// Price, an integer, a bool (sent as "Yes" or "No"), one of the SDK's enums, a nested Payload or
	// map[string]any, or a []any of such values. A float, a nil or any other type is refused before
	// anything is sent.
	Value any
}

// Payload is a request body whose keys are sent in the given order, at every depth (a nested Payload keeps
// its order too). A map[string]any is also accepted where a Payload is, and is sent with its keys sorted,
// since a Go map has no order. A key may appear only once.
type Payload []Field

// maxWireDepth is the deepest nesting of objects and lists a request value may have (a cyclic map would
// otherwise never end).
const maxWireDepth = 100

// orderedKind says what an orderedValue holds.
type orderedKind uint8

const (
	orderedString orderedKind = iota
	orderedObject
	orderedList
)

// orderedValue is a request value converted to its wire form: a string, an object with its keys in wire
// order, or a list. Only toOrdered builds one; encodeJData writes it.
type orderedValue struct {
	kind orderedKind
	// text is the string of an orderedString.
	text string
	// keys are the keys of an orderedObject, in order; items holds their values (same index), or the
	// items of an orderedList.
	keys  []string
	items []orderedValue
}

// toOrdered converts a request value to its wire form (contract sections 2.5 and 7.3): a Payload keeps its
// key order and a map[string]any is sorted by key; strings are kept, decimals and Prices become plain
// decimal text, integers their digits, bools "Yes"/"No". A float, a nil, a duplicate key, an invalid Price,
// nesting deeper than maxWireDepth or any other type is a *RequestValidationError naming the key path
// ("params.x", "legs[0].prc"), never the value.
func toOrdered(v any) (orderedValue, error) {
	return convertWire(v, nil, "", 0)
}

// convertWire converts v found at path (wire keys and list indexes; display is the same path as text);
// depth counts the objects and lists around v.
func convertWire(v any, path []string, display string, depth int) (orderedValue, error) {
	switch v := v.(type) {
	case nil:
		return orderedValue{}, wireValueError(path, display, "type_error", "a nil value cannot be sent")
	case string:
		return orderedValue{text: v}, nil
	case bool:
		return orderedValue{text: yesNo(v)}, nil
	case decimal.Decimal:
		return priceValue(PriceOf(v), path, display)
	case Price:
		return priceValue(v, path, display)
	case Payload:
		return convertFields(v, path, display, depth)
	case []Field:
		return convertFields(v, path, display, depth)
	case map[string]any:
		fields := make([]Field, 0, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			fields = append(fields, Field{Key: key, Value: v[key]})
		}
		return convertFields(fields, path, display, depth)
	case []any:
		return convertList(v, path, display, depth)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String: // the SDK's enums and other named string types
		return orderedValue{text: rv.String()}, nil
	case reflect.Bool:
		return orderedValue{text: yesNo(rv.Bool())}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return orderedValue{text: strconv.FormatInt(rv.Int(), 10)}, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return orderedValue{text: strconv.FormatUint(rv.Uint(), 10)}, nil
	case reflect.Float32, reflect.Float64:
		return orderedValue{}, wireValueError(path, display, "type_error",
			"a float cannot be sent: use a decimal.Decimal, a Price or decimal text")
	default:
		return orderedValue{}, wireValueError(path, display, "type_error",
			"unsupported value type: use a string, decimal.Decimal, Price, integer, bool, Payload, map[string]any or []any")
	}
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

// priceValue is the wire text of a price found at path.
func priceValue(p Price, path []string, display string) (orderedValue, error) {
	text, problemType, problem := p.wireText()
	if problemType != "" {
		return orderedValue{}, wireValueError(path, display, problemType, problem)
	}
	return orderedValue{text: text}, nil
}

func convertFields(fields []Field, path []string, display string, depth int) (orderedValue, error) {
	if depth > maxWireDepth {
		return orderedValue{}, wireValueError(path, display, "value_error", "nested too deeply (or cyclic)")
	}
	object := orderedValue{kind: orderedObject, keys: make([]string, 0, len(fields)), items: make([]orderedValue, 0, len(fields))}
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		keyPath := append(slices.Clip(path), f.Key)
		keyDisplay := f.Key
		if display != "" {
			keyDisplay = display + "." + f.Key
		}
		if _, dup := seen[f.Key]; dup {
			return orderedValue{}, wireValueError(keyPath, keyDisplay, "value_error", "the key appears more than once")
		}
		seen[f.Key] = struct{}{}
		item, err := convertWire(f.Value, keyPath, keyDisplay, depth+1)
		if err != nil {
			return orderedValue{}, err
		}
		object.keys = append(object.keys, f.Key)
		object.items = append(object.items, item)
	}
	return object, nil
}

func convertList(items []any, path []string, display string, depth int) (orderedValue, error) {
	if depth > maxWireDepth {
		return orderedValue{}, wireValueError(path, display, "value_error", "nested too deeply (or cyclic)")
	}
	list := orderedValue{kind: orderedList, items: make([]orderedValue, 0, len(items))}
	for i, v := range items {
		index := strconv.Itoa(i)
		item, err := convertWire(v, append(slices.Clip(path), index), display+"["+index+"]", depth+1)
		if err != nil {
			return orderedValue{}, err
		}
		list.items = append(list.items, item)
	}
	return list, nil
}

// wireValueError is the *RequestValidationError of a refused request value: the message names the path
// as text, Loc holds its parts (wire keys and list indexes). At the top level (no path) the message is the
// reason itself.
func wireValueError(path []string, display, typ, msg string) *RequestValidationError {
	err := validationError(display, typ, msg)
	if len(path) > 0 {
		err.Errors[0].Loc = slices.Clone(path)
	}
	return err
}
