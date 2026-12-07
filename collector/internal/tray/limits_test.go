package tray

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dash"
)

func ptrT(t time.Time) *time.Time { return &t }

// An account's summary is who pays, the API credit left and the unused
// resets of all its lines together: Fable's apart from the rest.
func TestSummaryOf(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	ok := []dash.Reader{{Machine: "STUDIO", State: dash.ReaderOK, At: now}}
	weekBy, fableBy := now.Add(5*24*time.Hour), now.Add(6*24*time.Hour)
	seat := dash.Account{Provider: "anthropic", Payer: &dash.Payer{Code: "ACME"},
		Resets: []dash.Held{{Kind: "Weekly", Count: 1, ExpiresAt: ptrT(weekBy)}}, Readers: ok}
	personal := dash.Account{Provider: "anthropic", Payer: &dash.Payer{Code: "OTHER"},
		Resets:  []dash.Held{{Kind: "Fable", Count: 2, ExpiresAt: ptrT(fableBy)}},
		Credit:  &dash.Credit{Remaining: 8412, Currency: "USD"},
		Readers: ok}
	s := SummaryOf([]dash.Account{seat, personal}, now)
	if s.Payer != (Chip{Text: "ACME", Tone: ChipTag}) || s.API != (Chip{Text: "API $84.12 left", Tone: ChipGood, Tip: "API credit: $84.12 left"}) {
		t.Errorf("summary %+v", s)
	}
	if want := (Chip{Text: "2", Tone: ChipPurple, Icon: IconReset, Tip: "2 Fable resets: each refills the Fable weekly limit · the first to use by " + tipDay(fableBy)}); s.Fable != want {
		t.Errorf("Fable %+v, want %+v", s.Fable, want)
	}
	if want := (Chip{Text: "1", Tone: ChipGood, Icon: IconReset, Tip: "1 weekly reset: it refills the overall weekly limit · use by " + tipDay(weekBy)}); s.Weekly != want {
		t.Errorf("weekly %+v, want %+v", s.Weekly, want)
	}
	if got := s.figures(); got != "API $84.12 left · Fable 2 · weekly 1" {
		t.Errorf("figures %q", got)
	}
	if got := s.tagged("one@example.com"); got != "[ACME] one@example.com" {
		t.Errorf("tagged %q", got)
	}

	// One reset that expires tomorrow is amber; spent credit is red; no
	// Fable reset is a dim 0.
	seat.Resets[0].ExpiresAt = ptrT(now.Add(20 * time.Hour))
	seat.Credit = &dash.Credit{Remaining: 0, Currency: "USD"}
	s = SummaryOf([]dash.Account{seat}, now)
	if s.Weekly.Tone != ChipWarn || s.Weekly.Text != "1" || s.API.Text != "API $0 left" || s.API.Tone != ChipBad {
		t.Errorf("summary %+v", s)
	}
	if s.Fable.Text != "0" || s.Fable.Tone != ChipDim || s.Fable.Icon != IconReset || !strings.HasPrefix(s.Fable.Tip, "No Fable resets held") {
		t.Errorf("no Fable reset %+v", s.Fable)
	}

	// The plan's monthly credit from the billing page says "/mo", and its
	// next grant tomorrow is no warning.
	seat.Credit = &dash.Credit{Remaining: 20000, Currency: "USD", Monthly: true, ExpiresAt: ptrT(now.Add(20 * time.Hour))}
	if s := SummaryOf([]dash.Account{seat}, now); s.API.Text != "API $200/mo" || s.API.Tone != ChipGood || s.ConsoleSignIn {
		t.Errorf("monthly %+v", s.API)
	}
	// What is left of it waits for a Console sign-in: the cell asks for it.
	seat.Credit.ConsoleSignedOut = true
	if s := SummaryOf([]dash.Account{seat}, now); !s.ConsoleSignIn || s.API.Text != SignInConsole || s.API.Tone != ChipAsk || !strings.Contains(s.API.Tip, "Claude Console") {
		t.Errorf("the Console sign-in was not asked for: %+v", s.API)
	}
	// What the Console says is left, with the grant and the plan on hover.
	seat.Credit = &dash.Credit{Remaining: 9869, Total: ptrI(20000), Currency: "USD", ExpiresAt: ptrT(now.Add(9 * 24 * time.Hour)),
		Plan: &dash.CreditPlan{Amount: 20000, NextGrantAt: ptrT(now.Add(10 * 24 * time.Hour))}}
	s = SummaryOf([]dash.Account{seat}, now)
	if s.API.Text != "API $98.69 left" || s.API.Tone != ChipGood || s.ConsoleSignIn {
		t.Errorf("left %+v", s)
	}
	if want := "API credit: $98.69 of $200 left · expires " + tipDay(now.Add(9*24*time.Hour)) + " · $200 a month from the plan, next granted " + tipDay(now.Add(10*24*time.Hour)); s.API.Tip != want {
		t.Errorf("tip %q, want %q", s.API.Tip, want)
	}

	// Nothing held, read from claude.ai: two dim 0s; an unknown payer's
	// tag is drawn off.
	none := dash.Account{Provider: "anthropic", Payer: &dash.Payer{Code: "???", Unknown: true}, Readers: ok}
	if s := SummaryOf([]dash.Account{none}, now); s.Fable.Text != "0" || s.Weekly.Text != "0" || s.Weekly.Tone != ChipDim || s.Payer.Tone != ChipTagOff || s.API.Text != "" {
		t.Errorf("summary %+v", s)
	}
	// Claude Code's own record: one or more, of no known kind.
	some := dash.Account{Provider: "anthropic", Resets: []dash.Held{{AtLeast: true}}}
	if s := SummaryOf([]dash.Account{some}, now); s.Weekly.Text != "1+" || s.Weekly.Tone != ChipGood || !strings.Contains(s.Weekly.Tip, "Claude Code") {
		t.Errorf("summary %+v", s)
	}
	// A full reset counts with the weekly ones, each kind said on hover.
	full := dash.Account{Provider: "anthropic", Resets: []dash.Held{{Kind: "Full", Count: 1}, {Kind: "Weekly", Count: 2}}, Readers: ok}
	if s := SummaryOf([]dash.Account{full}, now); s.Weekly.Text != "3" || s.Weekly.Tip != "1 full reset: it refills the weekly and 5-hour limits · 2 weekly resets: each refills the overall weekly limit" {
		t.Errorf("full %+v", s.Weekly)
	}
	// Not read, nothing known: nothing shown.
	if s := SummaryOf([]dash.Account{{Provider: "openai"}}, now); s != (AccountSummary{}) {
		t.Errorf("summary %+v", s)
	}
}

func ptrI(v int64) *int64 { return &v }

// Each account is one row: its name, its API cell (the Console's) and its
// resets cell (claude.ai's), each asking for its own sign-in; nothing says
// where it is signed in. Each other provider's row opens on its accounts by
// itself, closed until clicked.
func TestAccountRows(t *testing.T) {
	fable := Chip{Text: "2", Tone: ChipPurple, Icon: IconReset, Tip: "2 Fable resets"}
	weekly := Chip{Text: "1", Tone: ChipGood, Icon: IconReset, Tip: "1 weekly reset"}
	w := WebSection{Open: true, Here: "STUDIO",
		Accounts: []WebAccount{
			{Name: "one@example.com", State: WebSignedIn, Where: []string{WebHere},
				Summary: AccountSummary{Payer: Chip{Text: "ACME", Tone: ChipTag}, API: Chip{Text: "API $84.12 left", Tone: ChipGood, Tip: "API credit"}, Fable: fable, Weekly: weekly, APIOn: "STUDIO"}},
			{Name: "two@example.com", State: WebSignedIn, Where: []string{"MINI"},
				Summary: AccountSummary{API: Chip{Text: SignInConsole, Tone: ChipAsk}, ConsoleSignIn: true, Fable: fable, Weekly: weekly}},
			{Name: "three@example.com", State: WebNeeded, Summary: AccountSummary{Fable: Chip{Text: "0", Tone: ChipDim, Icon: IconReset}}},
		},
		Others: []ProviderAccounts{{Provider: "openai", Name: "Codex", Accounts: []OtherAccount{{Name: "four@example.com", Summary: AccountSummary{Payer: Chip{Text: "ACME", Tone: ChipTag}}}}}},
	}
	v := View{Machine: "STUDIO", Providers: []ProviderLine{{Provider: "anthropic", Name: "Claude"}, {Provider: "openai", Name: "Codex"}}}
	rows := func() (got []string) {
		for _, l := range panel(v, w) {
			switch l.Row {
			case RowProvider:
				got = append(got, "provider "+l.Cells[0]+" fold="+map[Fold]string{FoldNone: "none", FoldOpen: "open", FoldClosed: "closed"}[l.Fold]+" "+l.Action.String())
			case RowAccount:
				got = append(got, l.Text)
			}
		}
		return got
	}
	want := []string{
		"provider Claude fold=open claude-accounts",
		"  [ACME] one@example.com   API $84.12 left @ STUDIO   Fable 2 · weekly 1 @ STUDIO",
		"  two@example.com                   sign in console   Fable 2 · weekly 1 @ MINI",
		"  three@example.com                 sign in console   sign in web",
		"provider Codex fold=closed accounts-0",
	}
	if got := rows(); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	cells := map[string][MaxChips]Chip{}
	for _, l := range panel(v, w) {
		if l.Row == RowAccount {
			cells[l.Cells[0]] = l.Chips
		}
	}
	// The API cell opens the Console; the resets open claude.ai, as the row.
	one := cells["one@example.com"]
	if one[ChipAPI].Action != ConsoleAction(0) || one[ChipFable].Action != WebSignInAction(0) || one[ChipWeekly].Action != WebSignInAction(0) || one[ChipPayer].Text != "ACME" {
		t.Errorf("one %+v", one)
	}
	if !strings.HasSuffix(one[ChipAPI].Tip, "signed in to the Console on STUDIO. Click for the Console's billing page in Chrome here.") ||
		!strings.HasSuffix(one[ChipFable].Tip, "signed in on STUDIO. Click for claude.ai's usage page in Chrome here.") {
		t.Errorf("one's notes %q %q", one[ChipAPI].Tip, one[ChipFable].Tip)
	}
	// The machines under the figures: this one by its name.
	if one[ChipAPI].Sub != "STUDIO" || one[ChipWeekly].Sub != "STUDIO" || one[ChipFable].Sub != "" || cells["two@example.com"][ChipWeekly].Sub != "MINI" {
		t.Errorf("machines under the cells: %q %q %q", one[ChipAPI].Sub, one[ChipWeekly].Sub, cells["two@example.com"][ChipWeekly].Sub)
	}
	if two := cells["two@example.com"]; two[ChipAPI].Text != SignInConsole || two[ChipAPI].Action != ConsoleAction(1) || two[ChipFable].Text != "2" {
		t.Errorf("two %+v", two)
	}
	// Read nowhere: both cells ask for their sign-in, its figures gone.
	if three := cells["three@example.com"]; three[ChipFable].Text != "" || three[ChipWeekly].Text != SignInWeb || three[ChipWeekly].Tone != ChipAsk || three[ChipWeekly].Action != WebSignInAction(2) ||
		three[ChipAPI].Text != SignInConsole || three[ChipAPI].Tone != ChipAsk || three[ChipAPI].Action != ConsoleAction(2) {
		t.Errorf("three %+v", three)
	}
	// Chrome here signed in as another account: the prompt says so.
	w.HereWeb = "other@example.com"
	for _, l := range panel(v, w) {
		if l.Row == RowAccount && l.Cells[0] == "three@example.com" && !strings.Contains(l.Chips[ChipWeekly].Tip, "as other@example.com") {
			t.Errorf("three's prompt does not say Chrome here holds another account: %q", l.Chips[ChipWeekly].Tip)
		}
	}
	w.HereWeb = ""
	if !OthersAction(0).Stays() {
		t.Error("opening a provider's accounts closes the popup")
	}
	w.OthersOpen = map[string]bool{"openai": true}
	want = append(want[:4], "provider Codex fold=open accounts-0", "  [ACME] four@example.com")
	if got := rows(); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A provider with accounts and no row here: a heading of its own.
	v.Providers = v.Providers[:1]
	found := false
	for _, l := range panel(v, w) {
		if l.Action == OthersAction(0) && l.Row != RowProvider {
			found = true
		}
	}
	if !found {
		t.Fatal("no Codex accounts heading")
	}
}

// The accounts the page tracks come first; those in its Other list follow
// under an "Other" heading, keeping their own actions.
func TestAccountsGrouped(t *testing.T) {
	w := WebSection{Open: true, Accounts: []WebAccount{
		{Name: "a@example.com", State: WebSignedIn, Where: []string{WebHere}},
		{Name: "b@example.com", Summary: AccountSummary{Other: true}},
		{Name: "c@example.com", State: WebSignedIn, Where: []string{WebHere}},
	}, OthersOpen: map[string]bool{"openai": true},
		Others: []ProviderAccounts{{Provider: "openai", Name: "Codex", Accounts: []OtherAccount{
			{Name: "d@example.com", Summary: AccountSummary{Other: true}}, {Name: "e@example.com"}}}}}
	v := View{Machine: "STUDIO", Providers: []ProviderLine{{Provider: "anthropic", Name: "Claude"}, {Provider: "openai", Name: "Codex"}}}
	var got []string
	for _, l := range panel(v, w) {
		switch {
		case l.Row == RowAccount:
			got = append(got, l.Cells[0]+" "+l.Action.String())
		case strings.TrimSpace(l.Text) == "Other":
			got = append(got, "Other")
		}
	}
	want := []string{"a@example.com claude-sign-in-0", "c@example.com claude-sign-in-2", "Other", "b@example.com claude-sign-in-1",
		"e@example.com none", "Other", "d@example.com none"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// In each list, the accounts in use (a quota reading in the last two hours)
// come first in the order given, then the rest, most recently read first.
func TestAccountsByUse(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	read := func(ago time.Duration) dash.Account {
		return dash.Account{Provider: "anthropic", Week: &dash.Meter{ObservedAt: now.Add(-ago)}}
	}
	sum := func(other bool, ago time.Duration) AccountSummary {
		s := SummaryOf([]dash.Account{read(ago)}, now)
		s.Other = other
		return s
	}
	if s := sum(false, 10*time.Minute); !s.InUse || !s.Recent.Equal(now.Add(-10*time.Minute)) {
		t.Fatalf("read ten minutes ago: %+v", s)
	}
	if s := SummaryOf([]dash.Account{{Provider: "anthropic"}}, now); s.InUse || !s.Recent.IsZero() {
		t.Fatalf("never read: %+v", s)
	}
	sums := []AccountSummary{
		sum(false, 3*24*time.Hour), // a: tracked, read 3 days ago
		{},                         // b: tracked, never read
		sum(false, 20*time.Minute), // c: tracked, in use
		sum(true, 5*time.Hour),     // d: Other, read 5 hours ago
		sum(false, 5*time.Hour),    // e: tracked, read 5 hours ago
		sum(true, 30*time.Minute),  // f: Other, in use
		sum(false, 5*time.Minute),  // g: tracked, in use
	}
	got := grouped(len(sums), func(i int) AccountSummary { return sums[i] })
	if want := []int{2, 6, 4, 0, 1, -1, 5, 3}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}
