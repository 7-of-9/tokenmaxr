//go:build !darwin

package walkie

import (
	"context"
	"time"
)

// Elsewhere an SSH login uses the machine's Claude login itself (Windows,
// Linux): nothing to ask the app.

type desktopReq struct {
	Op   string `json:"op"`
	Name string `json:"name,omitempty"`
	Mode string `json:"mode,omitempty"`
	Text string `json:"text,omitempty"`
}

// Tab is a terminal tab (only read on a Mac).
type Tab struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Dir   string `json:"dir"`
}

// ServeDesktop does nothing here.
func ServeDesktop(ctx context.Context, home string, logf func(string, ...any)) {}

func askDesktop(req desktopReq, out any, timeout time.Duration) bool { return false }
