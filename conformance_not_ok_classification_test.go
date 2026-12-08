package tradesmart

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

// TestConformanceNotOkClassification runs every case of not_ok_classification.json through classify: the
// error class, emsg and message of an API error, or the value returned.
func TestConformanceNotOkClassification(t *testing.T) {
	vectors := loadVectors(t, "not_ok_classification.json")
	if len(vectors.Cases) != 98 {
		t.Fatalf("not_ok_classification.json has %d cases, want 98 (a case was added or removed: check this test)",
			len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "not_ok_classification.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			endpoint := vectorString(t, input, "endpoint")
			status := vectorInt(t, input, "http_status")
			body := vectorString(t, input, "body")
			stateChanging := vectorBool(t, input, "state_changing")
			allowEmpty := vectorBool(t, input, "allow_empty")
			expect := vectorExpect(t, input)

			got := classify(endpoint, status, []byte(body), stateChanging, expect, allowEmpty)
			checkClassified(t, got, tc.Expected.(*RawObject), endpoint, status, body)
		})
	}
}

// checkClassified compares a classify result with a vector's expected object: {"returns": <JSON>} or
// {"error": <class name>, "emsg": <string or null>, "message": <text>}.
func checkClassified(t *testing.T, got classified, expected *RawObject, endpoint string, status int, body string) {
	t.Helper()
	if (got.kind == classFailed) != (got.err != nil) {
		t.Fatalf("kind = %v with err = %v: a failure must carry its error and only a failure", got.kind, got.err)
	}
	if want, ok := expected.Get("returns"); ok {
		if got.err != nil {
			t.Fatalf("err = %T %v, want the value %v", got.err, got.err, want)
		}
		wantKind := classOK
		_, isObject := mustParseVectorBody(t, body).(*RawObject)
		if _, wantList := want.([]any); isObject && wantList {
			wantKind = classEmpty // a Not_Ok "no data" reply: the empty signal
		}
		if got.kind != wantKind {
			t.Errorf("kind = %v, want %v", got.kind, wantKind)
		}
		if !sameTree(got.body, want) {
			t.Errorf("body = %#v, want %#v", got.body, want)
		}
		return
	}
	wantName := vectorString(t, expected, "error")
	if got.err == nil {
		t.Fatalf("returned %#v, want a *%s", got.body, wantName)
	}
	if name := fmt.Sprintf("%T", got.err); name != "*tradesmart."+wantName {
		t.Fatalf("error = %s (%v), want *%s", name, got.err, wantName)
	}
	if got.body != nil {
		t.Errorf("a failure carries body %#v, want nil", got.body)
	}
	wantMessage, hasMessage := expected.Get("message")
	wantEmsg, hasEmsg := expected.Get("emsg")
	var apiErr *APIError
	if !errors.As(got.err, &apiErr) {
		if hasMessage || hasEmsg {
			t.Fatalf("the vector pins emsg/message, but %T is not an API error", got.err)
		}
		return
	}
	if !hasMessage || !hasEmsg {
		t.Fatalf("an API error vector without emsg or message")
	}
	if apiErr.Error() != wantMessage {
		t.Errorf("message = %q, want %q", apiErr.Error(), wantMessage)
	}
	// A JSON null (a missing or non-string emsg) is the empty string: APIError.Emsg is a plain string.
	if wantEmsg == nil {
		wantEmsg = ""
	}
	if apiErr.Emsg != wantEmsg {
		t.Errorf("emsg = %q, want %q", apiErr.Emsg, wantEmsg)
	}
	if apiErr.Endpoint != endpoint {
		t.Errorf("endpoint = %q, want %q", apiErr.Endpoint, endpoint)
	}
	if apiErr.HTTPStatus == nil || *apiErr.HTTPStatus != status {
		t.Errorf("http status = %v, want %d", apiErr.HTTPStatus, status)
	}
}

func vectorString(t *testing.T, o *RawObject, key string) string {
	t.Helper()
	v, _ := o.Get(key)
	s, ok := v.(string)
	if !ok {
		t.Fatalf("vector field %s is %T, want a string", key, v)
	}
	return s
}

func vectorBool(t *testing.T, o *RawObject, key string) bool {
	t.Helper()
	v, _ := o.Get(key)
	b, ok := v.(bool)
	if !ok {
		t.Fatalf("vector field %s is %T, want a boolean", key, v)
	}
	return b
}

func vectorInt(t *testing.T, o *RawObject, key string) int {
	t.Helper()
	v, _ := o.Get(key)
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("vector field %s is %T, want a number", key, v)
	}
	i, err := n.Int64()
	if err != nil {
		t.Fatalf("vector field %s: %v", key, err)
	}
	return int(i)
}

func vectorExpect(t *testing.T, o *RawObject) expectShape {
	t.Helper()
	switch shape := vectorString(t, o, "expect"); shape {
	case "object":
		return expectObject
	case "list":
		return expectList
	default:
		t.Fatalf("unknown expect %q", shape)
		return expectObject
	}
}

// mustParseVectorBody parses a vector body that the case says is JSON; any other text is returned as nil.
func mustParseVectorBody(t *testing.T, body string) any {
	t.Helper()
	tree, err := parseJSON([]byte(body))
	if err != nil {
		return nil
	}
	return tree
}

// sameTree reports whether two JSON trees are equal, ignoring the key order of objects (the vectors list
// keys sorted, a body keeps its wire order).
func sameTree(a, b any) bool {
	switch x := a.(type) {
	case *RawObject:
		y, ok := b.(*RawObject)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for _, key := range x.Keys() {
			xv, _ := x.Get(key)
			yv, present := y.Get(key)
			if !present || !sameTree(xv, yv) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !sameTree(x[i], y[i]) {
				return false
			}
		}
		return true
	default:
		return a == b
	}
}
