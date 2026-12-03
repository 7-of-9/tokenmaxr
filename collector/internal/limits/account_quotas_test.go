package limits

import (
	"encoding/json"
	"fmt"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIndependentProviderAccounts(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	env := &sources.Env{Home: t.TempDir(), AccountQuotas: dir, HashID: func(p, id string) string { return p + "-" + id }}
	for _, provider := range []string{"openai", "anthropic", "xai", "cursor", "google"} {
		for i := 0; i < 50; i++ {
			// Same display email does not collapse distinct provider identities.
			body := map[string]any{"schema": 1, "provider": provider, "accountId": fmt.Sprint(i), "email": "same@example.com", "observedAt": at, "windows": []any{map[string]any{"window": "week", "usedPercent": 100, "status": "full", "resetsAt": at.Add(24 * time.Hour)}}}
			raw, _ := json.Marshal(body)
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s-%d.json", provider, i)), raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows := Collect(env)
	if len(rows) != 250 {
		t.Fatalf("got %d independent account meters", len(rows))
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if seen[row.ID] || row.AcctQ != "recorded" || row.QuotaSource != "account-api" || !row.ObservedAt.Equal(at) || *row.UsedPercent != 100 || row.Status != "full" {
			t.Fatalf("invalid account reading: %+v", row)
		}
		seen[row.ID] = true
	}
}

// An adapter snapshot may carry unused limit resets and a plan's API credit.
// Each number stays on its own window, and a window without it is dropped.
func TestAccountQuotaResetsAndCredit(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	lapse := at.Add(30 * 24 * time.Hour)
	body := map[string]any{"schema": 1, "provider": "anthropic", "accountId": "acct-1", "email": "owner@example.com", "observedAt": at, "windows": []any{
		map[string]any{"window": "resets", "scope": "Weekly", "count": 2, "resetsAt": lapse, "usedPercent": 50, "status": "full"},
		map[string]any{"window": "resets", "scope": "Session"},             // no count
		map[string]any{"window": "resets", "scope": "Full", "count": 1000}, // out of range
		map[string]any{"window": "credit", "remaining": 19999, "total": 20000, "resetsAt": lapse},
		map[string]any{"window": "credit", "scope": "b", "remaining": 300, "total": 200}, // more left than given
		map[string]any{"window": "credit", "scope": "c", "remaining": 1, "currency": "usd"},
		map[string]any{"window": "week", "usedPercent": 10, "count": 5, "remaining": 7},
	}}
	raw, _ := json.Marshal(body)
	if err := os.WriteFile(filepath.Join(dir, "anthropic-1.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	rows := Collect(&sources.Env{Home: t.TempDir(), AccountQuotas: dir, HashID: func(p, id string) string { return "a_" + id }})
	if len(rows) != 3 {
		t.Fatalf("got %d rows: %+v", len(rows), rows)
	}
	for _, row := range rows {
		switch row.Window {
		case "resets":
			if row.Scope != "Weekly" || row.Count == nil || *row.Count != 2 || row.UsedPercent != nil || row.Status != "" || row.Remaining != nil || !row.ResetsAt.Equal(lapse) {
				t.Fatalf("resets: %+v", row)
			}
		case "credit":
			if row.Remaining == nil || *row.Remaining != 19999 || row.Total == nil || *row.Total != 20000 || row.Currency != "USD" || row.Count != nil {
				t.Fatalf("credit: %+v", row)
			}
		case "week":
			if row.Count != nil || row.Remaining != nil || row.Currency != "" || *row.UsedPercent != 10 {
				t.Fatalf("a meter carried a resets or credit number: %+v", row)
			}
		default:
			t.Fatalf("unexpected row: %+v", row)
		}
	}
}
