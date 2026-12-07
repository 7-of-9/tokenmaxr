//go:build darwin

package dictation

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// OnBattery reports whether the machine runs on its battery now (pmset).
func OnBattery() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/pmset", "-g", "batt").Output()
	return err == nil && strings.Contains(string(out), "'Battery Power'")
}
