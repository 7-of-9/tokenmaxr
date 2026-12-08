package accountusage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/sources/antigravity"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources/gemini"
)

var ErrNoAntigravity = errors.New("Antigravity CLI is not installed")

// AntigravitySnapshot is the normalized JSON saved to
// <collector home>/quota/antigravity-usage.json by RefreshAntigravity and read
// by internal/limits.
type AntigravitySnapshot struct {
	ObservedAt time.Time          `json:"observedAt"`
	Email      string             `json:"email,omitempty"`
	Groups     []AntigravityGroup `json:"groups"`
}

type AntigravityGroup struct {
	Name    string              `json:"name"`
	Buckets []AntigravityBucket `json:"buckets"`
}

type AntigravityBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window"`
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         string  `json:"resetTime,omitempty"`
}

// RefreshAntigravity invokes `agy usage --json` (read-only, no prompt sent,
// hidden on Windows, stderr discarded) and writes a normalized snapshot to
// outPath.
func RefreshAntigravity(ctx context.Context, userHome, workDir, outPath string, now time.Time) error {
	exe := findAntigravity(userHome)
	if exe == "" {
		return ErrNoAntigravity
	}
	if workDir != "" {
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			return errors.New("could not prepare the Antigravity quota reader")
		}
	}
	cmd := exec.CommandContext(ctx, exe, "usage", "--json")
	if workDir != "" {
		cmd.Dir = workDir
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	hideCommand(cmd)
	if err := cmd.Run(); err != nil {
		return errors.New("Antigravity quota read failed")
	}
	email := antigravityEmail(userHome)
	snap, err := ParseAntigravityUsage(stdout.Bytes(), email, now)
	if err != nil {
		return err
	}
	body, err := json.Marshal(snap)
	if err != nil {
		return errors.New("Antigravity quota reading could not be encoded")
	}
	return writeAtomic(outPath, append(body, '\n'))
}

// ParseAntigravityUsage decodes the JSON output of `agy usage --json` into an
// AntigravitySnapshot.
func ParseAntigravityUsage(raw []byte, email string, now time.Time) (AntigravitySnapshot, error) {
	// Skip any non-JSON status prefix before the opening '{'.
	if idx := bytes.IndexByte(raw, '{'); idx > 0 {
		raw = raw[idx:]
	}
	var resp struct {
		Status  string `json:"status"`
		Command *struct {
			Name string `json:"name"`
			Data *struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID                string   `json:"id"`
						Name              string   `json:"name"`
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return AntigravitySnapshot{}, errors.New("Antigravity quota read returned invalid JSON")
	}
	if resp.Status != "" && !strings.EqualFold(resp.Status, "SUCCESS") {
		return AntigravitySnapshot{}, fmt.Errorf("Antigravity quota read status %s", resp.Status)
	}
	if resp.Command == nil || resp.Command.Data == nil || len(resp.Command.Data.Groups) == 0 {
		return AntigravitySnapshot{}, errors.New("Antigravity quota read returned no quota groups")
	}
	snap := AntigravitySnapshot{
		ObservedAt: now.UTC().Truncate(time.Second),
		Email:      strings.TrimSpace(email),
	}
	for _, g := range resp.Command.Data.Groups {
		ag := AntigravityGroup{Name: strings.TrimSpace(g.Name)}
		for _, b := range g.Buckets {
			if b.RemainingFraction == nil {
				continue
			}
			ag.Buckets = append(ag.Buckets, AntigravityBucket{
				ID:                strings.TrimSpace(b.ID),
				Name:              strings.TrimSpace(b.Name),
				Window:            strings.TrimSpace(b.Window),
				RemainingFraction: *b.RemainingFraction,
				ResetTime:         strings.TrimSpace(b.ResetTime),
			})
		}
		if len(ag.Buckets) > 0 {
			snap.Groups = append(snap.Groups, ag)
		}
	}
	if len(snap.Groups) == 0 {
		return AntigravitySnapshot{}, errors.New("Antigravity quota read returned no buckets")
	}
	return snap, nil
}

func antigravityEmail(userHome string) string {
	if _, label, ok := antigravity.Account(userHome); ok && strings.Contains(label, "@") {
		return label
	}
	if _, label, ok := gemini.Account(userHome); ok && strings.Contains(label, "@") {
		return label
	}
	return ""
}

func findAntigravity(home string) string {
	var candidates []string
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("agy.exe"); err == nil {
			candidates = append(candidates, p)
		}
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			candidates = append(candidates, filepath.Join(local, "agy", "bin", "agy.exe"))
		}
		candidates = append(candidates,
			filepath.Join(home, "AppData", "Local", "agy", "bin", "agy.exe"),
			filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy.exe"),
			filepath.Join(home, ".local", "bin", "agy.exe"),
		)
	} else {
		if p, err := exec.LookPath("agy"); err == nil {
			candidates = append(candidates, p)
		}
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "agy"),
			filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy"),
			"/opt/homebrew/bin/agy",
			"/usr/local/bin/agy",
		)
	}
	return firstFile(candidates)
}
