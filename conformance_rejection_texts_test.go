package tradesmart

import (
	"fmt"
	"os"
	"testing"
)

// TestConformanceRejectionTexts runs every case of rejection_texts.json through RejectionKind: the text
// (null is the empty string in Go) and the expected kind ("price_band" or null, the empty string in Go).
func TestConformanceRejectionTexts(t *testing.T) {
	cases := loadRejectionTextCases(t)
	if len(cases) != 25 {
		t.Fatalf("rejection_texts.json has %d cases, want 25 (a case was added or removed: check this test)", len(cases))
	}
	for _, tc := range cases {
		runVector(t, "rejection_texts.json", tc.name, func(t *testing.T) {
			if got := RejectionKind(tc.text); got != tc.want {
				t.Errorf("RejectionKind(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

type rejectionTextCase struct{ name, text, want string }

// loadRejectionTextCases reads the cases of rejection_texts.json, whose shape is {name, text, expected_kind}
// (not the input/expected shape loadVectors reads).
func loadRejectionTextCases(t *testing.T) []rejectionTextCase {
	t.Helper()
	tree := loadRejectionTree(t, "rejection_texts.json")
	items, ok := rejectionField(tree, "cases").([]any)
	if !ok {
		t.Fatal("rejection_texts.json: cases is not an array")
	}
	var out []rejectionTextCase
	for i, item := range items {
		c, ok := item.(*RawObject)
		if !ok {
			t.Fatalf("rejection_texts.json: case %d is not an object", i)
		}
		name, _ := rejectionField(c, "name").(string)
		text, hasText := rejectionField(c, "text").(string)
		if !hasText && rejectionField(c, "text") != nil {
			t.Fatalf("rejection_texts.json: case %q has a text that is neither a string nor null", name)
		}
		want := ""
		switch kind := rejectionField(c, "expected_kind").(type) {
		case nil:
		case string:
			want = kind
		default:
			t.Fatalf("rejection_texts.json: case %q has expected_kind %v", name, fmt.Sprint(kind))
		}
		out = append(out, rejectionTextCase{name, text, want})
	}
	return out
}

// loadRejectionTree reads specifications/conformance/<file> with the SDK's own JSON reader.
func loadRejectionTree(t *testing.T, file string) any {
	t.Helper()
	data, err := os.ReadFile(specPath(t, "conformance/"+file))
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	tree, err := parseJSON(data)
	if err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	return tree
}

func rejectionField(o any, key string) any {
	obj, ok := o.(*RawObject)
	if !ok {
		return nil
	}
	v, _ := obj.Get(key)
	return v
}
