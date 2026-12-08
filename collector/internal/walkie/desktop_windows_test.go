//go:build windows

package walkie

import (
	"context"
	"os"
	"strconv"
	"testing"
)

// Presses WALKIE_KEY (default escape) in the console of process WALKIE_KEY_PID:
// a check by hand against a scratch console, never a working session.
func TestPressKeyLive(t *testing.T) {
	pid, _ := strconv.Atoi(os.Getenv("WALKIE_KEY_PID"))
	if pid == 0 {
		t.Skip("WALKIE_KEY_PID not set")
	}
	k := os.Getenv("WALKIE_KEY")
	if k == "" {
		k = "escape"
	}
	if text := os.Getenv("WALKIE_TYPE"); text != "" {
		if err := TypeText(context.Background(), desktopReq{Text: text, Pid: pid}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := PressKey(context.Background(), desktopReq{Key: k, Pid: pid}); err != nil {
		t.Fatal(err)
	}
}
