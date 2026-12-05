package tray

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dash"
)

func ptrF(v float64) *float64     { return &v }
func ptrT(t time.Time) *time.Time { return &t }
func ptrI(v int64) *int64         { return &v }
func texts(chips []Chip) (out []string) {
	for _, c := range chips {
		out = append(out, c.Text)
	}
	return out
}

// An account's line says what the page's line says: who pays, the plan, the
// week left and its reset, then the session, a model's week, the resets,
// the API credit and when it was read.
func TestLineOf(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	week := dash.Meter{Window: "week", Used: ptrF(39), ResetsAt: ptrT(now.Add(3*24*time.Hour + 4*time.Hour + 12*time.Minute)), ObservedAt: now.Add(-2 * time.Minute)}
	session := dash.Meter{Window: "session", Used: ptrF(23), ResetsAt: ptrT(now.Add(2 * time.Hour)), ObservedAt: now.Add(-2 * time.Minute)}
	fable := dash.Meter{Window: "week", Scope: "Fable", Used: ptrF(20), ResetsAt: week.ResetsAt, ObservedAt: now.Add(-2 * time.Minute)}
	a := dash.Account{
		Provider: "anthropic", Tool: "Claude", Email: "one@example.com", Plan: "Max 20x", OrgKind: "personal",
		Week: &week, Session: &session, Scoped: []dash.Meter{fable},
		Resets:  []dash.Held{{Kind: "Weekly", Count: 1, ExpiresAt: ptrT(now.Add(24 * time.Hour))}, {Kind: "Fable", Count: 2, ExpiresAt: ptrT(now.Add(5 * 24 * time.Hour))}},
		Readers: []dash.Reader{{Machine: "STUDIO", State: "ok", At: now.Add(-time.Hour)}},
		Credit:  &dash.Credit{Remaining: 8412, Total: ptrI(10000), Currency: "USD", ExpiresAt: ptrT(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))},
		Payer:   &dash.Payer{Code: "ACME", Name: "Acme"}, ObservedAt: now.Add(-2 * time.Minute), State: "ready",
	}
	got := LineOf(a, now, time.UTC)
	wantTop := []string{"ACME", "Max 20x", "61% left this week", "resets in 3d 4h 12m · Tue 13:12"}
	if !slices.Equal(texts(got.Top), wantTop) {
		t.Errorf("top %q, want %q", texts(got.Top), wantTop)
	}
	wantRest := []string{"5h 77% left", "Fable 80% left", "1 Weekly · 2 Fable · use by 6 Dec", "API $84.12 of $100 left · expires 1 Jan", "read 2 min ago"}
	if !slices.Equal(texts(got.Rest), wantRest) {
		t.Errorf("rest %q, want %q", texts(got.Rest), wantRest)
	}
	if got.Top[0].Tone != ChipTag || got.Rest[2].Tone != ChipWarn || got.Rest[3].Tone != ChipGood {
		t.Errorf("tones: %+v", got)
	}

	// Blocked on its session, nothing held, read from claude.ai: the limit
	// and when it lifts, and "no resets".
	week.Used = ptrF(100)
	week.Full = true
	session.Full = true
	b := a
	b.Payer, b.Resets, b.Credit, b.Session, b.Scoped = &dash.Payer{Code: "???", Unknown: true}, nil, nil, nil, nil
	b.BlockedBy = &session
	got = LineOf(b, now, time.UTC)
	if top := texts(got.Top); top[2] != "week used up" || got.Top[0].Tone != ChipTagOff {
		t.Errorf("top %q", top)
	}
	if rest := texts(got.Rest); !slices.Equal(rest, []string{"limited · back in 2h 0m", "no resets", "read 2 min ago"}) {
		t.Errorf("rest %q", rest)
	}

	// No weekly reading, a Team seat: the organisation's name.
	c := dash.Account{Provider: "anthropic", Email: "two@example.com", Org: "Example Team", OrgKind: "team", ObservedAt: now.Add(-30 * time.Hour)}
	got = LineOf(c, now, time.UTC)
	if top := texts(got.Top); !slices.Equal(top, []string{"Plan unavailable", "Example Team", "no weekly reading"}) {
		t.Errorf("top %q", top)
	}
	if rest := got.Rest; len(rest) != 1 || rest[0].Text != "read 4 Dec" || rest[0].Tone != ChipWarn {
		t.Errorf("rest %+v", rest)
	}
}

// The account rows carry their lines (one row when both fit in one, else
// two), and each other provider's row opens on its accounts by itself,
// closed until clicked.
func TestAccountLineRows(t *testing.T) {
	short := AccountLine{Top: []Chip{{Text: "ACME", Tone: ChipTag}, {Text: "Max"}}, Rest: []Chip{{Text: "read just now", Tone: ChipDim}}}
	long := AccountLine{Top: []Chip{{Text: "Max 20x"}, {Text: "61% left this week", Tone: ChipLevel}, {Text: "resets in 3d 4h 12m · Tue 8 Dec, 13:12", Tone: ChipLevel}},
		Rest: []Chip{{Text: "5h 77% left", Tone: ChipLevel}, {Text: "read just now", Tone: ChipDim}}}
	w := WebSection{Open: true,
		Accounts: []WebAccount{{Name: "one@example.com", State: WebSignedIn, Where: []string{WebHere}, Lines: []AccountLine{long}}},
		Others:   []ProviderAccounts{{Provider: "openai", Name: "Codex", Accounts: []OtherAccount{{Name: "two@example.com", Lines: []AccountLine{short}}}}},
	}
	v := View{Machine: "STUDIO", Providers: []ProviderLine{{Provider: "anthropic", Name: "Claude"}, {Provider: "openai", Name: "Codex"}}}
	rows := func() []string {
		var got []string
		for _, l := range panel(v, w) {
			switch l.Row {
			case RowProvider:
				got = append(got, "provider "+l.Cells[0]+" fold="+map[Fold]string{FoldNone: "none", FoldOpen: "open", FoldClosed: "closed"}[l.Fold]+" "+l.Action.String())
			case RowAccount:
				got = append(got, "account "+l.Cells[0])
			case RowLimits:
				got = append(got, "line "+ChipText(l.Chips[:]))
			}
		}
		return got
	}
	want := []string{
		"provider Claude fold=open claude-accounts", "account one@example.com",
		"line Max 20x · 61% left this week · resets in 3d 4h 12m · Tue 8 Dec, 13:12", "line 5h 77% left · read just now",
		"provider Codex fold=closed accounts-0",
	}
	if got := rows(); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if !OthersAction(0).Stays() {
		t.Error("opening a provider's accounts closes the popup")
	}
	w.OthersOpen = map[string]bool{"openai": true}
	want = append(want[:4], "provider Codex fold=open accounts-0", "account two@example.com", "line [ACME] · Max · read just now")
	if got := rows(); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	// Claude closed: Codex stays as it is.
	w.Open = false
	for _, l := range panel(v, w) {
		if l.Row == RowAccount && l.Cells[0] == "one@example.com" {
			t.Fatal("closed Claude section shows its accounts")
		}
	}
	// A provider with accounts and no row here: a heading of its own.
	v.Providers = v.Providers[:1]
	found := false
	for _, l := range panel(v, w) {
		if strings.HasPrefix(l.Text, "Codex accounts") && l.Action == OthersAction(0) {
			found = true
		}
	}
	if !found {
		t.Fatal("no Codex accounts heading")
	}
}
