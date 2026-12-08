package tradesmart

import (
	"context"
	"errors"
	"testing"
)

// TestConformanceRequestNames checks the name rules of request() (canonical spelling, state-changing flag,
// rate group) and the body it builds: uid appended when absent, values converted, key order kept. The
// success words and the required ack field of each case belong to the classification (successwords.go).
func TestConformanceRequestNames(t *testing.T) {
	vectors := loadVectors(t, "request_names.json")
	if len(vectors.Cases) != 36 {
		t.Fatalf("request_names.json has %d cases, want 36 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "request_names.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			endpoint, _ := input.Get("endpoint")
			flag, _ := input.Get("state_changing")
			rawPayload, _ := input.Get("payload")
			wantErr, isErr := expected.Get("error")

			name, err := canonicalRequestName(endpoint.(string))
			if isErr && wantErr == "ConfigurationError" {
				var ce *ConfigurationError
				if !errors.As(err, &ce) {
					t.Fatalf("err = %v, want *ConfigurationError", err)
				}
				assertNoValueInError(t, err, endpoint.(string))
				return
			}
			if err != nil {
				t.Fatalf("canonicalRequestName: %v", err)
			}

			payload := vectorPayload(t, rawPayload)
			hasUID := false
			for _, f := range payload {
				hasUID = hasUID || f.Key == "uid"
			}
			if !hasUID {
				payload = append(payload, Field{Key: "uid", Value: "TEST123"})
			}
			body, err := encodePayload(payload)
			if isErr {
				// TypeError in Python (a None value): a *RequestValidationError in Go, nothing sent.
				if wantErr != "TypeError" {
					t.Fatalf("unexpected error kind %v in the vector", wantErr)
				}
				var rve *RequestValidationError
				if !errors.As(err, &rve) {
					t.Fatalf("err = %v, want *RequestValidationError", err)
				}
				if body != nil {
					t.Errorf("body = %q, want nothing", body)
				}
				return
			}
			if err != nil {
				t.Fatalf("encode: %v", err)
			}

			wantEndpoint, _ := expected.Get("endpoint")
			if name.Endpoint != wantEndpoint {
				t.Errorf("endpoint = %q, want %q", name.Endpoint, wantEndpoint)
			}
			wantSC, _ := expected.Get("state_changing")
			if got := flag.(bool) || name.StateChanging; got != wantSC {
				t.Errorf("state_changing = %v, want %v", got, wantSC)
			}
			wantGroup, _ := expected.Get("rate_group")
			if wantGroup == nil {
				wantGroup = ""
			}
			if name.RateGroup != wantGroup {
				t.Errorf("rate group = %q, want %q", name.RateGroup, wantGroup)
			}
			wantBody, _ := expected.Get("body")
			if string(body) != wantBody {
				t.Errorf("body\n got %s\nwant %s", body, wantBody)
			}
		})
	}
}

// TestConformanceRequestNamesThroughRequest runs every request_names.json case through the real Request:
// the call it builds (canonical name, state-changing flag, rate group, never allow-empty, the expected
// shape), the request it sends (endpoint and body bytes, with uid appended by Request itself), and the
// success words, the required ack field, the empty signal and the retry rule as the classification applies
// them to that call.
func TestConformanceRequestNamesThroughRequest(t *testing.T) {
	vectors := loadVectors(t, "request_names.json")
	for _, tc := range vectors.Cases {
		runVector(t, "request_names.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			endpoint := vectorString(t, input, "endpoint")
			opts := &RequestOptions{
				StateChanging: vectorBool(t, input, "state_changing"),
				ExpectList:    vectorString(t, input, "expect") == "list",
			}
			rawPayload, _ := input.Get("payload")
			payload := vectorPayload(t, rawPayload)

			if wantErr, isErr := expected.Get("error"); isErr {
				c, mem, _ := memClient(t, nil, okReply(`{"stat":"Ok"}`))
				_, err := c.Request(context.Background(), endpoint, payload, opts)
				switch wantErr {
				case "ConfigurationError":
					var ce *ConfigurationError
					if !errors.As(err, &ce) {
						t.Fatalf("err = %v, want *ConfigurationError", err)
					}
					assertNoValueInError(t, err, endpoint)
				case "TypeError":
					var rve *RequestValidationError
					if !errors.As(err, &rve) {
						t.Fatalf("err = %v, want *RequestValidationError", err)
					}
				default:
					t.Fatalf("unexpected error kind %v in the vector", wantErr)
				}
				if mem.count() != 0 {
					t.Fatalf("%d requests sent, want none", mem.count())
				}
				return
			}

			wantEndpoint := vectorString(t, expected, "endpoint")
			wantSC := vectorBool(t, expected, "state_changing")
			wantList := vectorString(t, expected, "expect") == "list"
			rawStats, _ := expected.Get("success_stats")
			word := rawStats.([]any)[0].(string)
			ackField, _ := expected.Get("requires_ack_id")

			// The call Request builds.
			c, mem, _ := memClient(t, nil)
			spec, err := c.requestSpec(endpoint, payload, opts)
			if err != nil {
				t.Fatalf("requestSpec: %v", err)
			}
			wantGroup, _ := expected.Get("rate_group")
			if wantGroup == nil {
				wantGroup = ""
			}
			if spec.endpoint != wantEndpoint || spec.stateChanging != wantSC || spec.rateGroup != wantGroup ||
				spec.allowEmpty || (spec.expect == expectList) != wantList {
				t.Fatalf("spec %s sc=%v group=%q allowEmpty=%v expect=%v; want %s sc=%v group=%v list=%v",
					spec.endpoint, spec.stateChanging, spec.rateGroup, spec.allowEmpty, spec.expect, wantEndpoint, wantSC,
					wantGroup, wantList)
			}

			// A success: the request sent.
			success := `{"stat":"` + word + `"}`
			if ackField != nil {
				success = `{"stat":"` + word + `","al_id":"1"}`
			}
			if wantList {
				success = `[]`
			}
			mem.script(okReply(success))
			if _, err := c.Request(context.Background(), endpoint, payload, opts); err != nil {
				t.Fatalf("Request: %v", err)
			}
			sent := mem.sent()
			if len(sent) != 1 {
				t.Fatalf("%d requests, want 1", len(sent))
			}
			if want := testBaseURL + "/" + wantEndpoint; sent[0].URL != want {
				t.Errorf("URL %q, want %q", sent[0].URL, want)
			}
			if string(sent[0].Body) != vectorString(t, expected, "body") {
				t.Errorf("body\n got %s\nwant %s", sent[0].Body, vectorString(t, expected, "body"))
			}
			if sent[0].Header.Get("Authorization") != "Bearer "+testToken {
				t.Errorf("the request is not authenticated")
			}

			if !wantList {
				// Another word than the endpoint's is never a success; a missing ack field neither.
				if word != statOk {
					mem.script(okReply(`{"stat":"Ok","al_id":"1"}`))
					if _, err := c.Request(context.Background(), endpoint, payload, opts); errorClassName(err) != "OrderStatusUnknownError" {
						t.Errorf("stat Ok on %s: %v, want an unknown outcome", wantEndpoint, err)
					}
				}
				if ackField != nil {
					mem.script(okReply(`{"stat":"` + word + `"}`))
					if _, err := c.Request(context.Background(), endpoint, payload, opts); errorClassName(err) != "OrderStatusUnknownError" {
						t.Errorf("success word without %v: %v, want an unknown outcome", ackField, err)
					}
				}
			}
			// Never allow-empty: a "no data" reply is an error, not an empty list.
			mem.script(okReply(`{"stat":"Not_Ok","emsg":"no data"}`))
			if got, err := c.Request(context.Background(), endpoint, payload, opts); err == nil {
				t.Errorf("a no-data reply returned %v, want an error", got)
			}
			// A state-changing call is sent once; a read is retried.
			mem.script(memReply{status: 503, body: "<html>unavailable</html>"})
			_, err = c.Request(context.Background(), endpoint, payload, opts)
			wantRequests, wantClass := 3, "ServerError"
			if wantSC {
				wantRequests, wantClass = 1, "OrderStatusUnknownError"
			}
			if mem.count() != wantRequests || errorClassName(err) != wantClass {
				t.Errorf("HTTP 503: %d request(s), %v; want %d, %s", mem.count(), err, wantRequests, wantClass)
			}
		})
	}
}
