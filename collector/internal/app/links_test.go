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
	}{
		{"tokenmaxr://claude-sign-in?email=dom%40example.com&acct=a_0123456789abcdef", "dom@example.com", "a_0123456789abcdef", true},
		{"tokenmaxr://claude-sign-in/?email=dom@example.com", "dom@example.com", "", true},
		{"TOKENMAXR://Claude-Sign-In?acct=a_0123456789abcdef", "", "a_0123456789abcdef", true},
		{"tokenmaxr://claude-sign-in", "", "", false},
		{"tokenmaxr://claude-sign-in?email=not-an-email", "", "", false},
		{"tokenmaxr://claude-sign-in?email=a%22b@example.com", "", "", false},
		{"tokenmaxr://claude-sign-in?email=a@example.com&acct=A%20B", "", "", false},
		{"tokenmaxr://other?email=a@example.com", "", "", false},
		{"tokenmaxr://claude-sign-in/x?email=a@example.com", "", "", false},
		{"https://claude-sign-in?email=a@example.com", "", "", false},
		{"tokenmaxr://claude-sign-in?email=" + strings.Repeat("a", 1100) + "@example.com", "", "", false},
	} {
		email, acct, err := ParseSignInLink(c.link)
		if (err == nil) != c.ok || email != c.email || acct != c.acct {
			t.Errorf("%.60s: %q %q %v", c.link, email, acct, err)
		}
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
