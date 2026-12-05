package dash

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// The keys are the page's own (printed by limits.ts accountTrackingKey for
// the same rows), and a saved choice decides whether an account is tracked.
func TestTrackingKey(t *testing.T) {
	var rows []Row
	if err := json.Unmarshal([]byte(`[
 {"id":"a1","provider":"anthropic","source":"claude-code","acct":"a_1","acctQ":"recorded","plan":"Max 20x","window":"week","label":"One@Example.com","usedPercent":10,"resetsAt":"2026-12-07T09:00:00Z","observedAt":"2026-12-05T02:00:00Z","status":"ok","orgKind":"personal","org":"o_1"},
 {"id":"a2","provider":"anthropic","source":"claude-code","acct":"a_2","acctQ":"recorded","plan":"Team (Standard)","window":"week","label":"two@example.com","name":"Example Team","usedPercent":20,"resetsAt":"2026-12-07T09:00:00Z","observedAt":"2026-12-05T02:00:00Z","status":"ok","orgKind":"team","org":"o_team"},
 {"id":"x1","provider":"openai","source":"codex","acct":"a_9","acctQ":"recorded","plan":"Pro","window":"week","label":"nine@example.com","usedPercent":80,"resetsAt":"2026-12-07T09:00:00Z","observedAt":"2026-12-05T02:00:00Z","status":"ok","quotaSource":"account-api"},
 {"id":"g1","provider":"google","source":"gemini-cli","acct":"a_7","acctQ":"recorded","window":"week","usedPercent":5,"resetsAt":"2026-12-07T09:00:00Z","observedAt":"2026-12-05T02:00:00Z","status":"ok"}
]`), &rows); err != nil {
		t.Fatal(err)
	}
	accounts := Build(rows, time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC))
	var got []string
	for _, a := range accounts {
		got = append(got, a.Provider+"\t"+TrackingKey(a))
	}
	want := []string{
		"anthropic\t" + `["anthropic","email","one@example.com","personal"]`,
		"anthropic\t" + `["anthropic","email","two@example.com","team","o_team"]`,
		"openai\t" + `["openai","account","openai|account:a_9"]`,
		"google\t" + `["google","account","google|a_7"]`,
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("keys\n%q\nwant\n%q", got, want)
	}
	choices := map[string]bool{`["anthropic","email","two@example.com","team","o_team"]`: false, `["openai","email","nine@example.com"]`: false}
	for _, a := range accounts {
		wantTracked := a.Acct != "a_2" && a.Acct != "a_9" // the Codex one by its earlier key
		if Tracked(choices, a) != wantTracked {
			t.Errorf("%s %s tracked %v", a.Provider, a.Acct, !wantTracked)
		}
	}
}
