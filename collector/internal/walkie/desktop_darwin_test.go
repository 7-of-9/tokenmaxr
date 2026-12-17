//go:build darwin

package walkie

import (
	"context"
	"testing"
	"time"
)

// A read of Ghostty's tabs that fails is not "no tabs": the last good list
// stands for 30 s, then the answer is nil (walkie showed the Mac with no tabs
// whenever one read ran past its limit: found 17-Dec-2026).
func TestGhosttyTabsKeepTheLastGoodRead(t *testing.T) {
	real := runGhosttyScript
	defer func() {
		runGhosttyScript = real
		tabCache.at, tabCache.goodAt, tabCache.tabs = time.Time{}, time.Time{}, nil
	}()
	row := "w1\x1f1\x1ftrue\x1fone\x1f✳ title\x1f/Users/x/src\nw1\x1f2\x1ffalse\x1ftwo\x1ftwo\x1f/tmp\n"
	good, asked := true, []string{}
	runGhosttyScript = func(_ context.Context, script string, _ time.Duration) (string, bool) {
		asked = append(asked, script)
		if good {
			return row, true
		}
		return "", false
	}
	tabCache.at, tabCache.goodAt, tabCache.tabs = time.Time{}, time.Time{}, nil

	tabs := ghosttyTabs(context.Background())
	if len(tabs) != 2 || tabs[0].Window != "w1" || tabs[0].Index != 1 || !tabs[0].Selected || tabs[0].Name != "one" || tabs[0].Title != "✳ title" || tabs[1].Dir != "/tmp" {
		t.Fatalf("read: %+v", tabs)
	}
	if len(asked) != 1 || asked[0] != ghosttyScript {
		t.Fatalf("a good read asks once, all tabs together: %d scripts", len(asked))
	}

	// inside 5 s: no second read
	if ghosttyTabs(context.Background()); len(asked) != 1 {
		t.Fatalf("read again inside 5 s")
	}

	// the reads fail: both scripts are tried, and the last good list stands
	good = false
	tabCache.at = time.Now().Add(-6 * time.Second)
	tabCache.goodAt = time.Now().Add(-6 * time.Second)
	if tabs = ghosttyTabs(context.Background()); len(tabs) != 2 {
		t.Fatalf("a failed read emptied the tabs: %+v", tabs)
	}
	if len(asked) != 3 || asked[2] != ghosttyScriptEach {
		t.Fatalf("a failed read tries tab by tab next: %d scripts", len(asked))
	}

	// still failing after 30 s: unknown (nil), never an empty list read as "no tabs"
	tabCache.at = time.Now().Add(-6 * time.Second)
	tabCache.goodAt = time.Now().Add(-31 * time.Second)
	if tabs = ghosttyTabs(context.Background()); tabs != nil {
		t.Fatalf("the old list stood past 30 s: %+v", tabs)
	}

	// Ghostty not running (the script answers with nothing): a good read of no tabs
	good, row = true, ""
	tabCache.at = time.Now().Add(-6 * time.Second)
	if tabs = ghosttyTabs(context.Background()); tabs == nil || len(tabs) != 0 {
		t.Fatalf("no Ghostty: %+v", tabs)
	}
}
