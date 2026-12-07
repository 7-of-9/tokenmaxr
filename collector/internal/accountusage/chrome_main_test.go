package accountusage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// When the Console here is another account's, or signed out, the readings
// of the accounts it no longer holds are kept, marked signed out at the
// time that was first seen; the one it holds is left as it is.
func TestSignOutConsoleReadings(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, consoleDir), 0o700)
	read := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	const kept, other = "0a0a0a0a-0000-4000-8000-00000000000a", "0d0d0d0d-0000-4000-8000-00000000000d"
	put := func(name, acct, org string) {
		r := ClaudeConsoleReading{Schema: 1, AccountUUID: acct, OrgUUID: org, Monthly: 20000,
			Credit: ClaudeConsoleCredit{State: ConsoleOK, Remaining: 12345, Granted: 20000, ObservedAt: read}}
		b, _ := json.Marshal(r)
		os.WriteFile(filepath.Join(dir, consoleDir, name+".json"), b, 0o600)
	}
	put("a", kept, "0b0b0b0b-0000-4000-8000-00000000000b")
	put("b", other, "0e0e0e0e-0000-4000-8000-00000000000e")
	os.WriteFile(filepath.Join(dir, consoleDir, "junk.json"), []byte("{"), 0o600)

	first := read.Add(time.Hour)
	signOutConsoleReadings(dir, kept, first)
	signOutConsoleReadings(dir, kept, first.Add(time.Hour))
	got := map[string]ClaudeConsoleCredit{}
	for _, r := range ReadClaudeConsole(dir) {
		got[r.AccountUUID] = r.Credit
	}
	if len(got) != 2 || got[kept].State != ConsoleOK || !got[kept].ObservedAt.Equal(read) ||
		got[other].State != ConsoleSignedOut || !got[other].ObservedAt.Equal(first) || got[other].Remaining != 12345 {
		t.Fatalf("readings: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, consoleDir, "junk.json")); !os.IsNotExist(err) {
		t.Fatal("an unreadable reading was kept")
	}
	// Signed out of the Console altogether: every account's.
	signOutConsoleReadings(dir, "", first.Add(2*time.Hour))
	for _, r := range ReadClaudeConsole(dir) {
		if r.Credit.State != ConsoleSignedOut {
			t.Fatalf("still signed in: %+v", r)
		}
	}
}
