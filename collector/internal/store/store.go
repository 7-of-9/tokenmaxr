// Package store reads and writes the collector's config.json, secrets.json
// and state.json (docs/agents/SPEC.md "Collector behaviour").
package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/buildinfo"
	"github.com/7-of-9/tokenmaxr/collector/internal/evidence"
	"github.com/7-of-9/tokenmaxr/collector/internal/fsx"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/recent"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
)

// The release identity comes from internal/buildinfo (collector/release.json).
var (
	DefaultEndpoint  = buildinfo.DefaultEndpoint
	DefaultUpdateURL = buildinfo.UpdateURL
)

// NoServer is the endpoint value for a machine without a server: it
// publishes to GitHub, or keeps its numbers local.
const NoServer = "off"

// Config is the user-editable config.json.
type Config struct {
	Endpoint string `json:"endpoint"`
	// ServerOff pauses uploads to Endpoint; the enrolment is kept.
	ServerOff    bool   `json:"serverOff,omitempty"`
	UpdateURL    string `json:"updateUrl"`
	MachineLabel string `json:"machineLabel"`
	// AccountLabels maps acct hash -> private label. Local only; labels leave
	// the machine only inside (server-encrypted) prompt records.
	AccountLabels map[string]string `json:"accountLabels"`
	// Sources enables or disables a source by name; a missing entry is enabled.
	Sources            map[string]bool `json:"sources"`
	Prompts            bool            `json:"prompts"`
	PromptExcludeAccts []string        `json:"promptExcludeAccts"`
	FixConfig          bool            `json:"fixConfig"`
	Autostart          bool            `json:"autostart"`
	// App runs the collector as the desktop app (tray icon / menu-bar
	// item) at login; install --no-app turns it off for the headless
	// every-minute tick.
	App bool `json:"app"`
	// TrayOnly runs the app in the notification area / menu bar alone: no
	// main window, taskbar button or Dock icon (the settings page's "Run
	// only in the system tray / menu bar"). Off by default.
	TrayOnly   bool `json:"trayOnly,omitempty"`
	AutoUpdate bool `json:"autoUpdate"`
	// ExtraHomes are additional home directories to scan with every parser
	// and account probe (SPEC "Scan roots"); DiscoverWSL adds the homes of
	// running WSL distros on Windows.
	ExtraHomes  []string `json:"extraHomes"`
	DiscoverWSL bool     `json:"discoverWsl"`
	// Panel is the desktop app's pinned live panel (absent until first
	// pinned).
	Panel *Panel `json:"panel,omitempty"`
	// GitHub publishes daily aggregates to the user's own GitHub repository
	// and Pages dashboard (absent: off). The token lives in secrets.json.
	GitHub *GitHubConfig `json:"github,omitempty"`
	// GitHubFleetOptOut: this machine never adopts the GitHub sign-in its
	// fleet shares through the server (set when its owner stops publishing
	// to GitHub here).
	GitHubFleetOptOut bool `json:"githubFleetOptOut,omitempty"`
	// GitHubKeptPrefs keeps the options an adopted sign-in's machine chose
	// itself while the fleet's share is withdrawn, so adopting one again
	// starts from them rather than from the sharer's.
	GitHubKeptPrefs *KeptPrefs `json:"githubKeptPrefs,omitempty"`
	// Dictation is this machine's part in sending the owner's dictations to
	// his voice project (internal/dictation; absent: the defaults).
	Dictation *DictationConfig `json:"dictation,omitempty"`
}

// DictationConfig is this machine's part in the dictation upload.
type DictationConfig struct {
	// Off: this machine sends no dictations. Set on the machine the upload
	// settings were dropped on (the voice project's own, which reads its
	// archive itself).
	Off bool `json:"off,omitempty"`
	// Machine is the label its dictations go under (default: the host
	// name, lowercased).
	Machine string `json:"machine,omitempty"`
}

// KeptPrefs are an adopted machine's own choices (GitHubConfig.LocalPrefs)
// with their values.
type KeptPrefs struct {
	LocalPrefs  []string `json:"localPrefs"`
	ShowCountry bool     `json:"showCountry,omitempty"`
}

// GitHubConfig is the GitHub publisher's settings. What it publishes is
// public (daily token and prompt totals, Codex account history, Label),
// apart from the quota meters, which are encrypted for the owner. Since
// collector 0.4.7 the meters and the account history are always published:
// an older config's "noQuota" and "showAccountHistory" are ignored (owner
// direction 2026-10-05: "quota meters are private - so just remove that
// option", "codex option ... just remove it - default it to on").
type GitHubConfig struct {
	// Repo is "owner/name" of the publishing repository; Branch its branch.
	Repo   string `json:"repo"`
	Branch string `json:"branch,omitempty"`
	// Label is this machine's public name there (never the hostname by default).
	Label string `json:"label"`
	// PublishEveryMinutes is the publishing interval (default 60, minimum 10).
	PublishEveryMinutes int `json:"publishEveryMinutes,omitempty"`
	// ShowCountry publishes the country of this machine's time zone (a flag
	// on the dashboard). Off by default: the repository is public and tied to
	// its owner. Never the zone itself, only the two-letter country.
	ShowCountry bool `json:"showCountry,omitempty"`
	// ShareWithFleet shares this machine's own GitHub sign-in with the other
	// machines of its fleet through the server, sealed with the fleet key
	// (absent: on; see SharesWithFleet).
	ShareWithFleet *bool `json:"shareWithFleet,omitempty"`
	// Adopted: the sign-in is one another machine of the fleet shared through
	// the server, not this machine's own; it is never shared again from here.
	Adopted bool `json:"adopted,omitempty"`
	// LocalPrefs names the shared options (PrefShowCountry) chosen on this
	// machine: an adopted sign-in's
	// sharer never changes those. The others follow the sharer's choices,
	// and PrefsFrom is the sharer's public label ("" while none were taken).
	LocalPrefs []string `json:"localPrefs,omitempty"`
	PrefsFrom  string   `json:"prefsFrom,omitempty"`
}

// The option a sharer passes on to the machines that adopt its sign-in.
const PrefShowCountry = "showCountry"

// SharesWithFleet reports whether this machine's own sign-in is shared with
// the fleet (the default), never an adopted one.
func (g *GitHubConfig) SharesWithFleet() bool {
	return !g.Adopted && (g.ShareWithFleet == nil || *g.ShareWithFleet)
}

// LocalPref reports whether option was chosen on this machine.
func (g *GitHubConfig) LocalPref(option string) bool { return slices.Contains(g.LocalPrefs, option) }

// SetLocalPref records that option was chosen on this machine, so a sharer
// never changes it.
func (g *GitHubConfig) SetLocalPref(option string) {
	if !g.LocalPref(option) {
		g.LocalPrefs = append(g.LocalPrefs, option)
		slices.Sort(g.LocalPrefs)
	}
}

// PrefFrom is the label of the sharer whose choice option follows, or ""
// when it is this machine's own.
func (g *GitHubConfig) PrefFrom(option string) string {
	if !g.Adopted || g.LocalPref(option) {
		return ""
	}
	return g.PrefsFrom
}

// PublishEvery returns the effective publishing interval.
func (g *GitHubConfig) PublishEvery() time.Duration {
	m := g.PublishEveryMinutes
	switch {
	case m <= 0:
		m = 60
	case m < 10:
		m = 10
	}
	return time.Duration(m) * time.Minute
}

// BranchOrDefault returns Branch, or "main".
func (g *GitHubConfig) BranchOrDefault() string {
	if g.Branch == "" {
		return "main"
	}
	return g.Branch
}

// Panel is whether the live panel is pinned and where it was left: X, Y
// in the platform's screen coordinates (Windows: the top-left corner in
// physical pixels; macOS: the top-left corner in points, y up). Placed is
// false until it has been moved, for the default spot.
type Panel struct {
	Pinned bool `json:"pinned"`
	X      int  `json:"x"`
	Y      int  `json:"y"`
	Placed bool `json:"placed"`
}

func DefaultConfig() Config {
	host, _ := os.Hostname()
	return Config{
		Endpoint:      DefaultEndpoint,
		UpdateURL:     DefaultUpdateURL,
		MachineLabel:  host,
		AccountLabels: map[string]string{},
		Sources: map[string]bool{
			model.SourceClaudeCode: true,
			model.SourceCodex:      true,
			model.SourceGrokCLI:    true,
		},
		Prompts:            true,
		PromptExcludeAccts: []string{},
		FixConfig:          true,
		Autostart:          true,
		App:                true,
		AutoUpdate:         true,
		ExtraHomes:         []string{},
		DiscoverWSL:        true,
	}
}

func (c *Config) SourceEnabled(name string) bool {
	on, ok := c.Sources[name]
	return !ok || on
}

func (c *Config) PromptExcluded(acct string) bool {
	return slices.Contains(c.PromptExcludeAccts, acct)
}

// LoadConfig returns defaults overlaid with config.json; a missing file is not
// an error, a malformed one is (it is user-edited, so never overwrite it).
func LoadConfig(home string) (Config, error) {
	c := DefaultConfig()
	b, err := fsx.ReadFile(paths.Config(home))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("config.json: %w", err)
	}
	if c.AccountLabels == nil {
		c.AccountLabels = map[string]string{}
	}
	if c.PromptExcludeAccts == nil {
		c.PromptExcludeAccts = []string{}
	}
	if c.ExtraHomes == nil {
		c.ExtraHomes = []string{}
	}
	if c.Endpoint == "" {
		c.Endpoint = DefaultEndpoint
	}
	if c.UpdateURL == "" {
		c.UpdateURL = DefaultUpdateURL
	}
	return c, nil
}

// Server is the API base URL this machine enrols with and uploads to, or ""
// when it has none (NoServer, or a build without a default endpoint).
func (c Config) Server() string {
	if c.Endpoint == NoServer || c.ServerOff {
		return ""
	}
	return c.Endpoint
}

// ParseServer normalises an --endpoint or settings value: "off" or "none"
// is NoServer, else an http(s) URL without its trailing slash.
func ParseServer(s string) (string, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	switch strings.ToLower(s) {
	case "off", "none":
		return NoServer, nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("server URL %q: use https://host[/path], or off", s)
	}
	return s, nil
}

func SaveConfig(home string, c Config) error {
	return writeJSON(paths.Config(home), c, 0o600)
}

// Secrets is secrets.json: user-only file permissions. macOS gets 0600; on
// Windows the file gets a protected DACL for the current user only
// (acl_windows.go), because the ACL inherited from %LOCALAPPDATA% can
// include other principals (sandbox groups, Authenticated Users under a
// custom --home) and os.Chmod there only toggles the read-only bit.
type Secrets struct {
	Token     string `json:"token"`
	K         string `json:"k"` // base64 fleet key, 32 bytes
	MachineID string `json:"machineId"`
	// GitHub is the GitHub publisher's sign-in (absent: not signed in).
	GitHub *GitHubSecrets `json:"github,omitempty"`
	// Dictation is where the owner's dictations are sent (absent: nowhere):
	// dropped on the voice project's machine (Own), which shares it with the
	// fleet, or adopted from that share.
	Dictation *DictationSecrets `json:"dictation,omitempty"`
}

// DictationSecrets are the dictation upload's settings (dictation.Settings);
// the SAS is a secret.
type DictationSecrets struct {
	StorageAccount string `json:"storageAccount"`
	Container      string `json:"container"`
	SAS            string `json:"sas"`
	RecipientPub   string `json:"recipientPub"`
	Own            bool   `json:"own,omitempty"`
}

// GitHubSecrets is the GitHub App user token and the user it belongs to. The
// token is a user-to-server token limited to the repositories the user
// granted the App; it does not expire (the App opts out of expiry).
type GitHubSecrets struct {
	Token  string `json:"token"`
	Login  string `json:"login"`
	UserID int64  `json:"userId"`
}

// Enrolled: enrolled with an HTTP server (token, machine id and fleet key), so
// this machine uploads to cfg.Endpoint.
func (s Secrets) Enrolled() bool { return s.Token != "" && s.MachineID != "" && len(s.Key()) == 32 }

// HasFleet: this machine holds its fleet key K, from a server enrolment or a
// GitHub sign-in, so it can hash account ids and collect. Delivery to each
// destination is gated separately.
func (s Secrets) HasFleet() bool { return len(s.Key()) == 32 }

// Key decodes K; nil when absent or malformed.
func (s Secrets) Key() []byte {
	k, err := base64.StdEncoding.DecodeString(s.K)
	if err != nil || len(k) != 32 {
		return nil
	}
	return k
}

func LoadSecrets(home string) (Secrets, error) {
	var s Secrets
	b, err := fsx.ReadFile(paths.Secrets(home))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	// Every start re-checks the ACL: a file from an older build or a
	// hand-copied one may still carry the inherited directory ACL.
	if err := ensureSecretsACL(paths.Secrets(home)); err != nil {
		return s, fmt.Errorf("secrets.json: %w", err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("secrets.json is malformed")
	}
	return s, nil
}

func SaveSecrets(home string, s Secrets) error {
	b, err := marshalJSON(s)
	if err != nil {
		return err
	}
	return writeSecrets(paths.Secrets(home), b)
}

// FileCursor is a parser cursor plus collector bookkeeping.
type FileCursor struct {
	sources.Cursor
	// Idle marks a file whose parser state has settled (no pending carry
	// output); unchanged idle files are not re-opened.
	Idle bool `json:"idle,omitempty"`
}

// Interval is one span during which an account was observed active in one
// home (SPEC: timelines are keyed by provider and home). Home is "" for the
// OS user home, so intervals written before v1.3 keep their meaning.
type Interval struct {
	Provider string    `json:"provider"`
	Home     string    `json:"home,omitempty"`
	Acct     string    `json:"acct"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
}

// HomeState is one scan root as of the last tick (status shows them).
type HomeState struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Distro string `json:"distro,omitempty"`
	Files  int    `json:"files"`
}

// SourceState is per-source health.
type SourceState struct {
	Files       int        `json:"files"`
	Pending     int        `json:"pending"` // files left for a later tick (backfill)
	LastEventTS *time.Time `json:"lastEventTs,omitempty"`
	LastError   string     `json:"lastError,omitempty"`
}

// Backoff tracks upload failures.
type Backoff struct {
	Failures int       `json:"failures"`
	Until    time.Time `json:"until"`
	// Limit is the item cap for the next request (halved on 413 and
	// on repeated 5xx, grown back on success).
	Limit int `json:"limit"`
}

// EndRecheck ends a weekly re-check: called when it is done, and when all
// history is read again for another reason, which sends everything.
func (s *State) EndRecheck() {
	s.Recheck, s.RecheckBefore = false, time.Time{}
}

// State is state.json, written atomically.
// LimitsSent returns the queued-limits map, creating it.
func (s *State) LimitsSent() map[string]string {
	if s.Limits == nil {
		s.Limits = map[string]string{}
	}
	return s.Limits
}

type State struct {
	// AccountHistory tracks account-wide provider reads separately from file
	// cursors. Successful snapshots are durably queued before this advances.
	AccountHistory AccountHistoryState `json:"accountHistory,omitempty"`
	// GitHub is the GitHub publisher's progress.
	GitHub GitHubState `json:"github,omitzero"`
	// Dictation is the dictation upload's progress (counts and times only).
	Dictation DictationState `json:"dictation,omitzero"`
	// Cursors is source -> absolute path -> cursor.
	Cursors  map[string]map[string]FileCursor `json:"cursors"`
	Accounts []Interval                       `json:"accounts"`
	Sources  map[string]SourceState           `json:"sources"`
	Checks   map[string]string                `json:"checks"`
	// Limits is snapshot id -> fingerprint of the last limit snapshot
	// queued, so an unchanged meter (or plan row) is not re-sent every tick.
	Limits map[string]string `json:"limits,omitempty"`
	// Orgs is the organisation each home's login was last seen in, by
	// home key + "|" + provider (NoteOrg).
	Orgs map[string]OrgSeen `json:"orgs,omitempty"`
	// OrgMeters is the last limit snapshots of each organisation read here,
	// by snapshot id (limits.RetainOrgMeters), so owner.json keeps an
	// organisation that is no longer signed in.
	OrgMeters map[string]model.LimitSnapshot `json:"orgMeters,omitempty"`
	Backoff   Backoff                        `json:"backoff"`
	// Homes are the scan roots of the last tick; WSLSkipped the WSL distros
	// that were installed but not running (never started by the collector).
	Homes      []HomeState `json:"homes,omitempty"`
	WSLSkipped []string    `json:"wslSkipped,omitempty"`

	LastTick        time.Time `json:"lastTick"`
	LastTickMs      int64     `json:"lastTickMs"`
	LastScan        time.Time `json:"lastScan"`
	LastFullReparse time.Time `json:"lastFullReparse"`
	// Recheck: the weekly full reparse is under way and queues only events
	// that are new or changed since they were queued (internal/sentlog);
	// RecheckBefore is when the full send before it began, less a margin:
	// with no record yet, an event dated before it went then. Any other
	// re-read of all history clears it and sends everything.
	Recheck       bool      `json:"recheck,omitempty"`
	RecheckBefore time.Time `json:"recheckBefore,omitempty"`
	// SentLog: the record of what was queued holds every event (a re-check
	// has written it whole), so a re-check goes by it alone.
	SentLog         bool      `json:"sentLog,omitempty"`
	LastConfigCheck time.Time `json:"lastConfigCheck"`
	LastHeartbeat   time.Time `json:"lastHeartbeat"`
	LastUploadOK    time.Time `json:"lastUploadOk"`
	LastUploadErr   string    `json:"lastUploadErr,omitempty"`
	LastUpdateCheck time.Time `json:"lastUpdateCheck"`
	LastUpdateErr   string    `json:"lastUpdateErr,omitempty"`
	// QuotaRefreshed is when each provider's client was last asked for a
	// fresh quota meter (attempts, successful or not).
	QuotaRefreshed map[string]time.Time `json:"quotaRefreshed,omitempty"`
	// QuotaFailed is when each provider's last asking failed (cleared when
	// one succeeds).
	QuotaFailed map[string]time.Time `json:"quotaFailed,omitempty"`
	ClockSkewMs int64                `json:"clockSkewMs"`

	// Unauthorized is set on a 401: uploads stop (collection continues) until
	// a re-install or the periodic retry succeeds.
	Unauthorized   bool      `json:"unauthorized,omitempty"`
	UnauthorizedAt time.Time `json:"unauthorizedAt,omitzero"`

	// Recent is the desktop app's local numbers per provider, and RecentIDs
	// the bounded id set that keeps them idempotent (SPEC "Local numbers").
	Recent    map[string]*recent.Provider `json:"recent,omitempty"`
	RecentIDs recent.IDs                  `json:"recentIds"`

	// Evidence is the harvested account evidence (hashes only; SPEC
	// "Accounts"), Harvest the harvest watermarks by file, and
	// AttribVersion the attribution version the cursors were last reset
	// for (evidence.AttribVersion).
	Evidence      []evidence.Record        `json:"evidence,omitempty"`
	Harvest       map[string]evidence.Mark `json:"harvest,omitempty"`
	AttribVersion int                      `json:"attribVersion,omitempty"`
}

type AccountHistoryState struct {
	Account     string    `json:"account,omitempty"`
	Days        int       `json:"days,omitempty"`
	TotalTokens int64     `json:"totalTokens,omitempty"`
	LastAttempt time.Time `json:"lastAttempt,omitzero"`
	LastSuccess time.Time `json:"lastSuccess,omitzero"`
	LastRefresh time.Time `json:"lastRefresh,omitzero"`
	LastError   string    `json:"lastError,omitempty"`
	// Queued is snapshot id -> last queued total (not observedAt).
	Queued map[string]int64 `json:"queued,omitempty"`
}

// OrgSeen is the organisation (a hash) a home's login is in, and when the
// home switched to it (zero: the first one seen there).
type OrgSeen struct {
	Org   string    `json:"org"`
	Since time.Time `json:"since,omitzero"`
}

// NoteOrg records that key's login is in org at now and returns when key
// switched to it. The first organisation seen is not a switch (zero): only a
// change seen while watching is, so a usage meter read before it can be told
// apart from one read after.
func (st *State) NoteOrg(key, org string, now time.Time) time.Time {
	if org == "" {
		return time.Time{}
	}
	prev, ok := st.Orgs[key]
	if ok && prev.Org == org {
		return prev.Since
	}
	if st.Orgs == nil {
		st.Orgs = map[string]OrgSeen{}
	}
	seen := OrgSeen{Org: org}
	if ok {
		seen.Since = now.UTC()
	}
	st.Orgs[key] = seen
	return seen.Since
}

// RecentWindow is the local numbers, updated in place.
func (st *State) RecentWindow() *recent.Window {
	if st.Recent == nil {
		st.Recent = map[string]*recent.Provider{}
	}
	return &recent.Window{Providers: st.Recent, IDs: &st.RecentIDs}
}

func NewState() *State {
	return &State{
		Cursors: map[string]map[string]FileCursor{},
		Sources: map[string]SourceState{},
		Checks:  map[string]string{},
		Harvest: map[string]evidence.Mark{},
	}
}

// LoadState reads state.json. A corrupt file is set aside and replaced by a
// fresh state: that only costs a full reparse, which is idempotent.
func LoadState(home string) (*State, error) {
	st := NewState()
	p := paths.State(home)
	b, err := fsx.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		os.Rename(p, p+".corrupt")
		return NewState(), fmt.Errorf("state.json was corrupt (moved aside, starting fresh): %w", err)
	}
	if st.Cursors == nil {
		st.Cursors = map[string]map[string]FileCursor{}
	}
	if st.Sources == nil {
		st.Sources = map[string]SourceState{}
	}
	if st.Checks == nil {
		st.Checks = map[string]string{}
	}
	if st.Harvest == nil {
		st.Harvest = map[string]evidence.Mark{}
	}
	return st, nil
}

// SaveState writes compact JSON: state.json holds a cursor per log file.
func SaveState(home string, st *State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return fsx.WriteFileAtomic(paths.State(home), b, 0o600)
}

func writeJSON(path string, v any, perm os.FileMode) error {
	b, err := marshalJSON(v)
	if err != nil {
		return err
	}
	return fsx.WriteFileAtomic(path, b, perm)
}

func marshalJSON(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// GitHubState is what the GitHub publisher remembers between ticks.
type GitHubState struct {
	// MachineID is this machine's random public id in the repository ("m_" +
	// 12 hex); it is not derived from any secret or local identifier.
	MachineID   string    `json:"machineId,omitempty"`
	LastAttempt time.Time `json:"lastAttempt,omitzero"`
	LastPublish time.Time `json:"lastPublish,omitzero"`
	LastError   string    `json:"lastError,omitempty"`
	// Published is path -> sha256 of what was last committed, so unchanged
	// files are never committed again.
	Published map[string]string `json:"published,omitempty"`
	PagesURL  string            `json:"pagesUrl,omitempty"`
	// Site is the hash of the dashboard build this collector carries, as of
	// when it last found the repository's site/ at that build or a newer one
	// (SiteChecked); a new build or a day later, the repository is checked
	// again.
	Site        string    `json:"site,omitempty"`
	SiteChecked time.Time `json:"siteChecked,omitzero"`
	// Rebuild: the rollup is being rebuilt from all history with its own
	// cursors, so nothing is queued for the server again (the main cursors
	// stay where they are).
	Rebuild        bool                             `json:"rebuild,omitempty"`
	RebuildCursors map[string]map[string]FileCursor `json:"rebuildCursors,omitempty"`
	// Fleet is the GitHub sign-in shared with the fleet through the server.
	Fleet FleetShareState `json:"fleet,omitzero"`
	// Owner is what the owner.json last committed says.
	Owner OwnerState `json:"owner,omitzero"`
	// QuotaSwept is the repository@branch whose quota.json files (published
	// in the clear before 0.4.2, by any machine) this machine deleted.
	QuotaSwept string `json:"quotaSwept,omitempty"`
	// Linked is the repository@branch whose tokenmaxr.json records that its
	// website and README were linked to the dashboard (ghpub.LinkDashboard):
	// a cache, so later publishes read nothing. The record that counts is the
	// repository's, which every machine of the fleet reads.
	Linked string `json:"linked,omitempty"`
	// LinkRetryAt: the installation could not set the repository's website
	// (no Administration: write); it is tried again from then (daily).
	LinkRetryAt time.Time `json:"linkRetryAt,omitzero"`
	// RepoID is the immutable GitHub id of the repository named RepoName,
	// as GitHub last said (RepoChecked). A config whose repository is not
	// RepoName has none known yet. It finds the repository after a rename
	// or transfer whose old name no longer leads to it.
	RepoID      int64     `json:"repoId,omitempty"`
	RepoName    string    `json:"repoName,omitempty"`
	RepoChecked time.Time `json:"repoChecked,omitzero"`
	// RepoOutside is the name GitHub gives the repository after a transfer
	// out of the App's installation (not followed; checked again hourly
	// while publishes fail).
	RepoOutside string `json:"repoOutside,omitempty"`
	// RenamedFrom is the repository's name before the rename (or transfer)
	// this machine last followed (RenamedAt), and FormerPagesURL its
	// dashboard's address then: links to that address move to the new one.
	RenamedFrom    string    `json:"renamedFrom,omitempty"`
	RenamedAt      time.Time `json:"renamedAt,omitzero"`
	FormerPagesURL string    `json:"formerPagesUrl,omitempty"`
	// FormerNames are names the repository had before (newest first, a
	// few): a fleet share that still names one of them means this
	// repository.
	FormerNames []string `json:"formerNames,omitempty"`
}

// OwnerState identifies what a committed owner.json says without keeping it
// (ghpub.OwnerDigests): Data its rows and machine, Meters the same without
// read times or the machine's last event.
type OwnerState struct {
	Data   string `json:"data,omitempty"`
	Meters string `json:"meters,omitempty"`
}

// FleetShareState is what the fleet sign-in sharing remembers. It never holds
// the token.
type FleetShareState struct {
	// Shared identifies what this machine last shared (fleetshare.Fingerprint)
	// and SharedAt when, By under which server machine id (a re-enrolment
	// shares again under the new one); set only on the machine that shares.
	Shared   string    `json:"shared,omitempty"`
	SharedAt time.Time `json:"sharedAt,omitzero"`
	By       string    `json:"by,omitempty"`
	// Prefs identifies the choices that share passed on
	// (fleetshare.PrefsFingerprint): changed ones are shared again.
	Prefs string `json:"prefs,omitempty"`
	// Escrowed: the server keeps the fleet key (a fleet linked from the
	// browser), so whoever runs it could read the share.
	Escrowed bool `json:"escrowed,omitempty"`
	// Superseded: another machine shared its sign-in since, so this one's
	// unchanged sign-in is not shared over it.
	Superseded bool `json:"superseded,omitempty"`
	// Seen is the sharedAt of the newest share this machine adopted: an
	// older (or the same, withdrawn) share served again is refused.
	Seen time.Time `json:"seen,omitzero"`
	// Polled is when this machine last looked for a sign-in to adopt.
	Polled time.Time `json:"polled,omitzero"`
	// LastError is the last sharing or adopting failure ("" after a success).
	LastError string `json:"lastError,omitempty"`
}

// StartRebuild re-reads all history into the GitHub rollup only.
func (g *GitHubState) StartRebuild() {
	g.Rebuild, g.RebuildCursors = true, map[string]map[string]FileCursor{}
}

// DictationState is the dictation upload's progress: what this machine
// shared with the fleet and when it looked for the fleet's share, when the
// storage last refused it, and how many it sent. Never a word of a dictation.
type DictationState struct {
	// Shared is the fingerprint of the settings this machine shared.
	Shared   string    `json:"shared,omitempty"`
	SharedAt time.Time `json:"sharedAt,omitzero"`
	Polled   time.Time `json:"polled,omitzero"`
	// LastError is the last failed fleet step, retried after a while.
	LastError string `json:"lastError,omitempty"`
	// DropError is why the dropped settings file was not taken (logged once).
	DropError string `json:"dropError,omitempty"`
	// DeniedUntil: the storage refused the upload (403); none is tried
	// before then.
	DeniedUntil time.Time `json:"deniedUntil,omitzero"`
	// LoggedAt is when progress was last logged (the backfill logs every
	// few minutes, not every pass).
	LoggedAt time.Time `json:"loggedAt,omitzero"`
	// PassAt is when the last sending pass ran (one at most every
	// dictationPassEvery, however often the machine ticks).
	PassAt time.Time `json:"passAt,omitzero"`
	// Waiting is what the last pass left to send, LastSentAt when the last
	// dictation went up and Outcome how the last pass ended ("battery",
	// "failed" or ""): what this machine reports (SPEC "Dictations").
	Waiting    int       `json:"waiting,omitempty"`
	LastSentAt time.Time `json:"lastSentAt,omitzero"`
	Outcome    string    `json:"outcome,omitempty"`
	// Reported is the last report the server took, ReportedAt when;
	// ReportError the last failure (logged once).
	Reported    string    `json:"reported,omitempty"`
	ReportedAt  time.Time `json:"reportedAt,omitzero"`
	ReportError string    `json:"reportError,omitempty"`
	// Sent counts the dictations sent from this machine.
	Sent int `json:"sent,omitempty"`
}
