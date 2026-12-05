package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/ghpub"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

func TestOwnerMachine(t *testing.T) {
	for path, want := range map[string]string{
		"data/machines/m_0123456789ab/owner.json":     "m_0123456789ab",
		"data/machines/m_0123456789ab/meta.json":      "",
		"data/machines/owner.json":                    "",
		"data/machines/a/b/owner.json":                "",
		"data/other/m_0123456789ab/owner.json":        "",
		"x/data/machines/m_0123456789ab/owner.json":   "",
		"data/machines/m_0123456789ab/owner.json.bak": "",
	} {
		if got := ownerMachine(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// fleetRow is a Claude row as a machine publishes it.
func fleetRow(acct, email, window, scope, detail, status string, at time.Time) ghpub.OwnerRow {
	return ghpub.OwnerRow{Provider: "anthropic", Source: "claude-code", Acct: acct, Label: email, Window: window, Scope: scope,
		Detail: detail, Status: status, ObservedAt: at.UTC().Format("2006-01-02T15:04:05.000Z")}
}

// says lists each account with its state in words that tell the states
// apart (stateWords): the row itself says only "signed in ..." or "sign in
// here" (tray.WebAccount.Says), but the states under it are still worked out
// and tested here.
func says(ws []webAccount) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Name + ": " + stateWords(w.WebAccount)
	}
	return out
}

// stateWords is an account's state as rows said it up to collector 0.4.43.
func stateWords(a tray.WebAccount) string {
	here, others := false, []string(nil)
	for _, w := range a.Where {
		if w == tray.WebHere {
			here = true
		} else {
			others = append(others, w)
		}
	}
	on := strings.Join(others, ", ")
	where := func(verb string) string {
		switch {
		case here && on != "":
			return verb + " here and on " + on
		case on != "":
			return verb + " on " + on
		}
		return verb + " here"
	}
	switch a.State {
	case tray.WebSignedIn:
		return where("signed in")
	case tray.WebSignedOut:
		if here && on == "" {
			return "signed out here · sign in again"
		}
		return where("signed out") + " · sign in here"
	case tray.WebOpening:
		if on == "" {
			return "waiting for the sign-in"
		}
		return where("sign-in window open")
	case tray.WebReading:
		return where("being read")
	case tray.WebTrouble:
		if a.Why != "" {
			return where(a.Why)
		}
	}
	return "sign in here"
}

// Every Claude account any machine reports is listed once, with where its
// website sign-in stands across the fleet; this machine's own profiles say
// what "here" is.
func TestWebAccountsAcrossTheFleet(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	hour := now.Add(-time.Hour)
	owners := []fleetOwner{
		{Label: "MINI", Rows: []ghpub.OwnerRow{
			fleetRow("a_1", "one@example.com", "week", "", "", "", hour),
			fleetRow("a_1", "one@example.com", "resets", "reader", "MINI", "ok", hour),
			fleetRow("a_2", "two@example.com", "resets", "reader", "MINI", "signed-out", hour),
			fleetRow("a_3", "three@example.com", "week", "", "", "", hour),
			// A reading from before the machine went quiet says nothing now.
			fleetRow("a_4", "four@example.com", "resets", "reader", "MINI", "ok", now.Add(-3*24*time.Hour)),
			// A profile that was removed there.
			fleetRow("a_5", "five@example.com", "resets", "reader", "MINI", "removed", hour),
			// Another provider's and another tool's rows are not Claude accounts.
			{Provider: "openai", Source: "codex", Acct: "a_9", Label: "nine@example.com", Window: "week"},
			{Provider: "anthropic", Source: "claude-code", Window: "week"},
		}},
		{Label: "TOWER", Rows: []ghpub.OwnerRow{
			fleetRow("a_1", "", "resets", "reader", "TOWER", "ok", hour),
			fleetRow("a_6", "", "week", "", "", "", hour),
			// This machine's own published rows: its profiles decide.
			fleetRow("a_3", "three@example.com", "resets", "reader", "HERE-PC", "ok", hour),
		}},
		{}, // a file this fleet's key does not open
	}
	profiles := []webProfile{
		{Acct: "a_2", Email: "two@example.com", State: accountusage.ReaderOK, Read: true},
		{Acct: "a_7", Email: "seven@example.com", State: accountusage.ReaderSignedOut},
		// A sign-in window open for an account nobody reads.
		{Wanted: "Five@Example.com", Opening: true},
	}
	labels := map[string]string{"a_6": "six@example.com · Six Org"}
	got := webAccounts(owners, profiles, labels, "HERE-PC", now)
	want := []string{
		"five@example.com: waiting for the sign-in",
		"four@example.com: sign in here",
		"one@example.com: signed in on MINI, TOWER",
		"seven@example.com: signed out here · sign in again",
		"six@example.com: sign in here",
		"three@example.com: sign in here",
		"two@example.com: signed in here",
	}
	if !slices.Equal(says(got), want) {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(says(got), "\n"), strings.Join(want, "\n"))
	}
	for _, w := range got {
		if w.Acct == "" || w.Email != w.Name {
			t.Errorf("%+v: the row names the account its window opens for", w)
		}
	}
	// A failed attempt (no browser, a timeout) is not a lapsed sign-in.
	failed := webAccounts(nil, []webProfile{{Acct: "a_1", Email: "one@example.com", State: "error", Read: true}}, nil, "HERE-PC", now)
	if len(failed) != 1 || failed[0].State != tray.WebSignedIn {
		t.Fatalf("a failed attempt: %+v", failed)
	}
	// An account no machine can name is listed by a short id, last.
	anon := webAccounts([]fleetOwner{{Rows: []ghpub.OwnerRow{fleetRow("a_0123456789abcdef", "", "week", "", "", "", hour), fleetRow("a_1", "z@example.com", "week", "", "", "", hour)}}}, nil, nil, "", now)
	if got := says(anon); !slices.Equal(got, []string{"z@example.com: sign in here", "account 01234567: sign in here"}) || anon[1].Email != "" {
		t.Fatalf("unnamed: %v", got)
	}
}

// The app reads the fleet's owner files from the usage repository: every
// machine's, opened with the fleet key, again only when due and only the
// files that changed.
func TestFleetOwnersRead(t *testing.T) {
	f, _ := useFakeGitHub(t)
	a, _, _ := newTestApp(t)
	githubOnly(t, a, f)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	sec, _ := store.LoadSecrets(a.Home)
	k := sec.Key()
	seal := func(id, label string, rows ...ghpub.OwnerRow) {
		t.Helper()
		b, err := ghpub.SealOwner(k, id, ghpub.OwnerPlaintext(rows, ghpub.OwnerMachine{Label: label}), nil)
		if err != nil {
			t.Fatal(err)
		}
		f.Files[ghpub.OwnerPath(id)] = string(b)
	}
	seal("m_aaaaaaaaaaaa", "MINI", fleetRow("a_1", "one@example.com", "resets", "reader", "MINI", "ok", now))
	seal("m_bbbbbbbbbbbb", "TOWER", fleetRow("a_2", "two@example.com", "week", "", "", "", now))
	// Another fleet's machine in the same repository does not open.
	other, _ := ghpub.SealOwner(make([]byte, 32), "m_cccccccccccc", ghpub.OwnerPlaintext(nil, ghpub.OwnerMachine{Label: "ELSE"}), nil)
	f.Files[ghpub.OwnerPath("m_cccccccccccc")] = string(other)
	f.Files["data/machines/m_aaaaaaaaaaaa/meta.json"] = "{}"

	fo := &fleetOwners{}
	ctx := context.Background()
	if !fo.read(ctx, a) {
		t.Fatal("the first reading reads")
	}
	labels := func() string {
		var ls []string
		for _, o := range fo.all() {
			ls = append(ls, o.Label+":"+strconv.Itoa(len(o.Rows)))
		}
		return strings.Join(ls, " ")
	}
	if got := labels(); got != "MINI:1 TOWER:1 :0" {
		t.Fatalf("owners %q", got)
	}
	reads := len(f.Reads)
	if reads != 3 {
		t.Fatalf("read %v", f.Reads)
	}
	// Not due: nothing asked.
	requests := len(f.Requests)
	if fo.read(ctx, a) || len(f.Requests) != requests {
		t.Fatal("read again before it was due")
	}
	// Due, one file changed and one gone: only the changed one is read.
	now = now.Add(fleetOwnersEvery)
	seal("m_bbbbbbbbbbbb", "TOWER", fleetRow("a_2", "two@example.com", "week", "", "", "", now), fleetRow("a_2", "two@example.com", "resets", "reader", "TOWER", "ok", now))
	delete(f.Files, ghpub.OwnerPath("m_aaaaaaaaaaaa"))
	if !fo.read(ctx, a) || len(f.Reads) != reads+1 {
		t.Fatalf("read %v", f.Reads[reads:])
	}
	if got := labels(); got != "TOWER:2 :0" {
		t.Fatalf("owners %q", got)
	}
	// The list the app shows from them.
	cfg, _ := store.LoadConfig(a.Home)
	if got := says(a.claudeWebAccounts(&cfg, sec, fo.all())); !slices.Equal(got, []string{"two@example.com: signed in on TOWER"}) {
		t.Fatalf("accounts %v", got)
	}
	// Signed out of GitHub: nothing is asked.
	sec.GitHub = nil
	if err := store.SaveSecrets(a.Home, sec); err != nil {
		t.Fatal(err)
	}
	now = now.Add(fleetOwnersEvery)
	requests = len(f.Requests)
	if fo.read(ctx, a) || len(f.Requests) != requests {
		t.Fatal("read without a GitHub sign-in")
	}
}

// A sign-in started from the dashboard that reads nothing yet shows how it
// stands: a window open, being read, or what stopped it; a reading on any
// machine still wins.
func TestWebAccountsSignInsUnderWay(t *testing.T) {
	now := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	min := now.Add(-time.Minute)
	owners := []fleetOwner{
		{Label: "MINI", Rows: []ghpub.OwnerRow{
			fleetRow("a_1", "one@example.com", "resets", "reader", "MINI", "window-open", min),
			fleetRow("a_2", "two@example.com", "resets", "reader", "MINI", "blocked", min),
			fleetRow("a_3", "three@example.com", "resets", "reader", "MINI", "reading", min),
			// Read for one organisation, a window open for another: read.
			fleetRow("a_4", "four@example.com", "resets", "reader", "MINI", "ok", min),
			fleetRow("a_4", "four@example.com", "resets", "reader", "MINI", "window-open", now),
			// A status a later collector may send counts as a failure.
			fleetRow("a_5", "five@example.com", "resets", "reader", "MINI", "some-new-state", min),
		}},
		{Label: "TOWER", Rows: []ghpub.OwnerRow{
			fleetRow("a_2", "", "resets", "reader", "TOWER", "blocked", min),
		}},
	}
	profiles := []webProfile{
		// Here a window was signed in to another account than the line's.
		{Acct: "a_9", Email: "nine@example.com", State: accountusage.ReaderOK, Read: true, For: "a_6", Status: accountusage.ReaderOtherAccount},
		{For: "a_7", Status: accountusage.ReaderNotSignedIn},
	}
	labels := map[string]string{"a_6": "six@example.com", "a_7": "seven@example.com"}
	got := webAccounts(owners, profiles, labels, "HERE-PC", now)
	want := []string{
		"five@example.com: reading failed on MINI",
		"four@example.com: signed in on MINI",
		"nine@example.com: signed in here",
		"one@example.com: sign-in window open on MINI",
		"seven@example.com: sign in here",
		"six@example.com: other account signed in here",
		"three@example.com: being read on MINI",
		"two@example.com: blocked by claude.ai on MINI, TOWER",
	}
	if !slices.Equal(says(got), want) {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(says(got), "\n"), strings.Join(want, "\n"))
	}
	for _, w := range got {
		if w.State != tray.WebSignedIn && !w.CanSignIn() {
			t.Errorf("%s: its row does not open the sign-in window", w.Name)
		}
	}
}

// A sign-in opened from the app names the account's dashboard line as the
// dashboard's own button does: its personal line, else its first by kind and
// organisation; the account alone when no row names an organisation.
func TestWebAccountsLine(t *testing.T) {
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	row := func(acct, org, kind string) ghpub.OwnerRow {
		r := fleetRow(acct, acct[2:]+"@example.com", "week", "", "", "ok", now)
		r.Org, r.OrgKind = org, kind
		return r
	}
	owners := []fleetOwner{{Label: "MINI", Rows: []ghpub.OwnerRow{
		row("a_both", "a_team", "team"), row("a_both", "a_mine", "personal"),
		row("a_teams", "a_t2", "team"), row("a_teams", "a_t1", "team"), row("a_teams", "a_e", "enterprise"),
		row("a_bare", "", ""), row("a_odd", "a_x", "something"),
	}}}
	want := map[string]accountusage.SignInLine{
		"a_both":  {Acct: "a_both", Org: "a_mine", Kind: "personal"},
		"a_teams": {Acct: "a_teams", Org: "a_e", Kind: "enterprise"},
		"a_bare":  {Acct: "a_bare"},
		"a_odd":   {Acct: "a_odd"},
	}
	for _, w := range webAccounts(owners, nil, nil, "HERE-PC", now) {
		if w.Line != want[w.Acct] {
			t.Errorf("%s: line %+v, want %+v", w.Acct, w.Line, want[w.Acct])
		}
	}
}

// A sign-in window closed here, its reading still to run, says so at once,
// whether or not the window named a dashboard line.
func TestWebAccountsBeingReadHere(t *testing.T) {
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	profiles := []webProfile{
		{Wanted: "one@example.com", Reading: true},
		{Wanted: "two@example.com", Opening: true},
	}
	// Their accounts as the fleet's rows name them (Claude Code's own).
	owners := []fleetOwner{{Label: "MINI", Rows: []ghpub.OwnerRow{
		fleetRow("a_1", "one@example.com", "week", "", "", "ok", now),
		fleetRow("a_2", "two@example.com", "week", "", "", "ok", now),
	}}}
	got := webAccounts(owners, profiles, nil, "HERE-PC", now)
	want := []string{"one@example.com: being read here", "two@example.com: waiting for the sign-in"}
	if !slices.Equal(says(got), want) {
		t.Fatalf("got %q, want %q", says(got), want)
	}
}

// The windows the app watches: open since the last reading, or closed with
// the reading still to run; a profile read since its window was opened is
// neither.
func TestOpenSignIns(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	write := func(slot int, r accountusage.ClaudeReader) {
		p := filepath.Join(dir, "claude")
		if slot > 1 {
			p += "-" + strconv.Itoa(slot)
		}
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(p, "tokenmaxr-browser.txt"), []byte("chrome\n"), 0o600)
		b, _ := json.Marshal(r)
		os.WriteFile(filepath.Join(p, "tokenmaxr-reader.json"), b, 0o600)
	}
	write(1, accountusage.ClaudeReader{SignInAt: now, AttemptAt: now.Add(-time.Hour)})
	write(2, accountusage.ClaudeReader{SignInAt: now.Add(-time.Hour), AttemptAt: now})
	open, due := openSignIns(dir)
	if len(open) != 0 || !due[1] || due[2] || len(due) != 1 {
		t.Fatalf("open %v, due %v", open, due)
	}
}
