package limits

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
)

// antigravityLimits reads the normalized `agy usage --json` snapshot written
// by accountusage.RefreshAntigravity into env.AntigravityQuota.
func antigravityLimits(env *sources.Env) []model.LimitSnapshot {
	if env == nil || env.AntigravityQuota == "" {
		return nil
	}
	b, err := os.ReadFile(env.AntigravityQuota)
	if err != nil {
		return nil
	}
	var snap accountusage.AntigravitySnapshot
	if json.Unmarshal(b, &snap) != nil || snap.ObservedAt.IsZero() || len(snap.Groups) == 0 {
		return nil
	}
	acct, q := "", model.AcctUnknown
	email := emailOf(snap.Email)
	if env.HashID != nil && email != "" {
		if acct = env.HashID(model.ProviderGoogle, email); acct != "" {
			q = model.AcctRecorded
		}
	}
	var out []model.LimitSnapshot
	for _, g := range snap.Groups {
		if !antigravityIsGeminiGroup(g.Name) {
			continue
		}
		for _, bk := range g.Buckets {
			win := antigravityWindow(bk.Window)
			if win == "" {
				continue
			}
			rem := bk.RemainingFraction
			if math.IsNaN(rem) || math.IsInf(rem, 0) {
				continue
			}
			if rem < 0 {
				rem = 0
			}
			if rem > 1 {
				rem = 1
			}
			used := math.Round((1-rem)*1000) / 10
			var resetsAt *time.Time
			if t := parseRFC(bk.ResetTime); t != nil && t.Year() > 1970 {
				resetsAt = t
			}
			status := "ok"
			if rem <= 0 {
				status = "full"
			}
			out = append(out, model.LimitSnapshot{
				ID:          snapshotID(model.ProviderGoogle, model.SourceAntigravity, acct, win, ""),
				Provider:    model.ProviderGoogle,
				Source:      model.SourceAntigravity,
				Acct:        acct,
				AcctQ:       q,
				Plan:        "Antigravity",
				Window:      win,
				Label:       email,
				UsedPercent: pct(used),
				ResetsAt:    resetsAt,
				ObservedAt:  snap.ObservedAt.UTC(),
				Status:      status,
			})
		}
	}
	return Dedupe(out)
}

func antigravityWindow(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "weekly", "week", "7d":
		return "week"
	case "5h", "session":
		return "session"
	default:
		return ""
	}
}

func antigravityIsGeminiGroup(groupName string) bool {
	low := strings.ToLower(strings.TrimSpace(groupName))
	return low == "" || strings.Contains(low, "gemini")
}
