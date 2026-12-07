package dictation

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// MaxAudio: a dictation with more audio than this is not sent (logged by
// stem and size only, once).
const MaxAudio = 25 << 20

// Sent is what this machine has sent (or found already there, or skipped as
// too large), one line each: the audio's SHA-256 (or "skip"), the app and the
// stem. It holds no word of any dictation.
type Sent struct {
	mu    sync.Mutex
	path  string
	sha   map[string]bool
	stems map[string]bool
	skips int
}

// LoadSent reads the record at path (absent: nothing sent yet).
func LoadSent(path string) (*Sent, error) {
	s := &Sent{path: path, sha: map[string]bool{}, stems: map[string]bool{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), "\t", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] != "skip" {
			s.sha[parts[0]] = true
		} else if !s.stems[parts[1]+"|"+parts[2]] {
			s.skips++
		}
		s.stems[parts[1]+"|"+parts[2]] = true
	}
	return s, sc.Err()
}

// Done reports whether app's dictation stem is on record.
func (s *Sent) Done(app, stem string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stems[app+"|"+stem]
}

// Has reports whether audio with this hash was sent.
func (s *Sent) Has(sha string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sha[sha]
}

// Count is how many dictations are on record.
func (s *Sent) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.stems)
}

// Add records a dictation (sha "skip" for one not sent).
func (s *Sent) Add(sha, app, stem string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(sha + "\t" + app + "\t" + stem + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if sha != "skip" {
		s.sha[sha] = true
	} else if !s.stems[app+"|"+stem] {
		s.skips++
	}
	s.stems[app+"|"+stem] = true
	return nil
}

// Uploaded is how many dictations are in the storage from here: sent, or
// found there already (each distinct audio once).
func (s *Sent) Uploaded() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sha)
}

// Skipped is how many were not sent for being over MaxAudio.
func (s *Sent) Skipped() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.skips
}

// BlobBase is the blob endpoint of a storage account (tests point it at a
// local server).
var BlobBase = func(account string) string { return "https://" + account + ".blob.core.windows.net" }

// put stores body as blob name, only if no blob has that name. The error
// never holds the address (it carries the SAS).
func put(ctx context.Context, c *http.Client, s Settings, name string, body []byte) (int, error) {
	u := BlobBase(s.StorageAccount) + "/" + s.Container + "/" + name + "?" + strings.TrimPrefix(s.SAS, "?")
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("the storage address is not valid")
	}
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	req.Header.Set("x-ms-version", "2023-11-03")
	req.Header.Set("If-None-Match", "*")
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, errors.New("the storage did not answer")
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode, nil
}

// Pass sends this machine's dictations that are not on record, oldest
// first, until Until, at Rate bytes a second at most, and not while the
// machine runs on battery.
type Pass struct {
	Settings  Settings
	Machine   string
	Sent      *Sent
	Client    *http.Client
	Now       func() time.Time
	Until     time.Time
	Rate      int64 // bytes per second; 0: no limit
	OnBattery func() bool
	Sleep     func(context.Context, time.Duration)
	// Note is told of a dictation not sent for its size: its stem and size
	// only.
	Note func(stem string, size int64)
}

// Result is a pass's outcome, in counts only.
type Result struct {
	Sent, There, TooLarge, Left int
	// Denied: the storage refused the SAS (403: expired or withdrawn); the
	// pass stopped there.
	Denied bool
	// Failed: an upload failed otherwise (the pass stopped there; it is
	// tried again at the next).
	Failed bool
	// Battery: the pass did not run, or stopped, on battery.
	Battery bool
}

// Run runs the pass over srcs.
func (p Pass) Run(ctx context.Context, srcs []Source) Result {
	var r Result
	recipient, err := p.Settings.recipient()
	if err != nil {
		r.Failed = true
		return r
	}
	stopped := false
	for _, src := range srcs {
		list, err := Scan(src, p.Now(), p.Sent.Done)
		if err != nil {
			continue
		}
		// Newest first (owner direction 2026-12-07, through the voice
		// project: "Why can't it upload it immediately?"): a dictation just
		// spoken goes up with the next pass, ahead of any backlog.
		slices.Reverse(list)
		for _, d := range list {
			if stopped || ctx.Err() != nil || !p.Now().Before(p.Until) {
				r.Left++
				continue
			}
			if p.OnBattery != nil && p.OnBattery() {
				r.Battery, stopped = true, true
				r.Left++
				continue
			}
			if d.Size > MaxAudio {
				if p.Sent.Add("skip", d.App, d.Stem) == nil {
					r.TooLarge++
					if p.Note != nil {
						p.Note(d.Stem, d.Size)
					}
				}
				continue
			}
			name, body, sha, err := Build(d, p.Machine)
			if err != nil {
				r.Left++
				continue
			}
			if p.Sent.Has(sha) {
				// The same audio under another stem: sent already.
				p.Sent.Add(sha, d.App, d.Stem)
				r.There++
				continue
			}
			sealed, err := Seal(recipient, name, body)
			clear(body)
			if err != nil {
				r.Failed, stopped = true, true
				r.Left++
				continue
			}
			status, err := put(ctx, p.Client, p.Settings, name, sealed)
			switch {
			case err != nil:
				r.Failed, stopped = true, true
				r.Left++
				continue
			case status == http.StatusCreated:
				r.Sent++
			case status == http.StatusConflict || status == http.StatusPreconditionFailed:
				r.There++
			case status == http.StatusForbidden || status == http.StatusUnauthorized:
				r.Denied, stopped = true, true
				r.Left++
				continue
			default:
				r.Failed, stopped = true, true
				r.Left++
				continue
			}
			if err := p.Sent.Add(sha, d.App, d.Stem); err != nil {
				// Not recorded: it is sent again later, and found there.
				stopped = true
			}
			if p.Rate > 0 && p.Sleep != nil {
				p.Sleep(ctx, time.Duration(int64(len(sealed))*int64(time.Second)/p.Rate))
			}
		}
	}
	return r
}
