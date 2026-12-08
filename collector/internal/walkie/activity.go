package walkie

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// What a session has running besides its main thread, as Claude Code's own status line counts it ("2 shells,
// 1 monitor", "Waiting for 1 background agent to finish"; owner direction 8-Dec-2026: "I'm most concerned about
// representing Claude's different states accurately"):
//   - background agents: subagents/agent-<id>.meta.json beside the transcript says requestShape "background" and,
//     once done, finished true. One that died without finishing is never marked (x-saved-workouts, 29-Nov-2026), so
//     an unfinished agent counts only while its transcript was written in the last two hours;
//   - workflows: workflows/wf_<id>.json carries its status;
//   - shells (background commands and monitors, and the command the main thread runs now): child processes of the
//     session running Claude Code's shell wrapper, with the command each evaluates (the hub tells monitors and
//     background commands apart by matching it to the calls in the transcript).

const (
	agentSilence = 2 * time.Hour // an unfinished agent quieter than this has died
	flowSilence  = 6 * time.Hour
)

// Agent is a background agent that has not finished.
type Agent struct {
	ID    string `json:"id"`
	Type  string `json:"type,omitempty"`
	Desc  string `json:"desc,omitempty"`
	Since int64  `json:"since,omitempty"` // ms
	Last  int64  `json:"last,omitempty"`  // its transcript's last write, ms
}

// Flow is a workflow that is still running.
type Flow struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Desc  string `json:"desc,omitempty"`
	Since int64  `json:"since,omitempty"`
}

// Shell is a command the session runs in a shell of its own.
type Shell struct {
	Pid  int    `json:"pid"`
	Secs int64  `json:"secs"`
	Cmd  string `json:"cmd,omitempty"`
}

// backgroundWork reads a session's running agents and workflows from the folder beside its transcript. Only files
// written since the session started count: an agent never outlives its session's process.
func backgroundWork(transcriptPath string, startedAt int64) ([]Agent, []Flow) {
	if transcriptPath == "" {
		return nil, nil
	}
	side := strings.TrimSuffix(transcriptPath, ".jsonl")
	since := time.UnixMilli(startedAt).Add(-time.Minute)
	var agents []Agent
	metas, _ := filepath.Glob(filepath.Join(side, "subagents", "agent-*.meta.json"))
	for _, p := range metas {
		st, err := os.Stat(p)
		if err != nil || st.ModTime().Before(since) {
			continue
		}
		var m struct {
			AgentType    string `json:"agentType"`
			Description  string `json:"description"`
			RequestShape string `json:"requestShape"`
			Finished     bool   `json:"finished"`
		}
		b, err := os.ReadFile(p)
		if err != nil || json.Unmarshal(b, &m) != nil || m.Finished || m.RequestShape != "background" {
			continue
		}
		a := Agent{ID: strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "agent-"), ".meta.json"), Type: m.AgentType,
			Desc: clipText(m.Description, 160), Since: st.ModTime().UnixMilli()}
		if t, err := os.Stat(strings.TrimSuffix(p, ".meta.json") + ".jsonl"); err == nil {
			a.Last = t.ModTime().UnixMilli()
		}
		if time.Since(time.UnixMilli(max(a.Last, a.Since))) > agentSilence {
			continue
		}
		agents = append(agents, a)
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Since < agents[j].Since })
	var flows []Flow
	wfs, _ := filepath.Glob(filepath.Join(side, "workflows", "wf_*.json"))
	for _, p := range wfs {
		st, err := os.Stat(p)
		if err != nil || st.ModTime().Before(since) || st.Size() > 8<<20 || time.Since(st.ModTime()) > flowSilence {
			continue
		}
		var w struct {
			RunID        string `json:"runId"`
			WorkflowName string `json:"workflowName"`
			Summary      string `json:"summary"`
			Status       string `json:"status"`
			StartTime    int64  `json:"startTime"`
		}
		b, err := os.ReadFile(p)
		if err != nil || json.Unmarshal(b, &w) != nil {
			continue
		}
		if s := strings.ToLower(w.Status); s != "" && s != "running" && s != "pending" && s != "started" {
			continue
		}
		flows = append(flows, Flow{ID: w.RunID, Name: w.WorkflowName, Desc: clipText(w.Summary, 160), Since: w.StartTime})
	}
	return agents, flows
}

// shellCommand is the command Claude Code's shell wrapper evaluates: zsh/bash -c "source <snapshot> ... && eval
// '<command>' < /dev/null && pwd -P >| <file>".
func shellCommand(cmdline string) (string, bool) {
	if !strings.Contains(cmdline, "shell-snapshots") {
		return "", false
	}
	i := strings.Index(cmdline, "eval '")
	if i < 0 {
		return "", true
	}
	rest := cmdline[i+len("eval '"):]
	if j := strings.LastIndex(rest, "' < /dev/null"); j >= 0 {
		rest = rest[:j]
	} else if j := strings.LastIndex(rest, "'"); j >= 0 {
		rest = rest[:j]
	}
	return clipText(strings.ReplaceAll(rest, `'"'"'`, `'`), 400), true
}

func clipText(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return string(r)
}
