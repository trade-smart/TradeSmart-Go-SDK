package tradesmart

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// script_master_freshness.json: DownloadInstruments("NSE") with the cached file in a given state, the clock
// pinned and the download answered in memory (contract section 8.2).
func TestConformanceScriptMasterFreshness(t *testing.T) {
	vf := loadVectors(t, "script_master_freshness.json")
	if len(vf.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, vc := range vf.Cases {
		runVector(t, "script_master_freshness.json", vc.Name, func(t *testing.T) {
			input := vc.Input.(*RawObject)
			expected := vc.Expected.(*RawObject)
			dir := t.TempDir()
			target := filepath.Join(dir, "NSE_symbols.txt")
			if mtime := vectorText(input, "file_mtime"); mtime != "" {
				writeCachedFile(t, target, "Exchange,Token\nNSE,cached\n", vectorInstant(t, mtime))
			}
			if checked := vectorText(input, "checked"); checked != "" {
				if err := os.WriteFile(target+".checked", []byte(checked), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			c, rec := scriptMasterClient(t, dir)
			c.scripts.now = func() time.Time { return vectorInstant(t, vectorText(input, "now")) }
			responses, _ := input.Get("responses")
			fake := &fakeDownloads{t: t, target: target, replies: responses.([]any)}
			c.scripts.fetch = fake.fetch
			force, _ := input.Get("force")

			path, err := c.DownloadInstruments(context.Background(), ExchangeNSE,
				&DownloadInstrumentsOptions{Force: force.(bool)})

			wantRequests, _ := expected.Get("requests")
			var want []string
			for _, r := range wantRequests.([]any) {
				ims, _ := r.(*RawObject).Get("if_modified_since")
				text, _ := ims.(string)
				want = append(want, text)
			}
			if got := fake.seen(); !slices.Equal(got, want) {
				t.Fatalf("If-Modified-Since per request %q, want %q", got, want)
			}
			if wantErr := vectorText(expected, "error"); wantErr != "" {
				if errorClassName(err) != wantErr {
					t.Fatalf("error %T %v, want %s", err, err, wantErr)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if path != target {
					t.Fatalf("path %q, want %q", path, target)
				}
				content, err := os.ReadFile(target)
				if err != nil {
					t.Fatal(err)
				}
				wantContent := "Exchange,Token\nNSE,cached\n"
				if vectorText(expected, "file") == "downloaded" {
					wantContent = "Exchange,Token\nNSE,downloaded\n"
				}
				if string(content) != wantContent {
					t.Fatalf("file %q, want %q", content, wantContent)
				}
				info, err := os.Stat(target)
				if err != nil {
					t.Fatal(err)
				}
				if wantMtime := vectorInstant(t, vectorText(expected, "file_mtime")); !info.ModTime().Equal(wantMtime) {
					t.Fatalf("file time %v, want %v", info.ModTime().UTC(), wantMtime.UTC())
				}
			}
			sidecar, err := os.ReadFile(target + ".checked")
			if wantChecked := vectorText(expected, "checked"); wantChecked == "" {
				if err == nil && vectorText(input, "checked") == "" {
					t.Fatalf("a sidecar %q was written", sidecar)
				}
			} else if err != nil || string(sidecar) != wantChecked {
				t.Fatalf("sidecar %q (%v), want %q", sidecar, err, wantChecked)
			}
			warnings, _ := expected.Get("warnings")
			wantWarnings, _ := strconv.Atoi(string(warnings.(json.Number)))
			if got := rec.of(logInstruments, slog.LevelWarn); len(got) != wantWarnings {
				t.Fatalf("warnings %q, want %d", got, wantWarnings)
			}
			for _, record := range rec.all() {
				if record.level == slog.LevelWarn && record.logger != logInstruments {
					t.Fatalf("a WARNING on %s: %q", record.logger, record.msg)
				}
			}
		})
	}
}

// vectorText is the string at key, "" when it is null or missing.
func vectorText(obj *RawObject, key string) string {
	value, _ := obj.Get(key)
	text, _ := value.(string)
	return text
}

// vectorInstant parses an RFC 3339 time of a vector.
func vectorInstant(t *testing.T, text string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatalf("time %q: %v", text, err)
	}
	return parsed
}

// writeCachedFile writes a cached script master with its modification time.
func writeCachedFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// scriptMasterClient is an in-memory client whose script-master folder is dir, logging to a recorder.
func scriptMasterClient(t *testing.T, dir string) (*TradeSmart, *logRecorder) {
	t.Helper()
	cfg := memClientConfig()
	cfg.InstrumentsDir = dir
	c, _, rec := memClient(t, &Options{AccessToken: NewSecret(testToken), Config: &cfg})
	return c, rec
}

// zipOf is a zip holding one member per name/content pair.
func zipOf(t testing.TB, members ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := 0; i+1 < len(members); i += 2 {
		f, err := w.Create(members[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(members[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeDownloads answers script-master downloads with a vector's responses, in turn, recording each
// request's If-Modified-Since header.
type fakeDownloads struct {
	t       *testing.T
	target  string
	replies []any
	mu      sync.Mutex
	headers []string
}

func (f *fakeDownloads) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.headers)
}

func (f *fakeDownloads) fetch(_ context.Context, url string, header http.Header) (rawResponse, error) {
	f.mu.Lock()
	n := len(f.headers)
	f.headers = append(f.headers, header.Get("If-Modified-Since"))
	f.mu.Unlock()
	if url != "https://v2api.tradesmartonline.in/NSE_symbols.txt.zip" {
		f.t.Errorf("URL %q", url)
	}
	if n >= len(f.replies) {
		f.t.Fatalf("request %d has no scripted response", n+1)
	}
	reply := f.replies[n].(*RawObject)
	if del, _ := reply.Get("delete_file"); del == true {
		if err := os.Remove(f.target); err != nil {
			f.t.Fatal(err)
		}
	}
	switch vectorText(reply, "failure") {
	case "connect_error":
		return rawResponse{}, &sendError{kind: failureConnectError}
	case "read_timeout":
		return rawResponse{}, &sendError{kind: failureReadTimeout, sent: true}
	case "":
	default:
		f.t.Fatalf("failure %q", vectorText(reply, "failure"))
	}
	statusValue, _ := reply.Get("status")
	status, _ := strconv.Atoi(string(statusValue.(json.Number)))
	header2 := http.Header{}
	if lm := vectorText(reply, "last_modified"); lm != "" {
		header2.Set("Last-Modified", lm)
	}
	var body []byte
	if status == http.StatusOK {
		body = zipOf(f.t, "NSE_symbols.txt", "Exchange,Token\nNSE,downloaded\n")
	}
	return rawResponse{Status: status, Header: header2, Body: body}, nil
}

// The sidecar stamp keeps microseconds as Python's isoformat does, and reading it accepts the ISO 8601
// forms with a zone only.
func TestScriptMasterCheckStamp(t *testing.T) {
	at := time.Date(2026, 11, 10, 4, 30, 0, 123456789, time.UTC)
	if got := checkStampText(at); got != "2026-11-10T04:30:00.123456+00:00" {
		t.Fatalf("stamp %q", got)
	}
	if got := checkStampText(at.Truncate(time.Second).In(IST)); got != "2026-11-10T04:30:00+00:00" {
		t.Fatalf("stamp %q", got)
	}
	want := time.Date(2026, 11, 10, 4, 30, 0, 0, time.UTC)
	for _, text := range []string{
		"2026-11-10T04:30:00+00:00", "2026-11-10T04:30:00Z", "2026-11-10 10:00:00+05:30", "2026-11-10T10:00+05:30",
		" 2026-11-10T04:30:00.000+00:00\n", "2026-11-10T10:00:00+0530", "2026-11-09T23:00:00-05:30",
	} {
		got, ok := parseCheckStamp([]byte(text))
		if !ok || !got.Equal(want) {
			t.Fatalf("%q: %v %v", text, got, ok)
		}
	}
	for _, text := range []string{
		"", "yesterday", "2026-11-10T04:25:00", "2026-13-10T04:30:00+00:00", "2026-02-30T04:30:00+00:00",
		"2026-11-10T24:00:00+00:00", "2026-11-10T04:30:00+24:00", "2026-11-10T04:30:00+00:00 x",
		"2026-11-10T04:30:00" + string(rune(0x00E9)) + "+00:00",
	} {
		if got, ok := parseCheckStamp([]byte(text)); ok {
			t.Fatalf("%q accepted as %v", text, got)
		}
	}
}

// The last daily refresh: today's refresh time in IST, or yesterday's before it.
func TestScriptMasterLastRefresh(t *testing.T) {
	cases := []struct{ now, want string }{
		{"2026-11-10T10:00:00+05:30", "2026-11-10T07:00:00+05:30"},
		{"2026-11-10T07:00:00+05:30", "2026-11-10T07:00:00+05:30"},
		{"2026-11-10T06:59:59+05:30", "2026-11-09T07:00:00+05:30"},
		{"2026-11-10T00:30:00Z", "2026-11-09T07:00:00+05:30"},
		{"2026-11-09T20:00:00Z", "2026-11-09T07:00:00+05:30"},
	}
	for _, tc := range cases {
		got := lastRefresh(vectorInstant(t, tc.now), "07:00")
		if !got.Equal(vectorInstant(t, tc.want)) {
			t.Fatalf("now %s: %v, want %s", tc.now, got, tc.want)
		}
	}
}

// A failure to record the check never fails the call (one DEBUG record): the sidecar's path is a folder.
func TestScriptMasterCheckRecordFailureIsDebugOnly(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "NSE_symbols.txt")
	writeCachedFile(t, target, "Exchange,Token\nNSE,cached\n", time.Now().Add(-72*time.Hour))
	if err := os.Mkdir(target+".checked", 0o700); err != nil {
		t.Fatal(err)
	}
	c, rec := scriptMasterClient(t, dir)
	c.scripts.fetch = func(context.Context, string, http.Header) (rawResponse, error) {
		return rawResponse{Status: http.StatusNotModified, Header: http.Header{}}, nil
	}
	if _, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil); err != nil {
		t.Fatal(err)
	}
	if got := rec.of(logInstruments, slog.LevelDebug); len(got) != 1 {
		t.Fatalf("debug records %q", got)
	}
}
