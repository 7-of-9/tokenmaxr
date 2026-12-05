package accountusage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A tab is signed in once it is on claude.ai past the sign-in pages.
func TestSignedInPage(t *testing.T) {
	base, _ := url.Parse(claudeWebBase)
	for raw, want := range map[string]bool{
		claudeWebBase + "/new":                   true,
		claudeWebBase + "/settings/usage":        true,
		claudeWebBase + "/chat/abc":              true,
		claudeWebBase + "/":                      false,
		claudeWebBase:                            false,
		claudeWebBase + "/login":                 false,
		claudeWebBase + "/login?returnTo=%2Fnew": false,
		claudeWebBase + "/magic-link#x":          false,
		claudeWebBase + "/onboarding":            false,
		"https://accounts.google.com/o/oauth2":   false,
		"file:///C:/profile/sign-in.html":        false,
		"http://claude.ai/new":                   false,
	} {
		if got := signedInPage(raw, base); got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
	if !browserCheck(windowTab{Title: "Just a moment..."}) || browserCheck(windowTab{Title: "Claude"}) {
		t.Error("browser check")
	}
}

// The open window's tabs come from its port file; a window still signing in
// (or with no port) is not read and nothing is recorded.
func TestOpenWindowNotYet(t *testing.T) {
	profile := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := openWindowTabs(ctx, profile); !errors.Is(err, ErrWebNotYet) {
		t.Fatalf("no port file: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/list" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`[{"type":"page","url":"` + claudeWebBase + `/login","title":"Claude","webSocketDebuggerUrl":"ws://127.0.0.1/devtools/page/1"},
			{"type":"page","url":"` + claudeWebBase + `/new","title":"Just a moment...","webSocketDebuggerUrl":"ws://127.0.0.1/devtools/page/2"},
			{"type":"service_worker","url":"` + claudeWebBase + `/sw.js","webSocketDebuggerUrl":"ws://127.0.0.1/devtools/page/3"}]`))
	}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	if err := os.WriteFile(filepath.Join(profile, devToolsPortFile), []byte(port+"\n/devtools/browser/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tabs, err := openWindowTabs(ctx, profile)
	if err != nil || len(tabs) != 3 {
		t.Fatalf("tabs %+v, %v", tabs, err)
	}
	if _, err := visitOpenWindow(ctx, profile); !errors.Is(err, ErrWebNotYet) {
		t.Fatalf("a tab on the sign-in page and one on a browser check: %v", err)
	}
	// A reading that is not tried leaves the profile's record as it was.
	writeReader(profile, ClaudeReader{State: ReaderOK, Email: "one@example.com"})
	out := t.TempDir()
	if _, err := refreshClaudeWeb(ctx, profile, out, time.Now(), visitOpenWindow, false); !errors.Is(err, ErrWebNotYet) {
		t.Fatalf("refresh: %v", err)
	}
	if r := readReader(profile); r.State != ReaderOK || !r.AttemptAt.IsZero() {
		t.Fatalf("record changed: %+v", r)
	}
	// A failure is not recorded either, when asked not to.
	failing := func(context.Context, string) (*claudeSite, error) { return nil, errors.New("the usage did not load") }
	if _, err := refreshClaudeWeb(ctx, profile, out, time.Now(), failing, false); err == nil {
		t.Fatal("no error")
	}
	if r := readReader(profile); r.State != ReaderOK || !r.AttemptAt.IsZero() {
		t.Fatalf("failure recorded: %+v", r)
	}
}

// The sign-in and usage windows open with a local debugging port.
func TestSignInArgsHavePort(t *testing.T) {
	args := signInArgs("C:/profile", "about:blank", false)
	if args[0] != "--remote-debugging-port=0" {
		t.Fatalf("args %q", args)
	}
	for _, a := range args {
		if strings.HasPrefix(a, "--remote-allow-origins") {
			t.Fatalf("web pages may connect: %q", args)
		}
	}
}
