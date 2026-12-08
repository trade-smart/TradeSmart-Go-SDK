package tradesmart

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// The model engine of contract sections 7.1 and 7.2, used by the generated parsers (models_gen.go,
// stream_messages_gen.go): field types, required fields, leniency, protected keys, nested models and
// lists, the redacted Raw and the Extra keys.

// parseContext carries the per-client (or per-stream) state and hooks of one parse: the endpoint named in
// failures and reports, the registry of unknown IST timestamp shapes already reported, and the report
// hooks (nil hooks report nothing).
type parseContext struct {
	endpoint        string
	shapes          *unknownShapes
	onUnknownShape  func(shape string)
	onLenientFields func(subject string, keys []string)
}

// newParseContext returns a context with its own shape registry and no hooks.
func newParseContext() *parseContext {
	return &parseContext{shapes: &unknownShapes{}}
}

// subject is the name used in failures and reports: the endpoint, or else the model.
func (pc *parseContext) subject(model string) string {
	if pc.endpoint != "" {
		return pc.endpoint
	}
	return model
}

// reportShape reports an unknown IST timestamp shape the first time this context sees it.
func (pc *parseContext) reportShape(shape string) {
	if pc.shapes == nil {
		pc.shapes = &unknownShapes{}
	}
	if pc.shapes.firstReport(shape) && pc.onUnknownShape != nil {
		pc.onUnknownShape(shape)
	}
}

// modelParseError is a record that failed (contract section 7.2): its sorted failing wire keys or dotted
// paths (empty when the value is not a JSON object) and whether a protected key failed. It never holds a
// value.
type modelParseError struct {
	model     string
	subject   string
	fields    []string
	protected bool
}

func (e *modelParseError) Error() string {
	if len(e.fields) == 0 {
		return "could not parse " + e.subject + " (expected a JSON object)"
	}
	return "could not parse " + e.subject + ": invalid or missing field(s) " + strings.Join(e.fields, ", ")
}

// listFailure is a list field whose item failed: the failing paths below the list.
type listFailure struct {
	paths []string
}

func (e *listFailure) Error() string { return "invalid list item " + strings.Join(e.paths, ", ") }

// errTreeValue is a value of a type that parseJSON never produces; it stops the parse instead of being
// dropped or written as null.
type errTreeValue struct {
	typeName string
}

func (e errTreeValue) Error() string {
	return "unexpected value type " + e.typeName + " in a JSON tree"
}

// fieldFlags are the models.json flags of one field.
type fieldFlags uint8

const (
	// fieldRequired: a missing key fails the record.
	fieldRequired fieldFlags = 1 << iota
	// fieldLenient: in a top-level record a failing value becomes nil and is reported.
	fieldLenient
	// fieldProtected: a failing value fails the record, lenient or not.
	fieldProtected
	// fieldNotNull: the field has no nil value (a str field with a default).
	fieldNotNull
)

// recordReader reads the fields of one wire object and collects the failures.
type recordReader struct {
	model     string
	pc        *parseContext
	obj       *RawObject
	nested    bool
	named     map[string]struct{}
	failed    []string
	nulled    []string
	protected bool
}

// newRecordReader starts reading wire as model; a value that is not a JSON object fails at once.
func newRecordReader(model string, wire any, pc *parseContext, nested bool) (*recordReader, error) {
	if pc == nil {
		pc = newParseContext()
	}
	obj, ok := wire.(*RawObject)
	if !ok || obj == nil {
		return nil, &modelParseError{model: model, subject: pc.subject(model)}
	}
	return &recordReader{model: model, pc: pc, obj: obj, nested: nested, named: map[string]struct{}{}}, nil
}

// lookup returns the value of key and whether it is present; the key counts as named (not Extra).
func (r *recordReader) lookup(key string) (any, bool) {
	r.named[key] = struct{}{}
	return r.obj.Get(key)
}

// key returns the first of wire and its aliases that is present (wire when none is); all count as named.
func (r *recordReader) key(wire string, aliases ...string) string {
	r.named[wire] = struct{}{}
	for _, a := range aliases {
		r.named[a] = struct{}{}
	}
	if _, ok := r.obj.Get(wire); ok {
		return wire
	}
	for _, a := range aliases {
		if _, ok := r.obj.Get(a); ok {
			return a
		}
	}
	return wire
}

// missing records an absent key (a failure only when the field is required).
func (r *recordReader) missing(key string, f fieldFlags) {
	if f&fieldRequired != 0 {
		r.failed = append(r.failed, key)
	}
}

// fail records a failing value: a protected key fails the record, a lenient nullable field of a
// top-level record becomes nil, any other field fails the record.
func (r *recordReader) fail(key string, f fieldFlags, paths []string) {
	switch {
	case f&fieldProtected != 0:
		r.protected = true
		r.failed = append(r.failed, paths...)
	case f&fieldLenient != 0 && f&fieldNotNull == 0 && !r.nested:
		r.nulled = append(r.nulled, key)
	default:
		r.failed = append(r.failed, paths...)
	}
}

// finish returns the record's Raw and Extra, or its failure. Lenient fields are reported once per record.
func (r *recordReader) finish() (raw, extra *RawObject, err error) {
	raw, err = redactedRaw(r.obj)
	if err != nil {
		return nil, nil, err
	}
	if len(r.failed) > 0 {
		slices.Sort(r.failed)
		return nil, nil, &modelParseError{
			model: r.model, subject: r.pc.subject(r.model), fields: slices.Compact(r.failed), protected: r.protected,
		}
	}
	if len(r.nulled) > 0 && r.pc.onLenientFields != nil {
		slices.Sort(r.nulled)
		r.pc.onLenientFields(r.pc.subject(r.model), slices.Compact(r.nulled))
	}
	return raw, extraOf(r.obj, r.named), nil
}

// subPaths returns the dotted paths below prefix that a nested failure names, or prefix itself.
func subPaths(prefix string, err error) []string {
	var inner []string
	var pe *modelParseError
	var lf *listFailure
	switch {
	case errors.As(err, &pe):
		inner = pe.fields
	case errors.As(err, &lf):
		inner = lf.paths
	}
	if len(inner) == 0 {
		return []string{prefix}
	}
	out := make([]string, len(inner))
	for i, p := range inner {
		out[i] = prefix + "." + p
	}
	return out
}

// readField reads one scalar field with its converter.
func readField[T any](r *recordReader, key string, f fieldFlags, conv func(any) (*T, error)) *T {
	v, ok := r.lookup(key)
	if !ok {
		r.missing(key, f)
		return nil
	}
	out, err := conv(v)
	if err != nil {
		r.fail(key, f, []string{key})
		return nil
	}
	return out
}

func (r *recordReader) str(key string, f fieldFlags) *string { return readField(r, key, f, fieldStr) }

func (r *recordReader) price(key string, f fieldFlags) *decimal.Decimal {
	return readField(r, key, f, fieldPrice)
}

func (r *recordReader) streamPrice(key string, f fieldFlags) *decimal.Decimal {
	return readField(r, key, f, fieldStreamPrice)
}

func (r *recordReader) volume(key string, f fieldFlags) *decimal.Decimal {
	return readField(r, key, f, fieldVolume)
}

func (r *recordReader) quantity(key string, f fieldFlags) *int64 {
	return readField(r, key, f, fieldQuantity)
}

func (r *recordReader) epochTime(key string, f fieldFlags) *time.Time {
	return readField(r, key, f, fieldEpochTime)
}

func (r *recordReader) istDateTime(key string, f fieldFlags) *time.Time {
	return readField(r, key, f, func(v any) (*time.Time, error) { return fieldISTDateTime(v, r.pc.reportShape) })
}

// text reads a non-nullable str field: absent → def; null or a failing value fails the record.
func (r *recordReader) text(key string, f fieldFlags, def string) string {
	v, ok := r.lookup(key)
	if !ok {
		r.missing(key, f)
		return def
	}
	s, err := fieldStr(v)
	if err != nil || s == nil {
		r.fail(key, f|fieldNotNull, []string{key})
		return def
	}
	return *s
}

// readEnum reads an enum field: blank → nil, a JSON number as its text, an unknown value kept.
func readEnum[T ~string](r *recordReader, key string, f fieldFlags, parse func(string) T) *T {
	return readField(r, key, f, func(v any) (*T, error) {
		s, err := fieldStr(v)
		if err != nil || s == nil || pyStrip(*s) == "" {
			return nil, err
		}
		e := parse(*s)
		return &e, nil
	})
}

// readList reads a list field; JSON null and an absent key give an empty list (never nil). One failing
// item fails the whole field.
func readList[T any](r *recordReader, key string, f fieldFlags, item func(any, *parseContext) (T, error)) []T {
	v, ok := r.lookup(key)
	if !ok {
		r.missing(key, f)
		return []T{}
	}
	if v == nil {
		return []T{}
	}
	items, ok := v.([]any)
	if !ok {
		r.fail(key, f, []string{key})
		return []T{}
	}
	out := make([]T, 0, len(items))
	for i, x := range items {
		parsed, err := item(x, r.pc)
		if err != nil {
			r.fail(key, f, subPaths(key+"."+strconv.Itoa(i), err))
			return []T{}
		}
		out = append(out, parsed)
	}
	return out
}

// readModel reads a nested model field (never lenient inside: a failing nested record fails as a whole).
func readModel[T any](r *recordReader, key string, f fieldFlags, decode func(any, *parseContext, bool) (*T, error)) *T {
	v, ok := r.lookup(key)
	if !ok {
		r.missing(key, f)
		return nil
	}
	if v == nil {
		return nil
	}
	m, err := decode(v, r.pc, true)
	if err != nil {
		r.fail(key, f, subPaths(key, err))
		return nil
	}
	return m
}

// strItem reads a list[str] item: text or a JSON number's text; null or anything else fails.
func strItem(v any, _ *parseContext) (string, error) {
	s, err := fieldStr(v)
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", errFieldParse{reason: "string"}
	}
	return *s, nil
}

// objectItem reads a list[object] item: a JSON object kept as parsed (read-only); null or anything else
// fails.
func objectItem(v any, _ *parseContext) (*RawObject, error) {
	obj, ok := v.(*RawObject)
	if !ok || obj == nil {
		return nil, errFieldParse{reason: "object"}
	}
	return obj, nil
}

// modelItem turns a nested model's decoder into a list item reader.
func modelItem[T any](decode func(any, *parseContext, bool) (*T, error)) func(any, *parseContext) (T, error) {
	return func(v any, pc *parseContext) (T, error) {
		m, err := decode(v, pc, true)
		if err != nil {
			var zero T
			return zero, err
		}
		return *m, nil
	}
}

// enumKey is the lookup key of an enum text: trimmed as Python's str.strip() and upper-cased.
func enumKey(s string) string {
	return strings.ToUpper(pyStrip(s))
}

// redactedRaw returns a copy of obj (a new top-level object, in wire order) in which the value of every
// secret key at any depth is "***". Nested values without a secret key are shared, not copied. Every
// value in the tree must be a type parseJSON produces; any other type is an errTreeValue.
func redactedRaw(obj *RawObject) (*RawObject, error) {
	out := newRawObject()
	if obj == nil {
		return out, nil
	}
	for _, key := range obj.keys {
		value := obj.values[key]
		if isRedactedKey(key) {
			if err := checkTreeValue(value); err != nil {
				return nil, err
			}
			out.set(key, redactMask)
			continue
		}
		v, _, err := redactValue(value)
		if err != nil {
			return nil, err
		}
		out.set(key, v)
	}
	return out, nil
}

// redactValue returns value with secret keys masked, and whether anything changed (an unchanged value
// is returned as it is).
func redactValue(value any) (any, bool, error) {
	switch v := value.(type) {
	case nil, string, bool, json.Number:
		return value, false, nil
	case *RawObject:
		if v == nil {
			return value, false, nil
		}
		var out *RawObject
		for i, key := range v.keys {
			item := v.values[key]
			var next any
			changed := false
			if isRedactedKey(key) {
				if err := checkTreeValue(item); err != nil {
					return nil, false, err
				}
				next, changed = redactMask, true
			} else {
				var err error
				if next, changed, err = redactValue(item); err != nil {
					return nil, false, err
				}
			}
			if changed && out == nil {
				out = newRawObject()
				for _, before := range v.keys[:i] {
					out.set(before, v.values[before])
				}
			}
			if out != nil {
				out.set(key, next)
			}
		}
		if out == nil {
			return value, false, nil
		}
		return out, true, nil
	case []any:
		var out []any
		for i, item := range v {
			next, changed, err := redactValue(item)
			if err != nil {
				return nil, false, err
			}
			if changed && out == nil {
				out = make([]any, len(v))
				copy(out, v[:i])
			}
			if out != nil {
				out[i] = next
			}
		}
		if out == nil {
			return value, false, nil
		}
		return out, true, nil
	default:
		return nil, false, errTreeValue{typeName: fmt.Sprintf("%T", value)}
	}
}

// checkTreeValue fails on any value type parseJSON never produces, at any depth.
func checkTreeValue(value any) error {
	_, _, err := redactValue(value)
	return err
}

// extraOf returns the keys of obj that are not named, with their values as received, in wire order. The
// values were type-checked by redactedRaw.
func extraOf(obj *RawObject, named map[string]struct{}) *RawObject {
	out := newRawObject()
	if obj == nil {
		return out
	}
	for _, key := range obj.keys {
		if _, ok := named[key]; !ok {
			out.set(key, obj.values[key])
		}
	}
	return out
}
