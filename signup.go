package tradesmart

// The tagged "open an account" link shown to people who have no TradeSmart account yet. Every place that
// shows it (the README, which pkg.go.dev shows as the package's page; the README's Links section; the
// getting-started page) uses this URL with its own place, so the tags stay identical; a test pins each place.
// It never appears in an error message or a log line: no library code calls signupURL.

// signupURLPrefix is the signup link up to its place tag; signupURLSuffix follows the place.
const (
	signupURLPrefix = "https://signup.tradesmartonline.in/?utm_source=GoSDK&utm_medium=Organic" +
		"&utm_campaign=SDK_Open_Demat&utm_content="
	signupURLSuffix = "&channel=Organic&platform=web"
	// signupCLIURL is the link the login command shows once, on a first login, before asking for the client
	// id (its place tag is cli); it is a line of the command's own output, never an error or a log line.
	signupCLIURL = signupURLPrefix + "cli" + signupURLSuffix
)

// signupPlaces returns the places the link is shown; each gets its own utm_content tag.
func signupPlaces() []string {
	return []string{"registry", "registry_sidebar", "getting_started"}
}

// signupURL returns the signup link tagged with place, or "" for a place not in signupPlaces.
func signupURL(place string) string {
	for _, known := range signupPlaces() {
		if place == known {
			return signupURLPrefix + place + signupURLSuffix
		}
	}
	return ""
}
