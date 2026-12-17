//go:build darwin

package walkie

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Ghostty's tabs are read in the background and answered from the last good
// read: nobody waits for a slow Ghostty, a read that fails is never "no tabs",
// and two reads never run at once (walkie's Mac tabs came and went whenever a
// read ran past its limit: found 17-Dec-2026).
func TestGhosttyTabsAnswerFromTheLastGoodRead(t *testing.T) {
	real := runGhosttyScript
	reset := func() {
		tabCache.Lock()
		tabCache.tabs, tabCache.goodAt, tabCache.doneAt, tabCache.reading = nil, time.Time{}, time.Time{}, false
		tabCache.Unlock()
	}
	defer func() { runGhosttyScript = real; reset() }()
	rows := "w1\x1f1\x1ftrue\x1fone\x1f✳ title\x1f/Users/x/src\nw1\x1f2\x1ffalse\x1ftwo\x1ftwo\x1f/tmp\n"
	var mu sync.Mutex
	asked := []string{}
	answer := func(string) (string, bool, time.Duration) { return rows, true, 0 }
	runGhosttyScript = func(_ context.Context, script string, _ time.Duration) (string, bool) {
		mu.Lock()
		asked = append(asked, script)
		f := answer
		mu.Unlock()
		out, ok, took := f(script)
		time.Sleep(took)
		return out, ok
	}
	set := func(f func(string) (string, bool, time.Duration)) { mu.Lock(); answer = f; asked = nil; mu.Unlock() }
	scripts := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, asked...) }
	idle := func() {
		for i := 0; i < 400; i++ {
			tabCache.Lock()
			r := tabCache.reading
			tabCache.Unlock()
			if !r {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("a read never ended")
	}
	age := func(good, done time.Duration) {
		tabCache.Lock()
		if good >= 0 {
			tabCache.goodAt = time.Now().Add(-good)
		}
		tabCache.doneAt = time.Now().Add(-done)
		tabCache.Unlock()
	}
	ctx := context.Background()

	// the first asker waits for the first read: all a window's tabs in one script
	reset()
	tabs := ghosttyTabs(ctx, 2*time.Second)
	if len(tabs) != 2 || tabs[0].Window != "w1" || tabs[0].Index != 1 || !tabs[0].Selected || tabs[0].Name != "one" || tabs[0].Title != "✳ title" || tabs[1].Dir != "/tmp" {
		t.Fatalf("first read: %+v", tabs)
	}
	idle()
	if s := scripts(); len(s) != 1 || s[0] != ghosttyScript {
		t.Fatalf("a good read is one script, all tabs together: %d", len(s))
	}

	// asked again at once: answered from the read, and Ghostty is left alone
	set(answer)
	if tabs = ghosttyTabs(ctx, 0); len(tabs) != 2 || len(scripts()) != 0 {
		t.Fatalf("read again inside the rest: %d tabs, %d scripts", len(tabs), len(scripts()))
	}

	// a slow Ghostty: the asker has the last good read at once, and a second asker starts no second read
	set(func(string) (string, bool, time.Duration) { return rows, true, 300 * time.Millisecond })
	age(10*time.Second, 10*time.Second)
	began := time.Now()
	tabs = ghosttyTabs(ctx, 2*time.Second)
	again := ghosttyTabs(ctx, 2*time.Second)
	if took := time.Since(began); len(tabs) != 2 || len(again) != 2 || took > 150*time.Millisecond {
		t.Fatalf("waited %v for a slow read (%d, %d tabs)", took, len(tabs), len(again))
	}
	idle()
	if n := len(scripts()); n != 1 {
		t.Fatalf("%d reads ran for two askers", n)
	}

	// reads that fail slowly (Ghostty busy past the limit): no second script, and the last good read stands
	set(func(string) (string, bool, time.Duration) { return "", false, 2100 * time.Millisecond })
	age(60*time.Second, 10*time.Second)
	if tabs = ghosttyTabs(ctx, 0); len(tabs) != 2 {
		t.Fatalf("a failing read emptied the tabs: %+v", tabs)
	}
	idle()
	if s := scripts(); len(s) != 1 {
		t.Fatalf("a slow failure ran %d scripts", len(s))
	}

	// a read that fails at once (a script error) is tried tab by tab
	set(func(s string) (string, bool, time.Duration) {
		if s == ghosttyScript {
			return "", false, 0
		}
		return rows, true, 0
	})
	age(60*time.Second, 10*time.Second)
	ghosttyTabs(ctx, 0)
	idle()
	if s := scripts(); len(s) != 2 || s[1] != ghosttyScriptEach {
		t.Fatalf("a script error was not tried tab by tab: %d scripts", len(s))
	}
	tabCache.Lock()
	fresh := time.Since(tabCache.goodAt) < time.Second
	tabCache.Unlock()
	if !fresh {
		t.Fatal("the tab-by-tab read did not count as a good read")
	}

	// no good read for longer than it stands: unknown (nil), never an empty list read as "no tabs"
	set(func(string) (string, bool, time.Duration) { return "", false, 0 })
	age(tabsStand+time.Second, 10*time.Second)
	if tabs = ghosttyTabs(ctx, 0); tabs != nil {
		t.Fatalf("the old list stood past its time: %+v", tabs)
	}
	idle()

	// Ghostty not running (the script answers with nothing): a good read of no tabs
	set(func(string) (string, bool, time.Duration) { return "", true, 0 })
	reset()
	if tabs = ghosttyTabs(ctx, 2*time.Second); tabs == nil || len(tabs) != 0 {
		t.Fatalf("no Ghostty: %+v", tabs)
	}
	idle()
}
