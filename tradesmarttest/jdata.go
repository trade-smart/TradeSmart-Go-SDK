package tradesmarttest

import (
	"encoding/json"
	"net/url"
	"strings"
)

// decodeJData returns the jData JSON object of a request body (contract section 3.2): the form field jData,
// percent-decoded (the SDK escapes only %, & and +, so a raw & always separates fields), then read with
// encoding/json keeping numbers as json.Number. ok is false when there is no such field or it is not exactly
// one JSON object.
func decodeJData(body []byte) (map[string]any, bool) {
	for _, part := range strings.Split(string(body), "&") {
		value, found := strings.CutPrefix(part, "jData=")
		if !found {
			continue
		}
		text, err := url.PathUnescape(value)
		if err != nil {
			return nil, false
		}
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		var payload map[string]any
		if err := decoder.Decode(&payload); err != nil || payload == nil {
			return nil, false
		}
		if strings.TrimSpace(text[decoder.InputOffset():]) != "" {
			return nil, false
		}
		return payload, true
	}
	return nil, false
}
