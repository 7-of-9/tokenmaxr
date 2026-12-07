package app

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dictation"
	"github.com/7-of-9/tokenmaxr/collector/internal/joincode"
	"github.com/7-of-9/tokenmaxr/collector/internal/logx"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
)

// The voice project drops the upload settings on its machine: that machine
// takes them, marks itself off, shares them sealed; another machine of the
// fleet adopts them and sends its dictations sealed to the recipient's key;
// a drop with no settings withdraws them everywhere. Nothing a log holds
// carries the SAS or a dictation's words. Every value here is invented.
func TestDictationDropShareAdoptSend(t *testing.T) {
	api, srv := newFakeAPI(t)
	now := time.Now()
	clock := func() time.Time { return now }
	ctx := context.Background()

	a, _, out := newTestApp(t)
	a.Now = clock
	if err := a.Install(ctx, InstallOptions{Join: "D0M1-first", Endpoint: srv.URL, Label: "studio", Yes: true, NoAutostart: true}); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	b, _, outB := newTestApp(t)
	b.Now = clock
	if err := b.Install(ctx, InstallOptions{Join: joincode.Format("second", mustKey(t, a)), Endpoint: srv.URL, Label: "mini", Yes: true, NoAutostart: true}); err != nil {
		t.Fatalf("join: %v\n%s", err, outB)
	}
	logA, logB := filepath.Join(t.TempDir(), "a.log"), filepath.Join(t.TempDir(), "b.log")
	var err error
	if a.Log, err = logx.Open(logA); err != nil {
		t.Fatal(err)
	}
	if b.Log, err = logx.Open(logB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Log.Close(); b.Log.Close() })

	key, _ := ecdh.X25519().GenerateKey(rand.Reader)
	settings := dictation.Settings{StorageAccount: "teststorage", Container: "dictation-in", SAS: "sv=2025-01-01&sp=c&sig=inventedsecret",
		RecipientPub: base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())}
	drop := paths.DictationDrop(a.Home)
	os.MkdirAll(filepath.Dir(drop), 0o700)
	body, _ := json.Marshal(settings)
	os.WriteFile(drop, body, 0o600)

	tick(t, a, TickOptions{})
	if _, err := os.Stat(drop); !os.IsNotExist(err) {
		t.Fatal("the drop file stayed")
	}
	cfgA, _ := store.LoadConfig(a.Home)
	secA, _ := store.LoadSecrets(a.Home)
	if cfgA.Dictation == nil || !cfgA.Dictation.Off || secA.Dictation == nil || !secA.Dictation.Own {
		t.Fatalf("taken: %+v %+v", cfgA.Dictation, secA.Dictation)
	}
	api.mu.Lock()
	shared := api.fleetDictation
	api.mu.Unlock()
	if shared == nil || strings.Contains(shared.Blob, "invented") {
		t.Fatalf("share: %+v", shared)
	}

	// The other machine adopts them, and sends its archive's dictations.
	var mu sync.Mutex
	blobs := map[string][]byte{}
	blobSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodPut || !strings.Contains(r.URL.RawQuery, "sig=inventedsecret") || r.Header.Get("If-None-Match") != "*" {
			w.WriteHeader(400)
			return
		}
		b, _ := io.ReadAll(r.Body)
		blobs[strings.TrimPrefix(r.URL.Path, "/dictation-in/")] = b
		w.WriteHeader(201)
	}))
	defer blobSrv.Close()
	old := dictation.BlobBase
	dictation.BlobBase = func(string) string { return blobSrv.URL }
	t.Cleanup(func() { dictation.BlobBase = old })
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	day := filepath.Join(local, "WhisperTyping", "Archive", "2026-12-06")
	os.MkdirAll(day, 0o755)
	for _, f := range []struct{ name, body string }{
		{"2026-12-06 09-00-00.json", `{"AudioLength":2000,"AudioFormat":"mp3","Cancelled":false,"Transcription":"invented words"}`},
		{"2026-12-06 09-00-00.mp3", "invented audio"},
	} {
		p := filepath.Join(day, f.name)
		os.WriteFile(p, []byte(f.body), 0o644)
		os.Chtimes(p, now.Add(-time.Hour), now.Add(-time.Hour))
	}
	cfgB, _ := store.LoadConfig(b.Home)
	cfgB.Dictation = &store.DictationConfig{Machine: "testmachine"}
	store.SaveConfig(b.Home, cfgB)

	tick(t, b, TickOptions{})
	secB, _ := store.LoadSecrets(b.Home)
	if secB.Dictation == nil || secB.Dictation.Own || dictationSettings(secB.Dictation) != settings {
		t.Fatalf("adopted: %+v", secB.Dictation)
	}
	if runtime.GOOS == "windows" {
		mu.Lock()
		n := len(blobs)
		for name, f := range blobs {
			pt, err := dictation.Open(key, name, f)
			if err != nil || !strings.HasPrefix(name, "testmachine/") || !strings.Contains(string(pt), `"stem":"2026-12-06 09-00-00"`) {
				t.Fatalf("blob %s: %v", name, err)
			}
		}
		mu.Unlock()
		if n != 1 {
			t.Fatalf("%d dictations sent", n)
		}
		// Each machine reports how it stands, counts only, and the app
		// lists every machine's, this one's from its own records.
		api.mu.Lock()
		reps := map[string]map[string]any{}
		for id, r := range api.dictationStatus {
			reps[id] = r
		}
		api.mu.Unlock()
		secA, _ := store.LoadSecrets(a.Home)
		secB, _ := store.LoadSecrets(b.Home)
		if ra, rb := reps[secA.MachineID], reps[secB.MachineID]; ra["state"] != "source" || rb["state"] != "up-to-date" || rb["uploaded"] != float64(1) || rb["app"] != "whispertyping" || rb["lastSentAt"] == nil {
			t.Fatalf("reports: %v", reps)
		}
		for _, r := range reps {
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), "invented") || strings.Contains(string(raw), "2026-12-06 09") {
				t.Fatalf("a report carries a dictation: %s", raw)
			}
		}
		var fd fleetDictations
		if !fd.read(ctx, b) {
			t.Fatal("the app read no reports")
		}
		cfgB, _ := store.LoadConfig(b.Home)
		stB, _ := store.LoadState(b.Home)
		ms := b.dictationMachines(&cfgB, secB, stB, fd.all())
		if len(ms) != 2 {
			t.Fatalf("machines %+v", ms)
		}
		for _, m := range ms {
			switch {
			case m.Here && (m.Uploaded != 1 || m.State != "up-to-date" || m.LastSentAt.IsZero()):
				t.Fatalf("here %+v", m)
			case !m.Here && m.State != "source":
				t.Fatalf("other %+v", m)
			}
		}
		// An unchanged report is not sent again within the half hour.
		api.mu.Lock()
		at := api.dictationStatus[secB.MachineID]["updatedAt"]
		api.dictationStatus[secB.MachineID]["updatedAt"] = "marker"
		api.mu.Unlock()
		tick(t, b, TickOptions{})
		api.mu.Lock()
		again := api.dictationStatus[secB.MachineID]["updatedAt"]
		api.mu.Unlock()
		if again != "marker" || at == nil {
			t.Fatal("an unchanged report was sent again")
		}
		// The machine that took the drop sends none, though it has the same
		// archive here.
		tick(t, a, TickOptions{})
		mu.Lock()
		n = len(blobs)
		mu.Unlock()
		if n != 1 {
			t.Fatal("the drop machine sent")
		}
	}

	// A drop with no settings withdraws them; the other machine drops them
	// at its next look.
	os.WriteFile(drop, []byte(`{}`), 0o600)
	tick(t, a, TickOptions{})
	api.mu.Lock()
	gone := api.fleetDictation == nil
	api.mu.Unlock()
	if secA, _ = store.LoadSecrets(a.Home); !gone || secA.Dictation != nil {
		t.Fatal("not withdrawn")
	}
	now = now.Add(2 * time.Hour)
	tick(t, b, TickOptions{})
	if secB, _ = store.LoadSecrets(b.Home); secB.Dictation != nil {
		t.Fatal("the other machine kept the settings")
	}

	a.Log.Close()
	b.Log.Close()
	for _, p := range []string{logA, logB} {
		l, _ := os.ReadFile(p)
		if strings.Contains(string(l), "invented") {
			t.Fatalf("a log holds a secret or a dictation's words:\n%s", l)
		}
		if !strings.Contains(string(l), "dictation:") {
			t.Fatalf("nothing logged:\n%s", l)
		}
	}
}
