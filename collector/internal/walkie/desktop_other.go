//go:build !darwin && !windows

package walkie

import (
	"context"
	"errors"
	"time"
)

// Elsewhere (Linux) an SSH login uses the machine's Claude login itself and
// there is no desktop app to ask.

// ServeDesktop does nothing here.
func ServeDesktop(ctx context.Context, home string, logf func(string, ...any)) {}

func askDesktop(req desktopReq, out any, timeout time.Duration) bool { return false }

func localTabs(ctx context.Context) ([]Tab, error) { return []Tab{}, nil }

// PressKey has no terminal to press a key in here.
func PressKey(ctx context.Context, req desktopReq) error {
	return errors.New("walkie can't press keys on this machine yet")
}

// TypeText is a Mac's Ghostty only for now: elsewhere the message goes by the relay.
func TypeText(ctx context.Context, req desktopReq) error {
	return errors.New("walkie types into a terminal only on a Mac for now")
}
