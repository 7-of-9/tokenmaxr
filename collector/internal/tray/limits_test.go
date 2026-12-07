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
// resets of all its lines together.
func TestSummaryOf(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	ok := []dash.Reader{{Machine: "STUDIO", State: dash.ReaderOK, At: now}}
	seat := dash.Account{Provider: "anthropic", Payer: &dash.Payer{Code: "ACME"},
		Resets: []dash.Held{{Kind: "Weekly", Count: 1, ExpiresAt: ptrT(now.Add(5 * 24 * time.Hour))}}, Readers: ok}
	personal := dash.Account{Provider: "anthropic", Payer: &dash.Payer{Code: "OTHER"},
		Resets:  []dash.Held{{Kind: "Fable", Count: 2, ExpiresAt: ptrT(now.Add(6 * 24 * time.Hour))}},
		Credit:  &dash.Credit{Remaining: 8412, Currency: "USD"},
		Readers: ok}
	s := SummaryOf([]dash.Account{seat, personal}, now)
	if s.Payer != (Chip{Text: "ACME", Tone: ChipTag}) || s.API != (Chip{Text: "API $84.12 left", Tone: ChipGood}) || s.Resets != (Chip{Text: "3 resets", Tone: ChipGood}) {
		t.Errorf("summary %+v", s)
	}
	if got := s.figures(); got != "API $84.12 left · 3 resets" {
		t.Errorf("figures %q", got)
	}
	if got := s.tagged("one@example.com"); got != "[ACME] one@example.com" {
		t.Errorf("tagged %q", got)
	}

	// One reset that expires tomorrow is amber; spent credit is red.
	seat.Resets[0].ExpiresAt = ptrT(now.Add(20 * time.Hour))
	seat.Credit = &dash.Credit{Remaining: 0, Currency: "USD"}
	if s := SummaryOf([]dash.Account{seat}, now); s.Resets != (Chip{Text: "1 reset", Tone: ChipWarn}) || s.API != (Chip{Text: "API $0 left", Tone: ChipBad}) {
		t.Errorf("summary %+v", s)
	}

	// The plan's monthly credit from the billing page says "/mo", and its
	// next grant tomorrow is no warning.
	seat.Credit = &dash.Credit{Remaining: 20000, Currency: "USD", Monthly: true, ExpiresAt: ptrT(now.Add(20 * time.Hour))}
	if s := SummaryOf([]dash.Account{seat}, now); s.API != (Chip{Text: "API $200/mo", Tone: ChipGood}) || s.ConsoleSignIn {
		t.Errorf("monthly %+v", s.API)
	}
	// What is left of it waits for a Console sign-in.
	seat.Credit.ConsoleSignedOut = true
	if s := SummaryOf([]dash.Account{seat}, now); !s.ConsoleSignIn {
		t.Error("the Console sign-in was not asked for")
	}
	// What the Console says is left.
	seat.Credit = &dash.Credit{Remaining: 12345, Currency: "USD", ExpiresAt: ptrT(now.Add(9 * 24 * time.Hour))}
	if s := SummaryOf([]dash.Account{seat}, now); s.API != (Chip{Text: "API $123.45 left", Tone: ChipGood}) || s.ConsoleSignIn {
		t.Errorf("left %+v", s)
	}

	// Nothing held, read from claude.ai: "no resets"; an unknown payer's
	// tag is drawn off.
	none := dash.Account{Provider: "anthropic", Payer: &dash.Payer{Code: "???", Unknown: true}, Readers: ok}
	if s := SummaryOf([]dash.Account{none}, now); s.Resets != (Chip{Text: "no resets", Tone: ChipDim}) || s.Payer.Tone != ChipTagOff || s.API.Text != "" {
		t.Errorf("summary %+v", s)
	}
	// Claude Code's own record: one or more.
	some := dash.Account{Provider: "anthropic", Resets: []dash.Held{{AtLeast: true}}}
	if s := SummaryOf([]dash.Account{some}, now); s.Resets.Text != "1+ resets" {
		t.Errorf("summary %+v", s)
	}
	// Not read, nothing known: nothing shown.
	if s := SummaryOf([]dash.Account{{Provider: "openai"}}, now); s != (AccountSummary{}) {
		t.Errorf("summary %+v", s)
	}
}

// Each account is one row: its name, figures and sign-in state; each other
// provider's row opens on its accounts by itself, closed until clicked.
func TestAccountRows(t *testing.T) {
	w := WebSection{Open: true,
		Accounts: []WebAccount{
			{Name: "one@example.com", State: WebSignedIn, Where: []string{WebHere},
				Summary: AccountSummary{Payer: Chip{Text: "ACME", Tone: ChipTag}, API: Chip{Text: "API $84.12 left", Tone: ChipGood}, Resets: Chip{Text: "2 resets", Tone: ChipGood}}},
			{Name: "two@example.com", Summary: AccountSummary{Resets: Chip{Text: "no resets", Tone: ChipDim}}},
		},
		Others: []ProviderAccounts{{Provider: "openai", Name: "Codex", Accounts: []OtherAccount{{Name: "three@example.com", Summary: AccountSummary{Payer: Chip{Text: "ACME", Tone: ChipTag}}}}}},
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
		"  [ACME] one@example.com   API $84.12 left · 2 resets   signed in here",
		"  two@example.com                           no resets   sign in",
		"provider Codex fold=closed accounts-0",
	}
	if got := rows(); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, l := range panel(v, w) {
		if l.Row == RowAccount && l.Cells[0] == "one@example.com" && (l.Chips[ChipAPI].Text != "API $84.12 left" || l.Chips[ChipPayer].Text != "ACME") {
			t.Errorf("chips %+v", l.Chips)
		}
	}
	if !OthersAction(0).Stays() {
		t.Error("opening a provider's accounts closes the popup")
	}
	w.OthersOpen = map[string]bool{"openai": true}
	want = append(want[:3], "provider Codex fold=open accounts-0", "  [ACME] three@example.com")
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
