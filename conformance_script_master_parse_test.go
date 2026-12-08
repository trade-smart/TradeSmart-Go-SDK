package tradesmart

import (
	"bytes"
	"encoding/hex"
	"errors"
	"maps"
	"strings"
	"testing"
)

// script_master_parse.json: every case through parseScriptMaster (contract section 8.3).
func TestConformanceScriptMasterParse(t *testing.T) {
	vf := loadVectors(t, "script_master_parse.json")
	if len(vf.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, vc := range vf.Cases {
		runVector(t, "script_master_parse.json", vc.Name, func(t *testing.T) {
			input := vc.Input.(*RawObject)
			var data []byte
			if text, ok := input.Get("text"); ok {
				data = []byte(text.(string))
			} else {
				raw, _ := input.Get("bytes_hex")
				decoded, err := hex.DecodeString(raw.(string))
				if err != nil {
					t.Fatal(err)
				}
				data = decoded
			}
			rows, err := parseScriptMaster(bytes.NewReader(data), ExchangeNSE)
			expected := vc.Expected.(*RawObject)
			if want, ok := expected.Get("error"); ok {
				var parse *ResponseParseError
				if !errors.As(err, &parse) || errorClassName(err) != want.(string) {
					t.Fatalf("error %T %v, want %s", err, err, want)
				}
				if !strings.Contains(err.Error(), "NSE_symbols.txt") ||
					!strings.Contains(err.Error(), "delete it and download the instruments again") {
					t.Fatalf("message %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			wantRows, _ := expected.Get("rows")
			want := vectorRows(t, wantRows)
			if rows == nil || len(rows) != len(want) {
				t.Fatalf("rows %q, want %q", rows, want)
			}
			for i := range want {
				if !maps.Equal(rows[i], want[i]) {
					t.Fatalf("row %d: %q, want %q", i, rows[i], want[i])
				}
			}
		})
	}
}

// vectorRows converts a vector's rows (objects of strings) to maps.
func vectorRows(t *testing.T, value any) []map[string]string {
	t.Helper()
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("rows %T", value)
	}
	out := make([]map[string]string, 0, len(items))
	for _, item := range items {
		obj := item.(*RawObject)
		row := map[string]string{}
		for _, key := range obj.Keys() {
			v, _ := obj.Get(key)
			row[key] = v.(string)
		}
		out = append(out, row)
	}
	return out
}

// Characters the tests need, built from their code points.
const (
	replacementChar  = string(rune(0xFFFD))
	byteOrderMark    = string(rune(0xFEFF))
	noBreakSpace     = string(rune(0x00A0))
	emSpace          = string(rune(0x2003))
	ideographicSpace = string(rune(0x3000))
)

// The parser's own rules beyond the vectors: the CSV rules of Python's csv module (not strict).
func TestParseScriptMasterCSVRules(t *testing.T) {
	cases := []struct {
		name, text string
		want       []map[string]string
	}{
		{"text after a closing quote is appended", "A,B\n\"x\"y,2\n", []map[string]string{{"A": "xy", "B": "2"}}},
		{"a quote inside an unquoted field is literal", "A,B\nx\"y,2\n", []map[string]string{{"A": "x\"y", "B": "2"}}},
		{"an unterminated quoted field ends with the text", "A,B\n1,\"open", []map[string]string{{"A": "1", "B": "open"}}},
		{"a lone CR ends a record", "A,B\r1,2\r3,4", []map[string]string{{"A": "1", "B": "2"}, {"A": "3", "B": "4"}}},
		{"a CRLF inside a quoted field is kept", "A,B\n\"x\r\ny\",2\n", []map[string]string{{"A": "x\r\ny", "B": "2"}}},
		{"a trailing delimiter at the end opens an empty field", "A,B,\n1,2,", []map[string]string{{"A": "1", "B": "2", "": ""}}},
		{"no final line break", "A,B\n1,2", []map[string]string{{"A": "1", "B": "2"}}},
		{"blank CRLF lines before the header", "\r\n \t\r\nA|B\r\n1|2\r\n", []map[string]string{{"A": "1", "B": "2"}}},
		// Python's str.splitlines() ends a line at a vertical tab: the delimiter comes from "x,y" only.
		{"a vertical tab ends the sample line", "x,y\vA|B|C\n1,2\n", []map[string]string{{"x": "1", "y\vA|B|C": "2"}}},
		{"a legitimate replacement character is text", "A\n" + replacementChar + "\n",
			[]map[string]string{{"A": replacementChar}}},
		{"a byte-order mark only at the start is dropped", byteOrderMark + "A\n" + byteOrderMark + "x\n",
			[]map[string]string{{"A": byteOrderMark + "x"}}},
		{"unicode whitespace is trimmed", noBreakSpace + "A" + emSpace + ",B\n1," + ideographicSpace + "2\n",
			[]map[string]string{{"A": "1", "B": "2"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := parseScriptMaster(strings.NewReader(tc.text), ExchangeNSE)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != len(tc.want) {
				t.Fatalf("rows %q, want %q", rows, tc.want)
			}
			for i := range rows {
				if !maps.Equal(rows[i], tc.want[i]) {
					t.Fatalf("row %d: %q, want %q", i, rows[i], tc.want[i])
				}
			}
		})
	}
}

// The delimiter is chosen within the first 4096 characters: a header line longer than that counts only
// its first 4096 characters.
func TestParseScriptMasterDelimiterSample(t *testing.T) {
	header := strings.Repeat("x", 4090) + "|a|b" + strings.Repeat(",c", 10)
	rows, err := parseScriptMaster(strings.NewReader(header+"\n1|2|3\n"), ExchangeNSE)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["a"] != "2" {
		t.Fatalf("rows %q", rows)
	}
}

// A field longer than Python's csv field limit is not a valid script master; an invalid UTF-8 byte later
// in the file is reported as such even when a CSV error comes first; otherwise the first CSV error in the
// file is the one reported.
func TestParseScriptMasterLimitsAndErrorOrder(t *testing.T) {
	long := "A\n" + strings.Repeat("x", scriptMasterFieldLimit+1) + "\n"
	_, err := parseScriptMaster(strings.NewReader(long), ExchangeNSE)
	if err == nil || !strings.Contains(err.Error(), "is not a valid script master (field larger than field limit (131072))") {
		t.Fatalf("long field: %v", err)
	}
	exact := "A\n" + strings.Repeat("x", scriptMasterFieldLimit) + "\n"
	if rows, err := parseScriptMaster(strings.NewReader(exact), ExchangeNSE); err != nil || len(rows[0]["A"]) != scriptMasterFieldLimit {
		t.Fatalf("a field at the limit: %v", err)
	}
	_, err = parseScriptMaster(strings.NewReader("A\nx\x00y\nz\xff\n"), ExchangeNSE)
	if err == nil || !strings.Contains(err.Error(), "is not valid UTF-8 text") {
		t.Fatalf("NUL then bad UTF-8: %v", err)
	}
	_, err = parseScriptMaster(strings.NewReader("A\n"+strings.Repeat("x", scriptMasterFieldLimit+1)+"\n\x00\n"), ExchangeNSE)
	if err == nil || !strings.Contains(err.Error(), "(field larger than field limit (131072))") {
		t.Fatalf("long field then NUL: %v", err)
	}
	_, err = parseScriptMaster(strings.NewReader("A\n\x00\n"+strings.Repeat("x", scriptMasterFieldLimit+1)+"\n"), ExchangeNSE)
	if err == nil || !strings.Contains(err.Error(), "(line contains NUL)") {
		t.Fatalf("NUL then long field: %v", err)
	}
	var parse *ResponseParseError
	if !errors.As(err, &parse) || parse.Body != "" {
		t.Fatalf("error %T, body %q", err, parse.Body)
	}
}

// A read failure that is not a decoding error passes through (it is not a parse error).
func TestParseScriptMasterReadFailurePassesThrough(t *testing.T) {
	boom := errors.New("disk failed")
	_, err := parseScriptMaster(&failingReader{data: []byte("A,B\n1,2\n"), err: boom}, ExchangeNSE)
	if !errors.Is(err, boom) {
		t.Fatalf("error %v", err)
	}
}

// failingReader returns data, then err.
type failingReader struct {
	data []byte
	err  error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if len(f.data) == 0 {
		return 0, f.err
	}
	n := copy(p, f.data)
	f.data = f.data[n:]
	return n, nil
}
