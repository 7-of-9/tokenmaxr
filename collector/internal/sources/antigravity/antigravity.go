// Package antigravity reads Google Antigravity (CLI `agy`, IDE, and
// Antigravity 2.0 desktop app) conversation transcripts under
// ~/.gemini/antigravity-cli/brain/<conversationId>/.system_generated/logs/transcript.jsonl
// and ~/.gemini/antigravity/brain/<conversationId>/.system_generated/logs/transcript.jsonl.
// See docs/agents/SPEC.md "Antigravity".
//
// Transcripts are append-only JSONL, read incrementally with byte-offset
// cursors. PLANNER_RESPONSE lines carry disjoint input_tokens,
// cache_read_tokens and output_tokens; USER_INPUT lines become activity and
// prompt records, paired with the model of the next PLANNER_RESPONSE.
package antigravity

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/7-of-9/tokenmaxr/collector/internal/fsx"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources/jsonl"
)

const (
	pv = 1

	// ProviderName and SourceName are the wire ids (SPEC "Providers").
	ProviderName = model.ProviderGoogle
	SourceName   = model.SourceAntigravity

	// pendingTimeout is how long a USER_INPUT waits for the next
	// PLANNER_RESPONSE (which names its model) before flushing with "".
	pendingTimeout = 10 * time.Minute

	busyWait = 5 * time.Second
)

// now is replaced in tests.
var now = time.Now

// Source reads Antigravity transcripts for one home.
type Source struct {
	// workspaces maps conversationId -> workspace folder (from
	// conversation_summaries.db and history.jsonl).
	workspaces map[string]string
	// authEvents holds timestamped applyAuthResult observations from
	// Antigravity's own cli.log, sorted oldest-first, so Antigravity events
	// attribute to Antigravity's account even if Gemini CLI uses another.
	authEvents []AuthEvent
}

// New returns the Antigravity source.
func New() sources.Source { return &Source{} }

func (*Source) Name() string     { return SourceName }
func (*Source) Provider() string { return ProviderName }
func (*Source) PV() int          { return pv }

// Dirs returns the Antigravity data directories under home: CLI first, then
// IDE / Antigravity 2.0 desktop app.
func Dirs(home string) []string {
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity"),
	}
}

// Prepare loads conversationId -> workspace mappings from each Antigravity
// directory's conversation_summaries.db (read-only) and history.jsonl, plus
// Antigravity's own applyAuthResult timeline from cli.log.
func (s *Source) Prepare(env *sources.Env) error {
	s.workspaces = map[string]string{}
	s.authEvents = nil
	if env == nil || env.Home == "" {
		return nil
	}
	for _, dir := range Dirs(env.Home) {
		loadSummariesWorkspaces(filepath.Join(dir, "conversation_summaries.db"), s.workspaces)
		loadHistoryWorkspaces(filepath.Join(dir, "history.jsonl"), s.workspaces)
	}
	for _, p := range LogFiles(env.Home) {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if evs, err := ParseAuthLog(p, st.ModTime()); err == nil {
			s.authEvents = append(s.authEvents, evs...)
		}
	}
	slices.SortStableFunc(s.authEvents, func(a, b AuthEvent) int { return a.TS.Compare(b.TS) })
	return nil
}

// authHint returns Antigravity's own account hint at ts: the latest
// applyAuthResult at or before ts, or the sole account seen in cli.log.
func (s *Source) authHint(env *sources.Env, ts time.Time) sources.Hint {
	if len(s.authEvents) == 0 {
		return sources.Hint{}
	}
	var best *AuthEvent
	for i := range s.authEvents {
		if !s.authEvents[i].TS.After(ts) {
			best = &s.authEvents[i]
		}
	}
	if best != nil {
		return jsonl.HintFor(env, ProviderName, sources.HintAccount, best.Email, best.TS)
	}
	// If every applyAuthResult in cli.log names the same single account, it
	// also covers turns from earlier in the same session before a restart log.
	first := s.authEvents[0].Email
	for _, ev := range s.authEvents[1:] {
		if ev.Email != first {
			return sources.Hint{}
		}
	}
	return jsonl.HintFor(env, ProviderName, sources.HintAccount, first, ts)
}

// Files lists every brain/<conversationId>/.system_generated/logs/transcript.jsonl
// across both CLI and IDE/App directories.
func (*Source) Files(env *sources.Env) ([]string, error) {
	if env == nil || env.Home == "" {
		return nil, nil
	}
	var out []string
	for _, dir := range Dirs(env.Home) {
		brain := filepath.Join(dir, "brain")
		ents, err := os.ReadDir(brain)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(brain, e.Name(), ".system_generated", "logs", "transcript.jsonl")
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// --- transcript line shape ---

type transcriptLine struct {
	StepIndex       int    `json:"step_index"`
	Type            string `json:"type"`
	Status          string `json:"status"`
	CreatedAt       string `json:"created_at"`
	Content         string `json:"content"`
	Model           string `json:"model"`
	InputTokens     int64  `json:"input_tokens"`
	CacheReadTokens int64  `json:"cache_read_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
}

type pendingInput struct {
	NativeKey string    `json:"k"`
	TS        time.Time `json:"ts"`
	Text      string    `json:"text,omitempty"`
}

type carry struct {
	HasUsage bool           `json:"u,omitempty"`
	Pending  []pendingInput `json:"p,omitempty"`
}

// Parse reads a transcript.jsonl incrementally from cur.Offset.
func (s *Source) Parse(env *sources.Env, path string, cur sources.Cursor) (sources.Batch, sources.Cursor, error) {
	r, err := jsonl.Open(path, cur.Offset)
	if err != nil {
		return sources.Batch{}, cur, err
	}
	defer r.Close()

	var c carry
	if len(cur.Carry) > 0 {
		_ = json.Unmarshal(cur.Carry, &c)
	}

	convID := convIDFromPath(path)
	e := &jsonl.Emitter{
		Env:      env,
		Provider: ProviderName,
		Source:   SourceName,
		PV:       pv,
		TSQ:      "event",
		Dir:      s.workspaces[convID],
	}

	flushPending := func(modelName string, hasUsage bool) {
		for _, p := range c.Pending {
			e.Hint = s.authHint(env, p.TS)
			e.Activity(p.NativeKey, p.TS, convID, hasUsage)
			if e.Prompts() && p.Text != "" {
				rec := e.Prompt(p.NativeKey, p.TS, convID, e.Dir, p.Text)
				rec.Model = modelName
				e.Emit(rec)
			}
		}
		c.Pending = nil
	}

	for {
		raw, ok, err := r.Next()
		if err != nil {
			return sources.Batch{}, cur, err
		}
		if !ok {
			break
		}
		if len(raw) == 0 {
			continue
		}
		var ln transcriptLine
		if !jsonl.Decode(raw, &ln) {
			continue
		}
		ts, ok := jsonl.ParseTime(ln.CreatedAt)
		if !ok {
			continue
		}
		key := convID + ":" + strconv.Itoa(ln.StepIndex)
		switch ln.Type {
		case "PLANNER_RESPONSE":
			hasToks := ln.InputTokens > 0 || ln.CacheReadTokens > 0 || ln.OutputTokens > 0
			if hasToks {
				c.HasUsage = true
			}
			if len(c.Pending) > 0 && (ln.Model != "" || hasToks) {
				flushPending(ln.Model, c.HasUsage)
			}
			if !hasToks {
				continue
			}
			// Antigravity reports input_tokens (uncached) and cache_read_tokens
			// as already disjoint buckets (verified across consecutive steps).
			e.Hint = s.authHint(env, ts)
			e.Usage(key, ts, convID, ln.Model, model.Tokens{
				In:     max(0, ln.InputTokens),
				CacheR: max(0, ln.CacheReadTokens),
				Out:    max(0, ln.OutputTokens),
				Calls:  1,
			})
		case "USER_INPUT":
			text := strings.TrimSpace(ln.Content)
			if text == "" {
				continue
			}
			c.Pending = append(c.Pending, pendingInput{
				NativeKey: key,
				TS:        ts,
				Text:      text,
			})
		}
	}

	// Flush pending prompts that have waited longer than pendingTimeout so a
	// user prompt with no reply is still recorded.
	if len(c.Pending) > 0 {
		cutoff := now().Add(-pendingTimeout)
		var keep []pendingInput
		for _, p := range c.Pending {
			if p.TS.Before(cutoff) {
				e.Hint = s.authHint(env, p.TS)
				e.Activity(p.NativeKey, p.TS, convID, c.HasUsage)
				if e.Prompts() && p.Text != "" {
					rec := e.Prompt(p.NativeKey, p.TS, convID, e.Dir, p.Text)
					e.Emit(rec)
				}
			} else {
				keep = append(keep, p)
			}
		}
		c.Pending = keep
	}

	next := cur
	next.Offset = r.Offset()
	if len(c.Pending) > 0 || c.HasUsage {
		next.Carry, _ = json.Marshal(c)
	} else {
		next.Carry = nil
	}
	return e.Batch, next, nil
}

// convIDFromPath extracts <conversationId> from
// .../<appDir>/brain/<conversationId>/.system_generated/logs/transcript.jsonl.
func convIDFromPath(path string) string {
	// logs -> .system_generated -> <conversationId>
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

// --- workspace resolution ---

func loadSummariesWorkspaces(dbPath string, out map[string]string) {
	if _, err := os.Stat(dbPath); err != nil {
		return
	}
	db, err := openRO(dbPath)
	if err != nil {
		return
	}
	defer db.Close()

	rows, err := db.Query(`SELECT conversation_id, workspace_uris, parent_conversation_id FROM conversation_summaries`)
	if err != nil {
		return
	}
	defer rows.Close()

	parents := map[string]string{}
	for rows.Next() {
		var id, uris, parent string
		if rows.Scan(&id, &uris, &parent) != nil || id == "" {
			continue
		}
		if ws := firstWorkspaceURI(uris); ws != "" {
			out[id] = ws
		}
		if parent != "" {
			parents[id] = parent
		}
	}
	// Subagent conversations inherit their parent's workspace when they have
	// none of their own. Bound depth to avoid any cycle.
	for id := range parents {
		if out[id] != "" {
			continue
		}
		cur := id
		for step := 0; step < 16; step++ {
			p := parents[cur]
			if p == "" {
				break
			}
			if ws := out[p]; ws != "" {
				out[id] = ws
				break
			}
			cur = p
		}
	}
}

func firstWorkspaceURI(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var list []string
	if json.Unmarshal([]byte(raw), &list) != nil {
		return ""
	}
	for _, item := range list {
		if ws := uriToPath(item); ws != "" {
			return ws
		}
	}
	return ""
}

func uriToPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) > 7 && strings.EqualFold(s[:7], "file://") {
		u, err := url.Parse(s)
		if err != nil {
			return s
		}
		p := u.Path
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		return filepath.FromSlash(p)
	}
	return s
}

func loadHistoryWorkspaces(path string, out map[string]string) {
	r, err := jsonl.Open(path, 0)
	if err != nil {
		return
	}
	defer r.Close()
	for {
		raw, ok, err := r.Next()
		if err != nil || !ok {
			break
		}
		var row struct {
			ConversationID string `json:"conversationId"`
			Workspace      string `json:"workspace"`
		}
		if !jsonl.Decode(raw, &row) || row.ConversationID == "" || row.Workspace == "" {
			continue
		}
		if out[row.ConversationID] == "" {
			out[row.ConversationID] = uriToPath(row.Workspace)
		}
	}
}

func openRO(path string) (*sql.DB, error) {
	u := url.URL{Path: filepath.ToSlash(path)}
	dsn := "file:" + u.EscapedPath() + "?mode=ro&_pragma=busy_timeout(" +
		fmt.Sprint(busyWait.Milliseconds()) + ")&_pragma=query_only(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err == nil {
		return db, nil
	}
	db.Close()
	// Fallback to immutable read only when no live -wal exists.
	if _, werr := os.Stat(path + "-wal"); werr == nil {
		return nil, os.ErrPermission
	}
	db, err = sql.Open("sqlite", dsn+"&immutable=1")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// --- account identity (privacy-preserving: log email only, never tokens) ---

// applyAuthRe matches Antigravity's glog auth line:
// I1208 07:21:40.466114       1 server_oauth.go:221] applyAuthResult: email=user@example.com, ...
var applyAuthRe = regexp.MustCompile(`^[IWEF](\d{2})(\d{2}) (\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?.*applyAuthResult:\s+email=([^\s,]+)`)

// AuthEvent is one timestamped sign-in observation from Antigravity's cli.log.
type AuthEvent struct {
	Email string
	TS    time.Time
}

// LogFiles returns the Antigravity cli.log paths for home that exist.
func LogFiles(home string) []string {
	var out []string
	for _, dir := range Dirs(home) {
		p := filepath.Join(dir, "cli.log")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			out = append(out, p)
		}
	}
	return out
}

// ParseAuthLog extracts only timestamped applyAuthResult email lines from a
// cli.log file. Tokens and conversation data are never retained.
func ParseAuthLog(path string, refTime time.Time) ([]AuthEvent, error) {
	f, err := fsx.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if refTime.IsZero() {
		if st, err := f.Stat(); err == nil {
			refTime = st.ModTime()
		} else {
			refTime = time.Now()
		}
	}
	var out []AuthEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, "applyAuthResult:") {
			continue
		}
		m := applyAuthRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		email := strings.TrimSpace(m[7])
		if strings.Count(email, "@") != 1 || len(email) > 80 {
			continue
		}
		ts := parseGlogTime(m[1], m[2], m[3], m[4], m[5], m[6], refTime)
		out = append(out, AuthEvent{Email: email, TS: ts.UTC()})
	}
	return out, nil
}

// parseGlogTime reconstructs a full timestamp from glog's MMDD HH:MM:SS.usec
// (local time), inferring the year from refTime (file mtime) and handling
// year-end wraparound.
func parseGlogTime(mm, dd, hh, min, ss, frac string, ref time.Time) time.Time {
	loc := ref.Location()
	if loc == nil {
		loc = time.Local
	}
	refLocal := ref.In(loc)
	month, _ := strconv.Atoi(mm)
	day, _ := strconv.Atoi(dd)
	hour, _ := strconv.Atoi(hh)
	minute, _ := strconv.Atoi(min)
	sec, _ := strconv.Atoi(ss)
	nsec := 0
	if frac != "" {
		for len(frac) < 9 {
			frac += "0"
		}
		nsec, _ = strconv.Atoi(frac[:9])
	}
	year := refLocal.Year()
	t := time.Date(year, time.Month(month), day, hour, minute, sec, nsec, loc)
	// If the log date appears more than 2 days after the file's mtime, it was
	// written in the previous calendar year (Dec entry in a Jan-modified file).
	if t.After(refLocal.Add(48 * time.Hour)) {
		t = time.Date(year-1, time.Month(month), day, hour, minute, sec, nsec, loc)
	}
	return t
}

// Account returns the most recently signed-in Antigravity account email found
// across Antigravity's cli.log files. Credential files are never opened.
func Account(home string) (nativeID, label string, ok bool) {
	var best AuthEvent
	found := false
	for _, p := range LogFiles(home) {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		evs, err := ParseAuthLog(p, st.ModTime())
		if err != nil {
			continue
		}
		for _, ev := range evs {
			if !found || !ev.TS.Before(best.TS) {
				best, found = ev, true
			}
		}
	}
	if !found || best.Email == "" {
		return "", "", false
	}
	return best.Email, best.Email, true
}
