package tradesmart

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The "open an account" link: one tagged URL per place it is shown (the README, which pkg.go.dev shows as the
// package's page; the README's Links section, in place of a registry sidebar; the getting-started page), all
// built from signup.go, and never in an error message or a log line.

// signupLinkRE finds a signup link in text.
var signupLinkRE = regexp.MustCompile(`https://signup\.tradesmartonline\.in/[^\s)"'<>\]]*`)

func TestSignupURLCarriesTheGoTagsInTheSharedOrder(t *testing.T) {
	want := "https://signup.tradesmartonline.in/?utm_source=GoSDK&utm_medium=Organic" +
		"&utm_campaign=SDK_Open_Demat&utm_content=registry&channel=Organic&platform=web"
	if got := signupURL("registry"); got != want {
		t.Errorf("signupURL(registry) = %q, want %q", got, want)
	}
}

func TestSignupPlacesAreExactlyTheDocumentedOnes(t *testing.T) {
	want := []string{"getting_started", "registry", "registry_sidebar"}
	got := slices.Sorted(slices.Values(signupPlaces()))
	if !slices.Equal(got, want) {
		t.Errorf("signupPlaces() = %v, want %v", got, want)
	}
	for _, place := range want {
		if !strings.HasSuffix(signupURL(place), "&utm_content="+place+"&channel=Organic&platform=web") {
			t.Errorf("signupURL(%s) = %q does not carry its place", place, signupURL(place))
		}
	}
}

func TestSignupURLOfAnUnknownPlaceIsEmpty(t *testing.T) {
	if got := signupURL("readmee"); got != "" {
		t.Errorf("signupURL(readmee) = %q, want empty", got)
	}
}

// signupLinks returns the distinct signup links of text, in order of appearance.
func signupLinks(text string) []string {
	var links []string
	for _, link := range signupLinkRE.FindAllString(text, -1) {
		if !slices.Contains(links, link) {
			links = append(links, link)
		}
	}
	return links
}

// markdownSection returns the text of the level-2 section headed title (up to the next level-2 heading), and
// the rest of the page without it.
func markdownSection(text, title string) (section, rest string) {
	lines := strings.SplitAfter(text, "\n")
	in := false
	var sec, other strings.Builder
	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			in = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == title
		}
		if in {
			sec.WriteString(line)
		} else {
			other.WriteString(line)
		}
	}
	return sec.String(), other.String()
}

func readModuleFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

func TestTheReadmeCarriesTheRegistryLinkAndTheSidebarLinkInItsLinksSection(t *testing.T) {
	links, rest := markdownSection(readModuleFile(t, "README.md"), "Links")
	if links == "" {
		t.Fatal("README.md has no \"## Links\" section")
	}
	if got, want := signupLinks(links), []string{signupURL("registry_sidebar")}; !slices.Equal(got, want) {
		t.Errorf("README.md Links section: signup links %v, want %v", got, want)
	}
	if got, want := signupLinks(rest), []string{signupURL("registry")}; !slices.Equal(got, want) {
		t.Errorf("README.md outside the Links section: signup links %v, want %v", got, want)
	}
}

func TestTheGettingStartedPageCarriesOnlyItsOwnLink(t *testing.T) {
	text := readModuleFile(t, "docs/guide/getting-started.md")
	if got, want := signupLinks(text), []string{signupURL("getting_started")}; !slices.Equal(got, want) {
		t.Errorf("getting-started.md: signup links %v, want %v", got, want)
	}
}

// The repository's API-access page carries the link once, tagged api_access as on every other SDK's copy
// of that page. It is repo-root/docs/api-access.md here and docs/api-access.md in the public repository (the
// export places it there).
func TestTheRepositoryAPIAccessPageCarriesOnlyItsOwnLink(t *testing.T) {
	rel := apiAccessPage(t)
	want := []string{signupURLPrefix + "api_access" + signupURLSuffix}
	if got := signupLinks(readModuleFile(t, rel)); !slices.Equal(got, want) {
		t.Errorf("%s: signup links %v, want %v", rel, got, want)
	}
}

// apiAccessPage is the module-relative path of the repository's API-access page in this layout.
func apiAccessPage(t *testing.T) string {
	t.Helper()
	for _, rel := range []string{"repo-root/docs/api-access.md", "docs/api-access.md"} {
		_, err := os.Stat(filepath.Join(moduleRoot(t), filepath.FromSlash(rel)))
		if err == nil {
			return rel
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	t.Fatal("no API-access page: neither repo-root/docs/api-access.md nor docs/api-access.md")
	return ""
}

// TestNoOtherFileCarriesTheSignupLink also keeps the link out of every error message and log line: only the
// three pages, signup.go and this test name it, and no other library file calls signupURL. The shared
// specifications/ (present in the public repository, where the module is the root) describe the link for
// every SDK and are not this SDK's files.
func TestNoOtherFileCarriesTheSignupLink(t *testing.T) {
	allowed := []string{"README.md", "docs/guide/getting-started.md", apiAccessPage(t), "signup.go", "signup_test.go"}
	walkModule(t, func(rel string, data []byte) {
		if slices.Contains(allowed, rel) || strings.HasPrefix(rel, "specifications/") {
			return
		}
		text := string(data)
		if strings.Contains(text, "signup.tradesmart"+"online") {
			t.Errorf("%s carries the signup link", rel)
		}
		if strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") &&
			strings.Contains(text, "signup"+"URL(") {
			t.Errorf("%s builds the signup link (it must never reach an error or a log line)", rel)
		}
	}, nil)
}
