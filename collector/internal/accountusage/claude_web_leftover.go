package accountusage

// A hidden reading's browser is recorded in its profile while it runs
// (readerPidFile), so that one left running by a collector that was stopped
// in the middle of a reading is recognised and ended: out of sight, it would
// hold the profile, so that readings found it "in use", and it would take
// over the next sign-in window. On Windows the browser is also bound to the
// collector's process (bindToCollector), so it ends with it however the
// collector ends.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ErrWebBusy: another reading of the same profile is running (the app's
// and a command's at once); this one is left for the next round.
var ErrWebBusy = errors.New("another reading of this Claude sign-in is running")

const readerPidFile = "tokenmaxr-reader.pid"

// readerRunsFor bounds one reading: a hidden browser started longer ago than
// this is no longer being read by anyone.
const readerRunsFor = time.Minute

type readerPid struct {
	Pid     int       `json:"pid"`
	Exe     string    `json:"exe"`
	Started time.Time `json:"started"`
}

func writeReaderPid(profile string, pid int, exe string, started time.Time) {
	if b, err := json.Marshal(readerPid{Pid: pid, Exe: exe, Started: started.UTC()}); err == nil {
		writeAtomic(filepath.Join(profile, readerPidFile), append(b, '\n'))
	}
}

func clearReaderPid(profile string) { os.Remove(filepath.Join(profile, readerPidFile)) }

func readReaderPid(profile string) (readerPid, bool) {
	var r readerPid
	b, err := os.ReadFile(filepath.Join(profile, readerPidFile))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &r) != nil || r.Pid <= 0 {
		return readerPid{}, false
	}
	return r, true
}

// freeProfile makes profile free for a browser of the collector's when what
// holds it is a hidden reading: one in progress is waited for (while ctx
// lasts, else ErrWebBusy), one left over is ended. A window the owner has
// open is left alone (ErrWebWindowOpen).
func freeProfile(ctx context.Context, profile string) error {
	for {
		if !profileInUse(profile) {
			return nil
		}
		r, ok := readReaderPid(profile)
		if !ok || !ourBrowser(profile, r) {
			if ok {
				clearReaderPid(profile) // that browser is gone
			}
			return ErrWebWindowOpen
		}
		if time.Since(r.Started) >= readerRunsFor {
			endProcess(r.Pid)
			clearReaderPid(profile)
			for i := 0; i < 40 && profileInUse(profile); i++ {
				time.Sleep(125 * time.Millisecond)
			}
			if profileInUse(profile) {
				return ErrWebWindowOpen
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ErrWebBusy
		case <-time.After(250 * time.Millisecond):
		}
	}
}
