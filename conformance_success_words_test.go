package tradesmart

import (
	"testing"
)

// TestConformanceSuccessWords runs every case of success_words.json through classify. The vectors give no
// state-changing flag: it is the endpoint name's own (the GTT, OCO, iceberg and order writes), and no case
// allows empty (Request never does).
func TestConformanceSuccessWords(t *testing.T) {
	vectors := loadVectors(t, "success_words.json")
	if len(vectors.Cases) != 234 {
		t.Fatalf("success_words.json has %d cases, want 234 (a case was added or removed: check this test)",
			len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "success_words.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			endpoint := vectorString(t, input, "endpoint")
			status := vectorInt(t, input, "http_status")
			body := vectorString(t, input, "body")
			expect := vectorExpect(t, input)
			name, err := canonicalRequestName(endpoint)
			if err != nil {
				t.Fatalf("canonicalRequestName: %v", err)
			}
			if name.Endpoint != endpoint {
				t.Fatalf("the vector's endpoint %q is not the canonical spelling %q", endpoint, name.Endpoint)
			}

			got := classify(endpoint, status, []byte(body), name.StateChanging, expect, false)
			checkClassified(t, got, tc.Expected.(*RawObject), endpoint, status, body)
		})
	}
}

// TestSuccessWordsMatchRequestNames keeps the success-word table and request_names.json in step: every
// endpoint there has exactly its success_stats word and its requires_ack_id field.
func TestSuccessWordsMatchRequestNames(t *testing.T) {
	vectors := loadVectors(t, "request_names.json")
	checked := 0
	for _, tc := range vectors.Cases {
		expected := tc.Expected.(*RawObject)
		if _, isErr := expected.Get("error"); isErr {
			continue
		}
		runVector(t, "request_names.json", tc.Name, func(t *testing.T) {
			endpoint := vectorString(t, expected, "endpoint")
			stats, _ := expected.Get("success_stats")
			list, ok := stats.([]any)
			if !ok || len(list) != 1 {
				t.Fatalf("success_stats = %#v, want one word", stats)
			}
			rule := successRuleOf(endpoint)
			if rule.word != list[0] {
				t.Errorf("success word of %s = %q, want %q", endpoint, rule.word, list[0])
			}
			wantAck, _ := expected.Get("requires_ack_id")
			if wantAck == nil {
				wantAck = ""
			}
			if rule.ackField != wantAck {
				t.Errorf("ack field of %s = %q, want %q", endpoint, rule.ackField, wantAck)
			}
			if allow, _ := expected.Get("allow_empty"); allow != false {
				t.Errorf("allow_empty = %v, want false (Request never allows empty)", allow)
			}
		})
		checked++
	}
	if checked == 0 {
		t.Fatal("no request_names.json case checked")
	}
}

// TestSuccessRuleOfEveryWrite pins the rule of each endpoint with a word of its own and that every other
// name answers Ok.
func TestSuccessRuleOfEveryWrite(t *testing.T) {
	tests := []struct {
		endpoint  string
		want      successRule
		checkHint string
	}{
		{"PlaceGTTOrder", successRule{word: "Oi created", foldCase: true, ackField: "al_id"}, "pending_gtts()"},
		{"ModifyGTTOrder", successRule{word: "Oi replaced", foldCase: true, ackField: "al_id", invalidOi: true}, "pending_gtts()"},
		{"CancelGTTOrder", successRule{word: "OI deleted", foldCase: true, ackField: "al_id", invalidOi: true}, "pending_gtts()"},
		{"PlaceOCOOrder", successRule{word: "OI created", foldCase: true, ackField: "al_id"}, "pending_gtts()"},
		{"ModifyOCOOrder", successRule{word: "OI replaced", foldCase: true, ackField: "al_id", invalidOi: true}, "pending_gtts()"},
		{"CancelOCOOrder", successRule{word: "OI deleted", foldCase: true, ackField: "al_id", invalidOi: true}, "pending_gtts()"},
		{"PlaceIceBergOrder", successRule{word: "true", iceberg: true}, "orders()"},
		{"ModifyIceBergOrder", successRule{word: "true", iceberg: true}, "orders()"},
		{"CancelIceBergOrder", successRule{word: "true", iceberg: true}, "orders()"},
		{"PlaceOrder", successRule{word: "Ok"}, "orders()"},
		{"Limits", successRule{word: "Ok"}, "orders()"},
		{"placegttorder", successRule{word: "Ok"}, "orders()"}, // only canonical names have their own words
	}
	for _, tt := range tests {
		if got := successRuleOf(tt.endpoint); got != tt.want {
			t.Errorf("successRuleOf(%q) = %+v, want %+v", tt.endpoint, got, tt.want)
		}
		if got := checkHint(tt.endpoint); got != tt.checkHint {
			t.Errorf("checkHint(%q) = %q, want %q", tt.endpoint, got, tt.checkHint)
		}
	}
	for _, write := range []string{"PlaceGTTOrder", "ModifyGTTOrder", "CancelGTTOrder", "PlaceOCOOrder",
		"ModifyOCOOrder", "CancelOCOOrder", "PlaceIceBergOrder", "ModifyIceBergOrder", "CancelIceBergOrder"} {
		if name, err := canonicalRequestName(write); err != nil || !name.StateChanging {
			t.Errorf("%s has its own success word but is not a state-changing name", write)
		}
	}
}

// TestFoldWordMatchesPythonCasefold checks the letter-case comparison of the GTT and OCO words against the
// results of Python's str.casefold() on the characters whose fold is ASCII.
func TestFoldWordMatchesPythonCasefold(t *testing.T) {
	tests := []struct{ in, want string }{
		{"OI Created", "oi created"},
		{"Stra\u00dfe", "strasse"},
		{"\u1e9e", "ss"},
		{"\u017f", "s"},
		{"\u212a", "k"},
		{"\ufb00\ufb01\ufb02\ufb03\ufb04\ufb05\ufb06", "fffiflffifflstst"},
		{"\u0130", "\u0130"}, // Python folds it to i + U+0307: never an ASCII word
		{"\u00c9t\u00e9", "\u00c9t\u00e9"},
		{" Oi created ", " oi created "},
	}
	for _, tt := range tests {
		if got := foldWord(tt.in); got != tt.want {
			t.Errorf("foldWord(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
