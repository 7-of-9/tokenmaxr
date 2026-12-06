package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/7-of-9/tokenmaxr/collector/internal/logx"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
)

func TestParseSignInLink(t *testing.T) {
	for _, c := range []struct {
		link, email, acct string
		ok                bool
		org, kind         string
	}{
		{"tokenmaxr://claude-sign-in?email=dom%40example.com&acct=a_0123456789abcdef", "dom@example.com", "a_0123456789abcdef", true, "", ""},
		{"tokenmaxr://claude-sign-in?email=dom%40example.com&acct=a_01&org=a_02&kind=team", "dom@example.com", "a_01", true, "a_02", "team"},
		{"tokenmaxr://claude-sign-in?email=dom%40example.com&acct=a_01&org=a_02", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?email=dom%40example.com&acct=a_01&kind=team", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?email=dom%40example.com&acct=a_01&org=a_02&kind=club", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?email=dom%40example.com&org=a_02&kind=team", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?acct=a_01&org=A%20B&kind=personal", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in/?email=dom@example.com", "dom@example.com", "", true, "", ""},
		{"TOKENMAXR://Claude-Sign-In?acct=a_0123456789abcdef", "", "a_0123456789abcdef", true, "", ""},
		{"tokenmaxr://claude-sign-in", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?email=not-an-email", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?email=a%22b@example.com", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?email=a@example.com&acct=A%20B", "", "", false, "", ""},
		{"tokenmaxr://other?email=a@example.com", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in/x?email=a@example.com", "", "", false, "", ""},
		{"https://claude-sign-in?email=a@example.com", "", "", false, "", ""},
		{"tokenmaxr://claude-sign-in?email=" + strings.Repeat("a", 1100) + "@example.com", "", "", false, "", ""},
	} {
		email, line, err := ParseSignInLink(c.link)
		if (err == nil) != c.ok || email != c.email || line.Acct != c.acct || line.Org != c.org || line.Kind != c.kind {
			t.Errorf("%.60s: %q %+v %v", c.link, email, line, err)
		}
	}
	// A Console link takes the same query; it is not a sign-in link.
	kind, email, line, err := parseLink("tokenmaxr://claude-console?email=dom%40example.com&acct=a_01&org=a_02&kind=personal")
	if err != nil || kind != consoleLink || email != "dom@example.com" || line.Acct != "a_01" || line.Org != "a_02" || line.Kind != "personal" {
		t.Errorf("console link: %q %q %+v %v", kind, email, line, err)
	}
	if _, _, err := ParseSignInLink("tokenmaxr://claude-console?acct=a_01"); err == nil {
		t.Error("a Console link read as a sign-in link")
	}
	if _, _, _, err := parseLink("tokenmaxr://claude-console?email=not-an-email"); err == nil {
		t.Error("a bad Console link was read")
	}
}

func TestLinkRegistration(t *testing.T) {
	scheme := &fakeURLScheme{}
	a := &App{Home: t.TempDir(), Log: logx.Discard(), URLScheme: scheme}
	changed, err := a.registerLinks()
	if err != nil || !changed {
		t.Fatalf("register: %v %v", changed, err)
	}
	want := `"` + filepath.Join(paths.Bin(a.Home), paths.ExeName(true)) + `" open-link "%1"`
	if scheme.command != want || !strings.HasSuffix(scheme.icon, ".ico") || !fileExists(scheme.icon) {
		t.Fatalf("registered %q with icon %q", scheme.command, scheme.icon)
	}
	// Up to date: left alone.
	if changed, _ := a.registerLinks(); changed || scheme.writes != 1 {
		t.Fatalf("rewritten while up to date (%d writes)", scheme.writes)
	}
	// Another command (an install moved): brought up to date.
	scheme.command = `"C:\old\tokenmaxrw.exe" open-link "%1"`
	if changed, _ := a.registerLinks(); !changed || scheme.command != want {
		t.Fatal("an out-of-date registration was not replaced")
	}
	if removed, err := a.removeLinks(); !removed || err != nil || scheme.command != "" {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if removed, _ := a.removeLinks(); removed {
		t.Fatal("removed twice")
	}
}
