package dictation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Source is a dictation app's archive on this machine: one folder per day
// (YYYY-MM-DD), each dictation an audio file and a .json beside it named by
// when it was spoken (YYYY-MM-DD HH-MM-SS). It is only ever read.
type Source struct {
	App string // "whispertyping", "talkify"
	Dir string
	// Settle is how old both files of a dictation must be before it is
	// sent: the app may still be writing them.
	Settle time.Duration
}

// Settling times (owner direction 2026-12-07, through the voice project:
// "Why can't it upload it immediately?"): WhisperTyping writes a dictation's
// two files within moments of each other, so a few seconds; the voice
// project's listener renames the .json in last, so a pair whose .json is
// there is complete.
const (
	whisperSettle  = 10 * time.Second
	listenerSettle = 0
)

// Sources is where the dictation apps keep their archives on this machine,
// in order of preference for each app: WhisperTyping's on Windows; on a Mac,
// the voice project's listener, which records while Talkify has the
// microphone (owner's choice, 2026-12-07: Talkify itself stays as it is and
// keeps no audio), then an archive a Talkify build with one keeps.
func Sources() []Source {
	var out []Source
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			out = append(out, Source{App: "whispertyping", Dir: filepath.Join(d, "WhisperTyping", "Archive"), Settle: whisperSettle})
		}
	case "darwin":
		if h, err := os.UserHomeDir(); err == nil {
			support := filepath.Join(h, "Library", "Application Support")
			out = append(out,
				Source{App: "talkify", Dir: filepath.Join(support, "DMVoiceListener", "Archive"), Settle: listenerSettle},
				Source{App: "talkify", Dir: filepath.Join(support, "Talkify", "Archive"), Settle: whisperSettle})
		}
	}
	return out
}

// Present is the sources to read: for each app, the first of its folders
// that exists (a later one is only the fallback).
func Present(srcs []Source) []Source {
	var out []Source
	seen := map[string]bool{}
	for _, src := range srcs {
		if seen[src.App] {
			continue
		}
		if fi, err := os.Stat(src.Dir); err == nil && fi.IsDir() {
			seen[src.App] = true
			out = append(out, src)
		}
	}
	return out
}

// Dictation is a finished dictation in a Source.
type Dictation struct {
	App       string
	Stem      string // "YYYY-MM-DD HH-MM-SS": no words
	Audio     string // path
	JSON      string // path
	AudioType string // "mp3", "wav", "m4a"
	Size      int64  // of the audio
}

// maxJSON bounds a dictation's .json.
const maxJSON = 4 << 20

var (
	dayRE  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	stemRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}-\d{2}-\d{2}$`)
	// audioTypes in the order they are looked for when the .json names none.
	audioTypes = []string{"mp3", "wav", "m4a"}
)

// Scan lists src's finished dictations, oldest first, leaving out those skip
// says are done (by app and stem, before any file of theirs is opened). A
// dictation is finished when its .json parses, its audio file is there and
// not empty, it was not cancelled, its recorded length is more than zero
// (WhisperTyping's AudioLength), and both files are src.Settle old. An absent
// archive is no dictations.
func Scan(src Source, now time.Time, skip func(app, stem string) bool) ([]Dictation, error) {
	days, err := os.ReadDir(src.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("dictation: the archive could not be listed")
	}
	var out []Dictation
	for _, d := range days {
		if !d.IsDir() || !dayRE.MatchString(d.Name()) {
			continue
		}
		dir := filepath.Join(src.Dir, d.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			stem, ok := strings.CutSuffix(f.Name(), ".json")
			if !ok || !stemRE.MatchString(stem) || !strings.HasPrefix(stem, d.Name()) || (skip != nil && skip(src.App, stem)) {
				continue
			}
			if x, ok := finished(src, dir, stem, now); ok {
				out = append(out, x)
			}
		}
	}
	return out, nil
}

// appMeta is what is read of a dictation's .json to tell whether it is
// finished; the file itself goes into the payload as it is.
type appMeta struct {
	AudioLength *float64 `json:"AudioLength"`
	AudioFormat string   `json:"AudioFormat"`
	Cancelled   *bool    `json:"Cancelled"`
}

func finished(src Source, dir, stem string, now time.Time) (Dictation, bool) {
	app := src.App
	jsonPath := filepath.Join(dir, stem+".json")
	ji, err := os.Stat(jsonPath)
	if err != nil || !ji.Mode().IsRegular() || ji.Size() > maxJSON || now.Sub(ji.ModTime()) < src.Settle {
		return Dictation{}, false
	}
	b, err := os.ReadFile(jsonPath)
	if err != nil {
		return Dictation{}, false
	}
	var m appMeta
	if json.Unmarshal(trimBOM(b), &m) != nil {
		return Dictation{}, false
	}
	if m.Cancelled != nil && *m.Cancelled {
		return Dictation{}, false
	}
	if m.AudioLength != nil && *m.AudioLength <= 0 || m.AudioLength == nil && app == "whispertyping" {
		return Dictation{}, false
	}
	types := audioTypes
	if t := strings.ToLower(m.AudioFormat); t != "" {
		types = []string{t}
	}
	for _, t := range types {
		if !knownType(t) {
			continue
		}
		p := filepath.Join(dir, stem+"."+t)
		ai, err := os.Stat(p)
		if err != nil || !ai.Mode().IsRegular() || ai.Size() == 0 || now.Sub(ai.ModTime()) < src.Settle {
			continue
		}
		return Dictation{App: app, Stem: stem, Audio: p, JSON: jsonPath, AudioType: t, Size: ai.Size()}, true
	}
	// No audio: WhisperTyping keeps a "wav" dictation's .json with no file.
	return Dictation{}, false
}

func knownType(t string) bool {
	for _, k := range audioTypes {
		if t == k {
			return true
		}
	}
	return false
}

func trimBOM(b []byte) []byte { return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")) }

// payload is the sealed file's plaintext (the contract's shape).
type payload struct {
	V           int             `json:"v"`
	App         string          `json:"app"`
	Machine     string          `json:"machine"`
	Stem        string          `json:"stem"`
	AudioType   string          `json:"audioType"`
	AudioSha256 string          `json:"audioSha256"`
	Source      json.RawMessage `json:"source"`
	Audio       []byte          `json:"audio"` // base64 in JSON
}

// Build reads dictation d (its audio and its .json, in memory only) and gives
// the blob name it goes under for machine, the payload, and the audio's
// SHA-256 (hex).
func Build(d Dictation, machine string) (name string, body []byte, sha string, err error) {
	audio, err := os.ReadFile(d.Audio)
	if err != nil {
		return "", nil, "", errors.New("dictation: its audio could not be read")
	}
	src, err := os.ReadFile(d.JSON)
	if err != nil {
		return "", nil, "", errors.New("dictation: its .json could not be read")
	}
	src = trimBOM(src)
	if !json.Valid(src) {
		return "", nil, "", errors.New("dictation: its .json is not valid")
	}
	sum := sha256.Sum256(audio)
	sha = hex.EncodeToString(sum[:])
	body, err = json.Marshal(payload{V: 1, App: d.App, Machine: machine, Stem: d.Stem, AudioType: d.AudioType,
		AudioSha256: sha, Source: src, Audio: audio})
	if err != nil {
		return "", nil, "", errors.New("dictation: the payload could not be encoded")
	}
	return BlobName(machine, sha), body, sha, nil
}

// BlobName is where a dictation is stored: the machine's label and the
// audio's hash, neither of which carries a word.
func BlobName(machine, sha string) string { return machine + "/" + sha + ".dmv1" }

// Label is the machine label dictations go under: configured when it is a
// valid label, else the host name, lowercased, with anything but letters,
// digits and hyphens made a hyphen.
func Label(configured string) string {
	if labelRE.MatchString(configured) {
		return configured
	}
	h, _ := os.Hostname()
	var b strings.Builder
	for _, r := range strings.ToLower(h) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	if s == "" {
		return "machine"
	}
	return s
}

var labelRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
