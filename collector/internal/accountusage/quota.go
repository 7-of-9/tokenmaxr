package accountusage

// Fresh quota readings through the installed, already signed-in clients.
// Each client fetches from its provider with its own credentials: the
// collector never reads a token or calls a provider API itself, and sends no
// prompt (no model request is made).
//
//   - Claude Code: `claude -p` in stream-json mode, control requests
//     `initialize` then `get_usage` only. Claude Code refreshes its own
//     ~/.claude.json cachedUsageUtilization, which internal/limits reads.
//   - Grok: `grok agent stdio` (ACP), `initialize` then `_x.ai/billing`. Grok
//     records the fresh billing config in ~/.grok/logs/unified.jsonl, which
//     internal/limits reads.
//   - Codex: `codex app-server`, `initialize` then `account/rateLimits/read`.
//     The app server only returns the meter, so it is written in Codex's own
//     rollout format to a collector-owned file that internal/limits also reads.
//     The same answer counts the account's unused limit resets ("banked
//     resets"); once an hour, and whenever the count changes, it is asked for
//     their details too, for the first expiry.
//
// Provider stderr and RPC error bodies are discarded: they can contain
// account details.

import (
	"bufio"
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
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accounts"
)

var (
	ErrNoClaude = errors.New("Claude Code is not installed")
	ErrNoGrok   = errors.New("Grok is not installed")
)

type lineSession struct {
	enc   *json.Encoder
	lines chan []byte
	stop  func()
}

func startLines(ctx context.Context, cmd *exec.Cmd, what string) (*lineSession, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("could not open %s", what)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, fmt.Errorf("could not open %s", what)
	}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	hideCommand(cmd)
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, fmt.Errorf("could not start %s", what)
	}
	readCtx, cancel := context.WithCancel(ctx)
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			line := append([]byte(nil), scanner.Bytes()...)
			select {
			case lines <- line:
			case <-readCtx.Done():
				// Keep draining so a client finishing up never blocks on stdout.
			}
		}
	}()
	return &lineSession{
		enc:   json.NewEncoder(stdin),
		lines: lines,
		// End of input lets the client exit on its own and finish writing
		// the refreshed meter (Claude Code saves ~/.claude.json after it
		// answers); it is killed only if it has not exited within exitGrace.
		stop: func() {
			cancel()
			stdin.Close()
			exited := make(chan struct{})
			go func() { cmd.Wait(); close(exited) }()
			select {
			case <-exited:
			case <-time.After(exitGrace):
				cmd.Process.Kill()
				<-exited
			}
		},
	}, nil
}

// exitGrace is how long a client may take to exit after end of input.
const exitGrace = 3 * time.Second

// await returns the first output line that match accepts.
func (s *lineSession) await(ctx context.Context, what string, match func([]byte) bool) ([]byte, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%s timed out", what)
		case line, ok := <-s.lines:
			if !ok {
				return nil, fmt.Errorf("%s closed early", what)
			}
			if match(line) {
				return line, nil
			}
		}
	}
}

// rpc sends one JSON-RPC request and waits for its response. jsonrpc2 adds
// the "jsonrpc":"2.0" member that ACP (Grok) requires; Codex's app server
// uses the bare form.
func (s *lineSession) rpc(ctx context.Context, what string, jsonrpc2 bool, id int, method string, params any) (json.RawMessage, error) {
	req := map[string]any{"id": id, "method": method, "params": params}
	if jsonrpc2 {
		req["jsonrpc"] = "2.0"
	}
	if err := s.enc.Encode(req); err != nil {
		return nil, fmt.Errorf("%s stopped", what)
	}
	line, err := s.await(ctx, what, func(l []byte) bool {
		var r struct {
			ID *int `json:"id"`
		}
		return json.Unmarshal(l, &r) == nil && r.ID != nil && *r.ID == id
	})
	if err != nil {
		return nil, err
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &r) != nil {
		return nil, fmt.Errorf("%s returned an unreadable response", what)
	}
	if r.Error != nil {
		return nil, fmt.Errorf("%s unavailable (RPC %d)", what, r.Error.Code)
	}
	return r.Result, nil
}

// ErrNoClaudeUsage: Claude Code answered, but with no plan usage (an API-key
// login, or Claude could not say at the moment).
var ErrNoClaudeUsage = errors.New("Claude Code had no plan usage to report")

// ClaudeReading is the collector-owned file RefreshClaude writes: Claude
// Code's own get_usage answer (the meters /usage and /status show, with their
// one-decimal figures), and the account and organisation ~/.claude.json named
// both before and after the call. internal/limits reads it. Unlike Claude
// Code's cache in ~/.claude.json, which every running Claude Code session
// rewrites, nothing else writes this file, so a session still holding an
// account the machine has since signed out of can never put its meters under
// the account now signed in.
type ClaudeReading struct {
	Schema      int             `json:"schema"`
	FetchedAtMs int64           `json:"fetchedAtMs"`
	AccountUUID string          `json:"accountUuid"`
	OrgUUID     string          `json:"organizationUuid,omitempty"`
	Utilization json.RawMessage `json:"utilization"`
}

// claudeLoginIDs is the account and organisation ~/.claude.json names ("" if
// none).
func claudeLoginIDs(userHome string) (acct, org string) {
	b, err := os.ReadFile(filepath.Join(userHome, ".claude.json"))
	if err != nil {
		return "", ""
	}
	var f struct {
		OAuth *struct {
			AccountUUID string `json:"accountUuid"`
			OrgUUID     string `json:"organizationUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(b, &f) != nil || f.OAuth == nil {
		return "", ""
	}
	return f.OAuth.AccountUUID, f.OAuth.OrgUUID
}

// RefreshClaude asks Claude Code for its usage meters, as /usage does, and
// writes its answer to out (ClaudeReading). Claude Code also refreshes its own
// ~/.claude.json cache. It runs with no user settings (so no hooks), no MCP
// servers and no saved session, in a neutral working directory, and sends
// control requests only. The answer is kept only when the same account was
// signed in before and after the call.
func RefreshClaude(ctx context.Context, userHome, workDir, out string, now func() time.Time) error {
	exe := findClaude(userHome)
	if exe == "" {
		return ErrNoClaude
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return errors.New("could not prepare the Claude quota reader")
	}
	acct, org := claudeLoginIDs(userHome)
	cmd := exec.CommandContext(ctx, exe, "-p",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--setting-sources", "local", "--strict-mcp-config")
	cmd.Dir = workDir
	const what = "Claude quota read"
	s, err := startLines(ctx, cmd, what)
	if err != nil {
		return err
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			s.stop()
		}
	}
	defer stop()
	control := func(id string, request map[string]any) ([]byte, error) {
		if err := s.enc.Encode(map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
			return nil, fmt.Errorf("%s stopped", what)
		}
		line, err := s.await(ctx, what, func(l []byte) bool {
			var m struct {
				Type     string `json:"type"`
				Response struct {
					RequestID string `json:"request_id"`
				} `json:"response"`
			}
			return json.Unmarshal(l, &m) == nil && m.Type == "control_response" && m.Response.RequestID == id
		})
		if err != nil {
			return nil, err
		}
		var m struct {
			Response struct {
				Subtype string `json:"subtype"`
			} `json:"response"`
		}
		if json.Unmarshal(line, &m) != nil || m.Response.Subtype != "success" {
			return nil, fmt.Errorf("%s was refused", what)
		}
		return line, nil
	}
	if _, err := control("d0m1-init", map[string]any{"subtype": "initialize"}); err != nil {
		return err
	}
	line, err := control("d0m1-usage", map[string]any{"subtype": "get_usage", "skip_behaviors": true})
	if err != nil {
		return err
	}
	reading, err := claudeReadingOf(line, acct, org, now())
	// Claude Code saves its own cache as it exits; the login is compared
	// once it has.
	stop()
	if err != nil || acct == "" || out == "" {
		return err
	}
	if a2, o2 := claudeLoginIDs(userHome); a2 != acct || o2 != org {
		// Signed in to another account or organisation meanwhile: whose
		// meters these are is not known.
		return nil
	}
	body, err := json.Marshal(reading)
	if err != nil {
		return fmt.Errorf("%s could not be encoded", what)
	}
	if writeAtomic(out, append(body, '\n')) != nil {
		return errors.New("could not write the Claude quota reading")
	}
	return nil
}

// claudeReadingOf is the reading in Claude Code's get_usage control response
// line, as account acct in organisation org read it at at.
func claudeReadingOf(line []byte, acct, org string, at time.Time) (ClaudeReading, error) {
	var m struct {
		Response struct {
			Response struct {
				Available  bool            `json:"rate_limits_available"`
				RateLimits json.RawMessage `json:"rate_limits"`
			} `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal(line, &m) != nil {
		return ClaudeReading{}, errors.New("Claude quota read returned an unreadable response")
	}
	r := m.Response.Response
	if !r.Available || len(r.RateLimits) == 0 || r.RateLimits[0] != '{' {
		return ClaudeReading{}, ErrNoClaudeUsage
	}
	return ClaudeReading{Schema: 1, FetchedAtMs: at.UnixMilli(), AccountUUID: acct, OrgUUID: org, Utilization: r.RateLimits}, nil
}

// RefreshGrok asks Grok's agent for its billing config, which Grok records
// in its own log. No session is created and no prompt is sent.
func RefreshGrok(ctx context.Context, userHome, workDir string) error {
	exe := findGrok(userHome)
	if exe == "" {
		return ErrNoGrok
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return errors.New("could not prepare the Grok quota reader")
	}
	cmd := exec.CommandContext(ctx, exe, "agent", "stdio")
	cmd.Dir = workDir
	const what = "Grok quota read"
	s, err := startLines(ctx, cmd, what)
	if err != nil {
		return err
	}
	defer s.stop()
	if _, err := s.rpc(ctx, what, true, 1, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
	}); err != nil {
		return err
	}
	result, err := s.rpc(ctx, what, true, 2, "_x.ai/billing", map[string]any{})
	if err != nil {
		return err
	}
	var r struct {
		Config json.RawMessage `json:"config"`
	}
	if json.Unmarshal(result, &r) != nil || len(r.Config) == 0 || string(r.Config) == "null" {
		return fmt.Errorf("%s returned no billing config", what)
	}
	return nil
}

// RefreshCodex reads Codex's current rate limits through its app server and
// writes them to outPath as a two-line Codex rollout (session_meta, then a
// token_count with rate_limits), stamped now.
func RefreshCodex(ctx context.Context, userHome, codexHome, outPath string, now time.Time) error {
	before, ok := accounts.CodexAccount(codexHome)
	if !ok {
		return ErrNoAccount
	}
	exe := findCodex(userHome)
	if exe == "" {
		return ErrNoClient
	}
	cmd := exec.CommandContext(ctx, exe, "app-server", "--stdio", "-c", "analytics.enabled=false")
	cmd.Env = withEnv(os.Environ(), "CODEX_HOME", codexHome)
	cmd.Dir = codexHome
	const what = "Codex quota read"
	s, err := startLines(ctx, cmd, what)
	if err != nil {
		return err
	}
	defer s.stop()
	if _, err := s.rpc(ctx, what, false, 1, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "d0m1_collector", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true, "explicitGatewayOauth": true},
	}); err != nil {
		return err
	}
	if err := s.enc.Encode(map[string]string{"method": "initialized"}); err != nil {
		return fmt.Errorf("%s stopped", what)
	}
	// The reset details are a separate lookup on Codex's side: asked for once
	// an hour (owner direction 2026-12-03), and again when the count moves.
	prev := readCodexResets(outPath, before.NativeID)
	details := prev == nil || prev.DetailsAt == 0 || now.Sub(time.Unix(prev.DetailsAt, 0)) >= CodexResetDetailsEvery || prev.DetailsAt > now.Unix()
	raw, err := s.rpc(ctx, what, false, 2, "account/rateLimits/read", map[string]any{"excludeResetCreditDetails": !details})
	if err != nil {
		return err
	}
	if n, known := codexResetCount(raw); !details && known && n != prev.Available {
		if again, err := s.rpc(ctx, what, false, 3, "account/rateLimits/read", map[string]any{"excludeResetCreditDetails": false}); err == nil {
			raw = again
		}
	}
	var identity struct {
		AccountID string `json:"accountId"`
	}
	after, ok := accounts.CodexAccount(codexHome)
	if json.Unmarshal(raw, &identity) != nil || !ok || before.NativeID != after.NativeID || identity.AccountID != before.NativeID {
		return errors.New("Codex quota account changed or did not match the response; retrying later")
	}
	body, err := CodexRollout(raw, now, prev)
	if err != nil {
		return err
	}
	return writeAtomic(outPath, body)
}

// CodexResetDetailsEvery is how often the unused resets' details (their
// expiry) are asked for; the count itself comes with every reading.
const CodexResetDetailsEvery = time.Hour

// CodexResets is what the collector-owned rollout says about the account's
// unused limit resets, under rate_limits.reset_credits.
type CodexResets struct {
	Available int `json:"available"`
	// FirstExpiresAt is when the first available reset expires, in Unix
	// seconds; 0 when none expires or the details are not known.
	FirstExpiresAt int64 `json:"first_expires_at,omitempty"`
	// Title is Codex's own name for them when they all share one ("Full reset").
	Title string `json:"title,omitempty"`
	// DetailsAt is when the details were last read, in Unix seconds.
	DetailsAt int64 `json:"details_at,omitempty"`
}

type codexResetCredits struct {
	AvailableCount *int `json:"availableCount"`
	// Credits is null when only the count was asked for.
	Credits *[]struct {
		Status    string  `json:"status"`
		ExpiresAt *int64  `json:"expiresAt"`
		Title     *string `json:"title"`
	} `json:"credits"`
}

func codexResetSummary(raw json.RawMessage) *codexResetCredits {
	var r struct {
		Credits *codexResetCredits `json:"rateLimitResetCredits"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Credits == nil || r.Credits.AvailableCount == nil || *r.Credits.AvailableCount < 0 {
		return nil
	}
	return r.Credits
}

func codexResetCount(raw json.RawMessage) (int, bool) {
	if c := codexResetSummary(raw); c != nil {
		return *c.AvailableCount, true
	}
	return 0, false
}

// codexResets reads the unused resets out of an account/rateLimits/read
// result. Without details in the answer, the last known ones (prev, same
// account) stand while the count is unchanged. Nil when this Codex does not
// report resets at all.
func codexResets(raw json.RawMessage, now time.Time, prev *CodexResets) *CodexResets {
	c := codexResetSummary(raw)
	if c == nil {
		return nil
	}
	out := &CodexResets{Available: *c.AvailableCount}
	if out.Available > 999 {
		out.Available = 999
	}
	if c.Credits == nil {
		if prev != nil && prev.Available == out.Available {
			out.FirstExpiresAt, out.Title, out.DetailsAt = prev.FirstExpiresAt, prev.Title, prev.DetailsAt
		}
		return out
	}
	out.DetailsAt = now.Unix()
	titles := map[string]bool{}
	for _, credit := range *c.Credits {
		if credit.Status != "available" {
			continue
		}
		if credit.ExpiresAt != nil && *credit.ExpiresAt > 0 && (out.FirstExpiresAt == 0 || *credit.ExpiresAt < out.FirstExpiresAt) {
			out.FirstExpiresAt = *credit.ExpiresAt
		}
		if credit.Title != nil {
			titles[*credit.Title] = true
		}
	}
	if len(titles) == 1 {
		for title := range titles {
			if len(title) <= 40 {
				out.Title = title
			}
		}
	}
	return out
}

// readCodexResets returns what the last collector-owned reading at path said
// about account's resets; nil when there is none, or it was another account's.
func readCodexResets(path, account string) *CodexResets {
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 1<<20 {
		return nil
	}
	var creator string
	var found *CodexResets
	for _, line := range bytes.Split(b, []byte("\n")) {
		var l struct {
			Type    string `json:"type"`
			Payload struct {
				CreatorAccountID string `json:"creator_account_id"`
				RateLimits       *struct {
					Resets *CodexResets `json:"reset_credits"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if l.Type == "session_meta" {
			creator = l.Payload.CreatorAccountID
		}
		if l.Payload.RateLimits != nil && l.Payload.RateLimits.Resets != nil {
			found = l.Payload.RateLimits.Resets
		}
	}
	if account == "" || creator != account {
		return nil
	}
	return found
}

type codexAppWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins *int    `json:"windowDurationMins"`
	ResetsAt           *int64  `json:"resetsAt"`
}

type rolloutWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at,omitempty"`
}

func toRolloutWindow(w *codexAppWindow) *rolloutWindow {
	if w == nil || w.WindowDurationMins == nil || *w.WindowDurationMins <= 0 {
		return nil
	}
	out := &rolloutWindow{UsedPercent: w.UsedPercent, WindowMinutes: *w.WindowDurationMins}
	if w.ResetsAt != nil {
		out.ResetsAt = *w.ResetsAt
	}
	return out
}

// CodexRollout converts an account/rateLimits/read result into rollout lines.
// Only this collector-owned file's creator_account_id identifies the quota
// account; a real session file's creator identifies the original thread owner.
// prev is what the last reading said about the same account's unused resets
// (nil when unknown): see codexResets.
func CodexRollout(raw json.RawMessage, now time.Time, prev *CodexResets) ([]byte, error) {
	var r struct {
		AccountID  *string `json:"accountId"`
		RateLimits *struct {
			LimitID   *string         `json:"limitId"`
			LimitName *string         `json:"limitName"`
			PlanType  *string         `json:"planType"`
			Primary   *codexAppWindow `json:"primary"`
			Secondary *codexAppWindow `json:"secondary"`
		} `json:"rateLimits"`
	}
	if json.Unmarshal(raw, &r) != nil || r.RateLimits == nil {
		return nil, errors.New("Codex quota read returned no rate limits")
	}
	if r.AccountID == nil || *r.AccountID == "" {
		return nil, errors.New("Codex quota read returned no account identity")
	}
	primary, secondary := toRolloutWindow(r.RateLimits.Primary), toRolloutWindow(r.RateLimits.Secondary)
	if primary == nil && secondary == nil {
		return nil, errors.New("Codex quota read returned no rate-limit window")
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	meta := map[string]any{"timestamp": ts, "type": "session_meta", "payload": map[string]any{
		"id": "collector-quota", "creator_account_id": r.AccountID,
	}}
	rates := map[string]any{
		"limit_id": r.RateLimits.LimitID, "limit_name": r.RateLimits.LimitName, "plan_type": r.RateLimits.PlanType,
		"primary": primary, "secondary": secondary,
	}
	if resets := codexResets(raw, now, prev); resets != nil {
		rates["reset_credits"] = resets
	}
	count := map[string]any{"timestamp": ts, "type": "event_msg", "payload": map[string]any{
		"type": "token_count", "rate_limits": rates,
	}}
	var out []byte
	for _, line := range []any{meta, count} {
		b, err := json.Marshal(line)
		if err != nil {
			return nil, errors.New("Codex quota reading could not be encoded")
		}
		out = append(append(out, b...), '\n')
	}
	return out, nil
}

func writeAtomic(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.New("could not write the Codex quota reading")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return errors.New("could not write the Codex quota reading")
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return errors.New("could not write the Codex quota reading")
	}
	return nil
}

// findClaude prefers the native executable over npm's .cmd shim, for reliable
// hidden startup and timeout cancellation (see findCodex).
func findClaude(home string) string {
	var candidates []string
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("claude.exe"); err == nil {
			candidates = append(candidates, p)
		}
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "claude.exe"),
			filepath.Join(home, "AppData", "Roaming", "npm", "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe"),
		)
	} else {
		if p, err := exec.LookPath("claude"); err == nil {
			candidates = append(candidates, p)
		}
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "claude"),
			filepath.Join(home, ".claude", "local", "claude"),
			"/opt/homebrew/bin/claude", "/usr/local/bin/claude",
		)
	}
	return firstFile(candidates)
}

func findGrok(home string) string {
	name := "grok"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	candidates := []string{filepath.Join(home, ".grok", "bin", name)}
	if p, err := exec.LookPath(name); err == nil {
		candidates = append(candidates, p)
	}
	return firstFile(candidates)
}

func firstFile(candidates []string) string {
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}
