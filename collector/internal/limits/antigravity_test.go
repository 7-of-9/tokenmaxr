package limits

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
)

func TestAntigravityLimits(t *testing.T) {
	dir := t.TempDir()
	qpath := filepath.Join(dir, "antigravity-usage.json")
	obs := time.Date(2026, 12, 8, 0, 25, 0, 0, time.UTC)
	snap := accountusage.AntigravitySnapshot{
		ObservedAt: obs,
		Email:      "dev@example.com",
		Groups: []accountusage.AntigravityGroup{
			{
				Name: "Gemini Models",
				Buckets: []accountusage.AntigravityBucket{
					{ID: "gemini-weekly", Window: "weekly", RemainingFraction: 0.75, ResetTime: "2026-12-15T00:16:55Z"},
					{ID: "gemini-5h", Window: "5h", RemainingFraction: 0.0, ResetTime: "2026-12-08T05:16:55Z"},
				},
			},
			{
				Name: "Claude and GPT models",
				Buckets: []accountusage.AntigravityBucket{
					{ID: "3p-weekly", Window: "weekly", RemainingFraction: 1.0, ResetTime: "1970-01-01T00:00:00Z"},
				},
			},
		},
	}
	b, _ := json.Marshal(snap)
	if err := os.WriteFile(qpath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	env := &sources.Env{
		Home:             dir,
		AntigravityQuota: qpath,
		HashID: func(provider, native string) string {
			return model.AccountHash([]byte("0123456789abcdef0123456789abcdef"), provider, native)
		},
	}
	rows := Collect(env)
	if len(rows) != 2 {
		t.Fatalf("want 2 rows (Gemini weekly + 5h only), got %d: %+v", len(rows), rows)
	}
	byKey := map[string]model.LimitSnapshot{}
	for _, r := range rows {
		byKey[r.Window+"|"+r.Scope] = r
	}
	w := byKey["week|"]
	if w.Provider != "google" || w.Source != "antigravity" || w.Plan != "Antigravity" || w.Label != "dev@example.com" {
		t.Fatalf("unexpected weekly row: %+v", w)
	}
	if w.UsedPercent == nil || *w.UsedPercent != 25 || w.Status != "ok" || w.ResetsAt == nil {
		t.Fatalf("unexpected weekly meter: %+v", w)
	}
	s := byKey["session|"]
	if s.UsedPercent == nil || *s.UsedPercent != 100 || s.Status != "full" {
		t.Fatalf("unexpected 5h meter: %+v", s)
	}
}
