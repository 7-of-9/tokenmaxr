package accountusage

import (
	"testing"
	"time"
)

func TestParseAntigravityUsage(t *testing.T) {
	raw := []byte(`{
  "conversation_id": "",
  "status": "SUCCESS",
  "command": {
    "name": "usage",
    "data": {
      "groups": [
        {
          "name": "Gemini Models",
          "buckets": [
            {"id": "gemini-weekly", "name": "Weekly Limit Remaining", "window": "weekly", "remaining_fraction": 0.9985, "reset_time": "2026-12-15T00:16:55Z"},
            {"id": "gemini-5h", "name": "Five Hour Limit Remaining", "window": "5h", "remaining_fraction": 0.994, "reset_time": "2026-12-08T05:16:55Z"}
          ]
        },
        {
          "name": "Claude and GPT models",
          "buckets": [
            {"id": "3p-weekly", "name": "Weekly Limit Remaining", "window": "weekly", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"},
            {"id": "3p-5h", "name": "Five Hour Limit Remaining", "window": "5h", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"}
          ]
        }
      ]
    }
  }
}`)
	now := time.Date(2026, 12, 8, 0, 21, 0, 0, time.UTC)
	snap, err := ParseAntigravityUsage(raw, "dev@example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Email != "dev@example.com" || !snap.ObservedAt.Equal(now) {
		t.Fatalf("unexpected header: %+v", snap)
	}
	if len(snap.Groups) != 2 || len(snap.Groups[0].Buckets) != 2 || len(snap.Groups[1].Buckets) != 2 {
		t.Fatalf("unexpected groups: %+v", snap.Groups)
	}
	if snap.Groups[0].Buckets[0].RemainingFraction != 0.9985 {
		t.Fatalf("unexpected fraction: %+v", snap.Groups[0].Buckets[0])
	}
}
