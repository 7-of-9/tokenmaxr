//go:build !darwin && !windows

package walkie

import (
	"context"
	"time"
)

// Elsewhere (Linux) an SSH login uses the machine's Claude login itself and
// there is no desktop app to ask.

// ServeDesktop does nothing here.
func ServeDesktop(ctx context.Context, home string, logf func(string, ...any)) {}

func askDesktop(req desktopReq, out any, timeout time.Duration) bool { return false }

func localTabs(ctx context.Context) ([]Tab, error) { return []Tab{}, nil }
