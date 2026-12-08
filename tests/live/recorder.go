//go:build live

package live

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// resultsFolderName is the git-ignored folder in sdk-go/ the recorder writes to; local only, never public.
const resultsFolderName = ".live-results"

// resultsFileName is the JSON-lines file of this suite inside the results folder.
const resultsFileName = "go-live.jsonl"

// maxShapeDepth stops the shape walk of a deeply nested value.
const maxShapeDepth = 12

// idKeys are the account-id names (lower case, without underscores) a record never holds: each becomes
// <name>_matches, a boolean telling whether the value equals one of the run's own ids.
var idKeys = []string{"clientid", "userid", "accountid", "uid", "actid"}

// skippedFields are the model fields left out of a shape: the same data again under the wire names.
var skippedFields = []string{"Raw", "Extra"}

// isIDKey reports whether name is an account id (any letter case, with or without underscores).
func isIDKey(name string) bool {
	return slices.Contains(idKeys, strings.ReplaceAll(strings.ToLower(name), "_", ""))
}

// matchesOwn reports whether v (a string, or a pointer to one) is one of own; never returns the value.
func matchesOwn(v reflect.Value, own []string) bool {
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.String {
		return false
	}
	text := strings.TrimSpace(v.String())
	return text != "" && slices.ContainsFunc(own, func(id string) bool { return strings.EqualFold(id, text) })
}

// shapeOf is the shape of v: types and list lengths, never values ("string", "decimal", "number",
// "boolean", "time", "null"; a list as ["length n", shape of the first] or ["empty"]; a map or struct as
// its keys' shapes, account ids as <name>_matches, Raw and Extra left out).
func shapeOf(v any, own []string) any {
	return shapeOfValue(reflect.ValueOf(v), own, 0)
}

func shapeOfValue(v reflect.Value, own []string, depth int) any {
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		if v.IsNil() {
			return "null"
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return "null"
	}
	switch v.Type() {
	case reflect.TypeFor[decimal.Decimal]():
		return "decimal"
	case reflect.TypeFor[time.Time]():
		return "time"
	}
	if depth > maxShapeDepth {
		return "<too deep>"
	}
	switch v.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "number"
	case reflect.Slice, reflect.Array:
		if v.Len() == 0 {
			return []any{"empty"}
		}
		return []any{"length " + strconv.Itoa(v.Len()), shapeOfValue(v.Index(0), own, depth+1)}
	case reflect.Map:
		out := map[string]any{}
		iter := v.MapRange()
		for iter.Next() {
			if iter.Key().Kind() != reflect.String {
				return "map"
			}
			name := iter.Key().String()
			if isIDKey(name) {
				out[name+"_matches"] = matchesOwn(iter.Value(), own)
				continue
			}
			out[name] = shapeOfValue(iter.Value(), own, depth+1)
		}
		return out
	case reflect.Struct:
		out := map[string]any{}
		t := v.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			if !field.IsExported() || slices.Contains(skippedFields, field.Name) {
				continue
			}
			if isIDKey(field.Name) {
				out[field.Name+"_matches"] = matchesOwn(v.Field(i), own)
				continue
			}
			out[field.Name] = shapeOfValue(v.Field(i), own, depth+1)
		}
		return out
	default:
		return v.Kind().String()
	}
}

// recordLine is one record: the time, the test, then data with every account-id key reduced to
// <name>_matches (whether it equals one of own). Values are written as given otherwise: pass shapes,
// counts and latencies, never values read from the account.
func recordLine(now time.Time, test string, data map[string]any, own []string) map[string]any {
	line := map[string]any{"at": now.UTC().Format(time.RFC3339Nano), "test": test}
	for key, value := range data {
		if key == "at" || key == "test" {
			continue
		}
		if isIDKey(key) {
			line[key+"_matches"] = matchesOwn(reflect.ValueOf(value), own)
			continue
		}
		line[key] = value
	}
	return line
}

// appendRecord appends one record as a JSON line to <folder>/go-live.jsonl, creating the folder.
func appendRecord(folder string, line map[string]any) error {
	text, err := json.Marshal(line)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(folder, resultsFileName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // our own results file
	if err != nil {
		return err
	}
	_, writeErr := f.Write(append(text, '\n'))
	return errors.Join(writeErr, f.Close())
}

// resultsFolder is sdk-go/.live-results: the folder holding go.mod, found from the working directory up.
func resultsFolder() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, resultsFolderName), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found above the working directory")
		}
		dir = parent
	}
}
