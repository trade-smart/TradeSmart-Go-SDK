package tradesmart

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The login command end to end on loopback (contract sections 6.6 and 6.7): a GenAcsTok server, the callback
// server, prompts read from stdin, and the token and keys files in an isolated folder.

// sessionServer answers GenAcsTok and counts the requests.
type sessionServer struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
}

// okSession is a GenAcsTok success for TEST123.
const okSession = `{"stat":"Ok","access_token":"` + cliSessionToken + `","uid":"TEST123","actid":"TEST123","uname":"` +
	cliUname + `"}`

func newSessionServer(t *testing.T, status int, reply string) *sessionServer {
	t.Helper()
	s := &sessionServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, r.URL.Path+" "+string(body))
		s.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *sessionServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

// useServer points the command's client at s.
func (r *cliRunner) useServer(s *sessionServer) {
	r.io.newClient = func(clientID string, opts *Options) (*TradeSmart, error) {
		cfg := DefaultConfig()
		cfg.BaseURL = loopbackURL(r.t, s.srv.URL) + "/NorenWClientAPIv2"
		opts.Config = &cfg
		return newWithDeps(clientID, opts, nil, r.env)
	}
}

// loginInput is what a user types: client id, app key, secret key, then the code.
func loginInput(code string) string {
	return testClientID + "\n" + testAppKey + "\n" + testSecretKey + "\n" + code + "\n"
}

func (r *cliRunner) wantOneExchange(s *sessionServer) {
	r.t.Helper()
	got := s.requests()
	if len(got) != 1 || !strings.HasPrefix(got[0], "/NorenWClientAPIv2/GenAcsTok ") {
		r.t.Fatalf("GenAcsTok requests %d, want exactly 1: %q", len(got), got)
	}
	if !strings.Contains(got[0], `"code":"`+cliCode+`"`) || !strings.Contains(got[0], cliChecksum(r.t, cliCode)) {
		r.t.Errorf("GenAcsTok body does not carry the code and its checksum")
	}
}

func (r *cliRunner) savedLogin() *storedLogin {
	r.t.Helper()
	login, err := readTokenFile(r.tokenFile(), time.Now(), hostPlatform(), EnvironmentProduction)
	if err != nil {
		r.t.Fatal(err)
	}
	return login
}

func (r *cliRunner) savedKeysOf(clientID string) *savedKeys {
	r.t.Helper()
	keys, err := readSavedKeys(r.keysFile(), clientID, hostPlatform())
	if err != nil {
		r.t.Fatal(err)
	}
	return keys
}

// ---- the paste path ----

func TestCliLoginWithAPastedCodeSavesTheTokenAndTheKeys(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	r.wantExit(r.run("login", "--no-browser"), cliExitOK)
	r.wantOneExchange(s)

	expiry := nextExpiry(time.Now()).Format("2006-01-02 15:04")
	r.wantOut(
		"No TradeSmart account yet? Open one at "+signupCLIURL+"\n",
		"Client id: ", "App key: ", "Secret key: ",
		"Open this URL in a browser and log in:\nhttps://v2api.tradesmartonline.in/OAuthlogin/authorize/oauth?client_id="+testAppKey+"\n",
		"Paste the `code` from the address bar after logging in (or the whole URL) and press Enter.\ncode or URL: ",
		"Logged in as "+cliUname+" (TEST123).\n",
		"The token is valid until "+expiry+" IST (TradeSmart tokens expire daily at 06:00 IST).\n",
		"Saved to "+r.tokenFile()+"; tradesmart.FromEnv() uses it.\n",
		"Remove the saved login with `tradesmart logout`.\n",
		"Saved the App Key and Secret key for TEST123 to "+r.keysFile()+" (readable only by you, not encrypted); the next login uses them.\n",
		"Forget them with `tradesmart logout --forget-keys --client-id TEST123`.\n",
	)
	if n := strings.Count(r.out(), "signup.tradesmart"+"online"); n != 1 {
		t.Errorf("the signup link is shown %d times, want once", n)
	}
	if n := strings.Count(r.err(), "Warning:"); n != 1 {
		t.Errorf("%d warnings that the input will echo, want one:\n%s", n, r.err())
	}
	login := r.savedLogin()
	if login.ClientID != testClientID || login.AccessToken.Reveal() != cliSessionToken {
		t.Errorf("saved login %+v", login)
	}
	if _, offset := login.IssuedAt.Zone(); offset != 19800 {
		t.Errorf("issued_at offset %d, want +05:30", offset)
	}
	keys := r.savedKeysOf(testClientID)
	if keys == nil || keys.AppKey == nil || *keys.AppKey != testAppKey || keys.SecretKey == nil ||
		keys.SecretKey.Reveal() != testSecretKey {
		t.Errorf("saved keys %v", keys)
	}
	if len(r.opened) != 0 {
		t.Errorf("--no-browser opened %q", r.opened)
	}
}

func TestCliLoginAcceptsTheWholeRedirectURL(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput("http://127.0.0.1:8080/callback?code="+cliCode))
	r.useServer(s)
	r.wantExit(r.run("--no-browser"), cliExitOK)
	r.wantOneExchange(s)
}

func TestCliSecondLoginUsesTheSavedKeysAndShowsNoSignupLink(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	r.wantExit(r.run("--no-browser"), cliExitOK)

	r2 := newCLIRunner(t, cliCode+"\n")
	r2.env = r.env
	r2.io.env = r.env
	r2.useServer(newSessionServer(t, http.StatusOK, okSession))
	r2.wantExit(r2.run("--no-browser", "--client-id", "test123"), cliExitOK)
	r2.wantOut("Using the App Key and Secret key saved for test123 in " + r2.keysFile() + ".")
	if strings.Contains(r2.out(), "signup.tradesmart"+"online") || strings.Contains(r2.out(), "App key: ") ||
		strings.Contains(r2.out(), "Saved the") {
		t.Errorf("second login:\n%s", r2.out())
	}
	if r2.savedLogin().ClientID != testClientID {
		t.Error("the login is not saved under the server's spelling")
	}
}

func TestCliKeysFromTheEnvironmentAreNeverSaved(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, cliCode+"\n")
	r.env.vars["TRADESMART_CLIENT_ID"] = testClientID
	r.env.vars["TRADESMART_APP_KEY"] = testAppKey
	r.env.vars["TRADESMART_SECRET_KEY"] = testSecretKey
	r.useServer(s)
	r.wantExit(r.run("--no-browser"), cliExitOK)
	if fileExists(r.keysFile()) || strings.Contains(r.out(), "Saved the") {
		t.Error("keys from the environment were saved")
	}
	if strings.Contains(r.out(), "No TradeSmart account yet?") {
		t.Error("the signup link was shown without a client id prompt")
	}
}

func TestCliAppKeyOptionIsSavedButAnEnvironmentSecretIsNot(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, cliCode+"\n")
	r.env.vars["TRADESMART_SECRET_KEY"] = testSecretKey
	r.useServer(s)
	r.wantExit(r.run("--no-browser", "--client-id", testClientID, "--app-key", testAppKey), cliExitOK)
	r.wantOut("Saved the App Key for TEST123 to ")
	keys := r.savedKeysOf(testClientID)
	if keys == nil || keys.AppKey == nil || keys.SecretKey != nil {
		t.Errorf("saved keys %v", keys)
	}
}

func TestCliNoSaveKeysSavesNoKeys(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	r.wantExit(r.run("--no-browser", "--no-save-keys"), cliExitOK)
	if fileExists(r.keysFile()) {
		t.Error("--no-save-keys saved the keys")
	}
}

func TestCliAFailedKeySaveOnlyWarns(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, cliCode+"\n")
	r.env.vars["TRADESMART_SECRET_KEY"] = testSecretKey
	if err := os.MkdirAll(r.keysFile(), 0o700); err != nil { // a folder where the file belongs
		t.Fatal(err)
	}
	r.useServer(s)
	r.wantExit(r.run("--no-browser", "--client-id", testClientID, "--app-key", testAppKey), cliExitOK)
	r.wantErr("The keys could not be saved to " + r.keysFile() + " (")
	r.wantErr("); the next login asks for them again.")
	if r.savedLogin() == nil {
		t.Error("the token was not saved")
	}
}

func TestCliAnotherAccountsLoginSavesNothing(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, `{"stat":"Ok","access_token":"`+cliSessionToken+`","uid":"other9","actid":"OTHER9"}`)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	r.wantExit(r.run("--no-browser"), cliExitFailed)
	r.wantErr("This login belongs to account other9, not TEST123 - nothing was saved.\n")
	if fileExists(r.tokenFile()) || fileExists(r.keysFile()) {
		t.Error("something was saved for another account")
	}
}

func TestCliFailedLoginWithSavedKeysNamesTheForgetCommand(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, `{"stat":"Not_Ok","emsg":"Invalid code"}`)
	r := newCLIRunner(t, cliCode+"\n")
	if err := saveKeys(r.keysFile(), testClientID, savedKeys{AppKey: strPtr(testAppKey), SecretKey: secretPtr(testSecretKey)},
		hostPlatform()); err != nil {
		t.Fatal(err)
	}
	r.useServer(s)
	r.wantExit(r.run("--no-browser", "--client-id", testClientID), cliExitFailed)
	r.wantOneExchange(s)
	r.wantErr("Login failed: GenAcsTok failed: Invalid code (this client: production, 127.0.0.1:",
		"The keys saved for TEST123 in "+r.keysFile()+" were used. If they are wrong or were changed on the API "+
			"Dashboard, forget them with `tradesmart logout --forget-keys --client-id TEST123` and log in again.\n")
	if r.savedKeysOf(testClientID) == nil || fileExists(r.tokenFile()) {
		t.Error("the saved keys were dropped, or a token was saved")
	}
}

// The code is single-use: an unclear answer is never retried.
func TestCliTheCodeIsExchangedOnceAndNeverRetried(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusBadGateway} {
		s := newSessionServer(t, status, "unavailable")
		r := newCLIRunner(t, loginInput(cliCode))
		r.useServer(s)
		r.wantExit(r.run("--no-browser"), cliExitFailed)
		r.wantOneExchange(s)
		r.wantErr("Login failed: ")
	}
}

func TestCliAnUnusableKeysFileStopsTheLoginBeforeAnyRequest(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	if err := os.MkdirAll(filepath.Dir(r.keysFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.keysFile(), []byte(`{"version": 2, "clients": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.useServer(s)
	r.wantExit(r.run("--no-browser"), cliExitUsage)
	r.wantErr("Cannot log in with saved keys: " + r.keysFile() + ": the saved keys use a format this version of the " +
		"SDK does not know. Remove that file with `tradesmart logout --forget-keys` (it removes every saved key " +
		"there and the saved login), or set TRADESMART_APP_KEY and TRADESMART_SECRET_KEY.")
	if len(s.requests()) != 0 {
		t.Error("a request was sent")
	}
}

func TestCliALinkToAnotherEnvironmentsKeysStopsTheLogin(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.env.vars["TRADESMART_APP_KEY"] = testAppKey // the file is not even needed for the keys
	r.env.vars["TRADESMART_SECRET_KEY"] = testSecretKey
	target := filepath.Join(r.env.dir, "uat-credentials.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, r.keysFile()); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
	r.useServer(s)
	r.wantExit(r.run("--no-browser"), cliExitUsage)
	r.wantErr("Cannot use the saved keys: " + r.keysFile() + " is a link to another environment's saved keys " +
		"(uat-credentials.json); remove the link (each environment keeps its own keys).")
	if len(s.requests()) != 0 {
		t.Error("a request was sent")
	}
}

func TestCliANonDefaultTokenFilePrintsTheShellHints(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	other := filepath.Join(r.env.dir, "other dir", "token.json")
	r.wantExit(r.run("--no-browser", "--token-file", other), cliExitOK)
	arg, _ := commandArg(other, r.env.plat)
	r.wantOut("Saved to "+other+". For tradesmart.FromEnv() to use this file, set TRADESMART_TOKEN_FILE in the "+
		"environment of your scripts:\n",
		"  "+envHints(other, r.env.plat)[0]+"\n",
		"Remove the saved login with `tradesmart logout --token-file "+arg+"`",
		"Forget them with `tradesmart logout --token-file "+arg+" --forget-keys --client-id TEST123`.")
	if !fileExists(other) || !fileExists(filepath.Join(filepath.Dir(other), keyFileName)) {
		t.Error("the token and keys are not beside the given file")
	}
}

func TestCliEndOfInputAtThePasteIsAFailedLogin(t *testing.T) {
	r := newCLIRunner(t, testClientID+"\n"+testAppKey+"\n"+testSecretKey+"\n")
	r.useServer(newSessionServer(t, http.StatusOK, okSession))
	r.wantExit(r.run("--no-browser"), cliExitFailed)
	r.wantErr("No authorisation code received; run `tradesmart login` again.")
}

func TestCliEndOfInputAtAKeyPromptIsAUsageError(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{testClientID + "\n", "No app key given: pass --app-key or set TRADESMART_APP_KEY."},
		{testClientID + "\n" + testAppKey + "\n", "No secret key given: set TRADESMART_SECRET_KEY."},
		{"  \n", "The client id must not be empty."},
		{testClientID + "\n \n" + testSecretKey + "\n", "The app key must not be empty."},
	} {
		r := newCLIRunner(t, tc.input)
		r.wantExit(r.run("--no-browser"), cliExitUsage)
		r.wantErr(tc.want)
	}
}

// ---- the callback path ----

// callbackListener makes the command listen on a free loopback port and records the address it asked for.
func (r *cliRunner) callbackListener() (asked chan string, actual chan string) {
	asked, actual = make(chan string, 1), make(chan string, 1)
	r.io.listen = func(network, address string) (net.Listener, error) {
		if network != "tcp4" {
			r.t.Errorf("listen network %q, want tcp4", network)
		}
		asked <- address
		var lc net.ListenConfig
		l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
		if err == nil {
			actual <- l.Addr().String()
		}
		return l, err
	}
	return asked, actual
}

// browse makes the fake browser run visit (in its own goroutine) once the command opens the login page; the
// browser reports that it opened. The returned function waits for visit to end (also run when the test ends).
func (r *cliRunner) browse(actual chan string, visit func(addr string)) (join func()) {
	var wg sync.WaitGroup
	r.t.Cleanup(wg.Wait)
	r.io.openBrowser = func(url string) bool {
		r.mu.Lock()
		r.opened = append(r.opened, url)
		r.mu.Unlock()
		addr := <-actual
		wg.Go(func() { visit(addr) })
		return true
	}
	return wg.Wait
}

// get sends one GET to the callback server and returns the status and body.
func get(t *testing.T, url string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loopbackURL(t, url), nil)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		t.Errorf("GET: %v", err)
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestCliLoginCompletesFromTheRedirect(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, testClientID+"\n"+testAppKey+"\n"+testSecretKey+"\n")
	r.useServer(s)
	asked, actual := r.callbackListener()
	var status int
	var body string
	join := r.browse(actual, func(addr string) { status, body = get(t, "http://"+addr+"/callback?code="+cliCode) })
	r.wantExit(r.run("login"), cliExitOK)
	join()
	r.wantOneExchange(s)
	if got := <-asked; got != "127.0.0.1:8080" {
		t.Errorf("listened on %q, want 127.0.0.1:8080", got)
	}
	if status != http.StatusOK || body != "Login complete. You can close this window and return to the terminal." {
		t.Errorf("redirect answered %d %q", status, body)
	}
	r.wantOut("Your browser shows the TradeSmart login page; log in there.",
		"Waiting up to 5 s for the redirect to http://127.0.0.1:8080/callback ...")
	if strings.Contains(r.err(), "Warning:") && strings.Contains(r.err(), "listening on") {
		t.Error("a loopback listen host was warned about")
	}
}

func TestCliNonLoopbackListenHostWarnsOnceAndKeepsTheRedirectURL(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, testClientID+"\n"+testAppKey+"\n"+testSecretKey+"\n")
	r.useServer(s)
	asked, actual := r.callbackListener()
	r.browse(actual, func(addr string) { get(t, "http://"+addr+"/callback?code="+cliCode) })
	r.wantExit(r.run("login", "--listen-host", "0.0.0.0", "--port", "8123"), cliExitOK)
	if got := <-asked; got != "0.0.0.0:8123" {
		t.Errorf("listened on %q", got)
	}
	warnings := 0
	for _, line := range strings.Split(r.err(), "\n") {
		if strings.HasPrefix(line, "Warning: listening on 0.0.0.0:8123.") {
			warnings++
		}
	}
	if warnings != 1 {
		t.Errorf("%d listen warnings, want 1:\n%s", warnings, r.err())
	}
	r.wantOut("for the redirect to http://127.0.0.1:8123/callback ...")
}

// An idle connection opened first (as browsers do) does not delay the real redirect.
func TestCliAnIdleConnectionDoesNotDelayTheRedirect(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, testClientID+"\n"+testAppKey+"\n"+testSecretKey+"\n")
	r.useServer(s)
	_, actual := r.callbackListener()
	var took time.Duration
	var status int
	join := r.browse(actual, func(addr string) {
		var d net.Dialer
		idle, err := d.DialContext(context.Background(), "tcp4", addr)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = idle.Close() }()
		start := time.Now()
		status, _ = get(t, "http://"+addr+"/callback?code="+cliCode)
		took = time.Since(start)
	})
	r.wantExit(r.run(), cliExitOK)
	join()
	if status != http.StatusOK || took > time.Second {
		t.Errorf("the redirect got %d after %v (want 200 within 1 s)", status, took)
	}
}

// A busy port falls back to the paste.
func TestCliABusyPortFallsBackToThePaste(t *testing.T) {
	var lc net.ListenConfig
	busy, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	port := fmt.Sprint(busy.Addr().(*net.TCPAddr).Port)
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	r.io.listen = func(network, address string) (net.Listener, error) {
		return lc.Listen(context.Background(), network, address)
	}
	r.wantExit(r.run("--port", port), cliExitOK)
	// The reason in the brackets is the system's own text (it differs on Windows), so only its frame is checked.
	r.wantErr("Cannot listen on 127.0.0.1:"+port+" (", "); paste the code instead.")
	r.wantOut("Open this URL in a browser and log in:\n", "code or URL: ")
	r.wantOneExchange(s)
}

func TestCliNoRedirectInTimeFallsBackToThePaste(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	r.callbackListener()
	r.io.wait = 100 * time.Millisecond
	r.wantExit(r.run(), cliExitOK)
	r.wantOut("Open this URL in your browser and log in; this window continues by itself after the redirect.\n",
		"code or URL: ")
	r.wantErr("No redirect received in time. If no browser opened, run `tradesmart login --no-browser`.")
	r.wantOneExchange(s)
}

// A redirect answered "Login complete" as the wait ends is used, not dropped for a paste. The code is
// delivered before the wait starts and the wait is 1 ns, so the wait's select picks the code or the timer at
// random: over 16 rounds the timer path (the code then read after the server closed) is taken with
// certainty but for a chance of 1 in 65536, and every round must log in from the redirect.
func TestCliARedirectAsTheWaitEndsIsUsed(t *testing.T) {
	for round := range 16 {
		t.Run(fmt.Sprint(round), func(t *testing.T) {
			s := newSessionServer(t, http.StatusOK, okSession)
			r := newCLIRunner(t, testClientID+"\n"+testAppKey+"\n"+testSecretKey+"\n") // nothing to paste
			r.useServer(s)
			_, actual := r.callbackListener()
			var status int
			r.io.openBrowser = func(string) bool {
				status, _ = get(t, "http://"+<-actual+"/callback?code="+cliCode) // answered before the wait
				return true
			}
			r.io.wait = time.Nanosecond // (0 means the default)
			r.wantExit(r.run(), cliExitOK)
			if status != http.StatusOK {
				t.Errorf("the redirect got %d", status)
			}
			r.wantOneExchange(s)
			if strings.Contains(r.err(), "No redirect received in time") || strings.Contains(r.out(), "code or URL: ") {
				t.Errorf("the redirect's code was dropped for a paste:\n%s\n%s", r.out(), r.err())
			}
		})
	}
}

func TestCliCancelledWhileWaitingForTheRedirect(t *testing.T) {
	r := newCLIRunner(t, testClientID+"\n"+testAppKey+"\n"+testSecretKey+"\n")
	r.useServer(newSessionServer(t, http.StatusOK, okSession))
	_, actual := r.callbackListener()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.browse(actual, func(string) { cancel() })
	r.wantExit(r.runCtx(ctx), cliExitFailed)
	r.wantErr("Cancelled.")
}

// ---- the callback server ----

// 404 for other paths, 400 without a code, 200 for the first code, 409 for a later one; the
// first code wins; no access log; nothing left running after close.
func TestCallbackServerAnswersAndTheFirstCodeWins(t *testing.T) {
	checkNoLeaks(t)
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := startCallbackServer(l)
	base := "http://" + l.Addr().String()
	for _, tc := range []struct {
		path   string
		status int
		body   string
	}{
		{"/other?code=x", http.StatusNotFound, "Not found."},
		{"/callback", http.StatusBadRequest, "No authorisation code in the redirect."},
		{"/callback?code=%20", http.StatusBadRequest, "No authorisation code in the redirect."},
		{"/callback/?code=" + cliCode, http.StatusOK, "Login complete. You can close this window and return to the terminal."},
		{"/callback?code=second-code", http.StatusConflict, "Login already received. You can close this window."},
	} {
		status, body := get(t, base+tc.path)
		if status != tc.status || body != tc.body {
			t.Errorf("GET %s: %d %q, want %d %q", tc.path, status, body, tc.status, tc.body)
		}
	}
	code, err := srv.wait(context.Background(), time.Second)
	if err != nil || code != cliCode {
		t.Errorf("wait = %q, %v; want the first code", code, err)
	}
	srv.close(context.Background())
	dialer := net.Dialer{Timeout: time.Second}
	if _, err := dialer.DialContext(context.Background(), "tcp4", l.Addr().String()); err == nil {
		t.Error("the callback server still accepts connections after close")
	}
}

func TestCallbackServerWaitTimesOutAndIsCancelled(t *testing.T) {
	checkNoLeaks(t)
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := startCallbackServer(l)
	defer srv.close(context.Background())
	if code, err := srv.wait(context.Background(), 20*time.Millisecond); code != "" || err != nil {
		t.Errorf("timeout: %q, %v", code, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := srv.wait(ctx, time.Second); err != errCLICancelled {
		t.Errorf("cancelled: %v", err)
	}
}

// A code that arrives after the wait gave up is still there after close (the browser was told "Login
// complete"); received is "" when none came and reads the code once.
func TestCallbackServerKeepsACodeThatCameAfterTheWait(t *testing.T) {
	checkNoLeaks(t)
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := startCallbackServer(l)
	if code, err := srv.wait(context.Background(), time.Millisecond); code != "" || err != nil {
		t.Fatalf("wait = %q, %v; want a timeout", code, err)
	}
	if got := srv.received(); got != "" {
		t.Errorf("received before any redirect = %q", got)
	}
	if status, _ := get(t, "http://"+l.Addr().String()+"/callback?code="+cliCode); status != http.StatusOK {
		t.Fatalf("the late redirect got %d", status)
	}
	srv.close(context.Background())
	if got := srv.received(); got != cliCode {
		t.Errorf("received after close = %q, want the late code", got)
	}
	if got := srv.received(); got != "" {
		t.Errorf("received a second time = %q, want none", got)
	}
}

// ---- failures around the exchange ----

func TestCliATokenThatCannotBeSavedFailsTheLogin(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, cliCode+"\n")
	r.env.vars["TRADESMART_APP_KEY"] = testAppKey
	r.env.vars["TRADESMART_SECRET_KEY"] = testSecretKey
	blocker := filepath.Join(r.env.dir, "a-file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(blocker, "token.json") // its folder is a file
	r.useServer(s)
	r.wantExit(r.run("--no-browser", "--client-id", testClientID, "--token-file", path), cliExitFailed)
	r.wantErr("Logged in, but the token could not be saved to "+path+" (",
		"). Choose another file with --token-file PATH and run `tradesmart login` again (the login code is single-use).")
}

func TestCliAClientThatCannotBeBuiltIsAUsageError(t *testing.T) {
	r := newCLIRunner(t, "")
	r.io.newClient = func(string, *Options) (*TradeSmart, error) {
		return nil, newConfigurationError("synthetic configuration problem")
	}
	r.env.vars["TRADESMART_SECRET_KEY"] = testSecretKey
	r.wantExit(r.run("--no-browser", "--client-id", testClientID, "--app-key", testAppKey), cliExitUsage)
	r.wantErr("synthetic configuration problem")
}

func TestCliAnAppKeyThatIsNotTextIsAUsageError(t *testing.T) {
	r := newCLIRunner(t, "")
	r.useServer(newSessionServer(t, http.StatusOK, okSession))
	r.env.vars["TRADESMART_SECRET_KEY"] = testSecretKey
	r.wantExit(r.run("--no-browser", "--client-id", testClientID, "--app-key", "synth-\xff"), cliExitUsage)
	r.wantErr("app_key must be valid UTF-8 text")
}

func TestCliCancelledDuringTheExchange(t *testing.T) {
	arrived := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		_, _ = io.ReadAll(req.Body) // a closed connection is noticed only once the body was read
		arrived <- struct{}{}
		<-req.Context().Done()
	}))
	t.Cleanup(srv.Close)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(&sessionServer{srv: srv})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-arrived
		cancel()
	}()
	r.wantExit(r.runCtx(ctx, "--no-browser"), cliExitFailed)
	r.wantErr("Cancelled.")
	if fileExists(r.tokenFile()) {
		t.Error("a token was saved")
	}
}

func TestCliALoginWithTheAccountIDOnly(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, `{"stat":"Ok","access_token":"`+cliSessionToken+`","actid":"TEST123"}`)
	r := newCLIRunner(t, "test123\n"+testAppKey+"\n"+testSecretKey+"\n"+cliCode+"\n")
	r.useServer(s)
	r.wantExit(r.run("--no-browser"), cliExitOK)
	r.wantOut("Logged in as TEST123 (TEST123).")
	if r.savedLogin().ClientID != testClientID {
		t.Error("the login is not saved under the account id's spelling")
	}
}

func TestCliWindowsRulesMatchTheDefaultTokenFileIgnoringCase(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.env.plat = platformWindows
	r.useServer(s)
	upper := strings.ToUpper(r.tokenFile())
	if upper == r.tokenFile() {
		t.Skip("the temp folder has no lower-case letter")
	}
	r.env.vars["TRADESMART_TOKEN_FILE"] = upper
	r.wantExit(r.run("--no-browser", "--token-file", r.tokenFile()), cliExitOK)
	r.wantOut("; tradesmart.FromEnv() uses it.")
}
