package dictation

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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every dictation, key and SAS in these tests is invented.

func testKey(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	k := testKey(t)
	name := "testmachine/" + strings.Repeat("ab", 32) + ".dmv1"
	msg := []byte(`{"v":1,"stem":"2026-01-02 03-04-05"}`)
	f, err := Seal(k.PublicKey().Bytes(), name, msg)
	if err != nil {
		t.Fatal(err)
	}
	if string(f[:4]) != Magic || len(f) != 4+32+12+len(msg)+16 {
		t.Fatalf("layout: %d bytes", len(f))
	}
	got, err := Open(k, name, f)
	if err != nil || string(got) != string(msg) {
		t.Fatalf("open: %q, %v", got, err)
	}
	// Bound to the blob name, the key and every byte.
	if _, err := Open(k, "other/"+name, f); err != ErrOpen {
		t.Error("opened under another name")
	}
	if _, err := Open(testKey(t), name, f); err != ErrOpen {
		t.Error("opened with another key")
	}
	f[len(f)-1] ^= 1
	if _, err := Open(k, name, f); err != ErrOpen {
		t.Error("opened altered")
	}
	// Each file has its own ephemeral key.
	g, _ := Seal(k.PublicKey().Bytes(), name, msg)
	if string(g[4:36]) == string(f[4:36]) {
		t.Error("ephemeral key reused")
	}
	if _, err := Seal([]byte("short"), name, msg); err == nil {
		t.Error("sealed to a bad key")
	}
}

// vector is the round-trip test vector both sides prove the format with
// (testdata/vector.json; the voice project keeps a copy).
type vector struct {
	Note          string `json:"note"`
	RecipientPriv string `json:"recipientPriv"`
	RecipientPub  string `json:"recipientPub"`
	BlobName      string `json:"blobName"`
	Payload       string `json:"payload"`
	Sealed        string `json:"sealed"`
}

// The checked-in vector opens to its payload, and the payload has the
// contract's shape. DICTATION_VECTOR_OUT=<dir> writes a new one there.
func TestVector(t *testing.T) {
	if dir := os.Getenv("DICTATION_VECTOR_OUT"); dir != "" {
		writeVector(t, dir)
	}
	b, err := os.ReadFile(filepath.Join("testdata", "vector.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vector
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	priv, _ := base64.StdEncoding.DecodeString(v.RecipientPriv)
	k, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()) != v.RecipientPub {
		t.Fatal("the vector's key pair does not match")
	}
	sealed, _ := base64.StdEncoding.DecodeString(v.Sealed)
	pt, err := Open(k, v.BlobName, sealed)
	if err != nil || string(pt) != v.Payload {
		t.Fatalf("the vector does not open to its payload: %v", err)
	}
	var p payload
	if err := json.Unmarshal(pt, &p); err != nil || p.V != 1 || p.App != "whispertyping" || BlobName(p.Machine, p.AudioSha256) != v.BlobName || len(p.Audio) == 0 {
		t.Fatalf("payload shape: %+v, %v", p, err)
	}
}

func writeVector(t *testing.T, dir string) {
	k := testKey(t)
	arch := t.TempDir()
	d := writeDictation(t, arch, "2026-01-02", "2026-01-02 03-04-05", "mp3", `{"AudioLength":1500,"AudioFormat":"mp3","Cancelled":false,"Transcription":"An invented test dictation."}`, []byte("ID3\x04\x00invented audio bytes"), time.Now().Add(-time.Hour))
	name, body, _, err := Build(d, "testmachine")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := Seal(k.PublicKey().Bytes(), name, body)
	if err != nil {
		t.Fatal(err)
	}
	v := vector{Note: "Invented dictation, throwaway X25519 key pair: dm-voice dictation v1 (DMV1), as the collector seals it.",
		RecipientPriv: base64.StdEncoding.EncodeToString(k.Bytes()), RecipientPub: base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()),
		BlobName: name, Payload: string(body), Sealed: base64.StdEncoding.EncodeToString(sealed)}
	out, _ := json.MarshalIndent(v, "", "  ")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vector.json"), append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeDictation puts an invented dictation in archive dir/day, both files
// dated at.
func writeDictation(t *testing.T, dir, day, stem, audioType, meta string, audio []byte, at time.Time) Dictation {
	t.Helper()
	d := filepath.Join(dir, day)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	j := filepath.Join(d, stem+".json")
	if err := os.WriteFile(j, []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(j, at, at)
	a := ""
	if audio != nil {
		a = filepath.Join(d, stem+"."+audioType)
		if err := os.WriteFile(a, audio, 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(a, at, at)
	}
	return Dictation{App: "whispertyping", Stem: stem, Audio: a, JSON: j, AudioType: audioType, Size: int64(len(audio))}
}

func TestScan(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	old := now.Add(-time.Hour)
	arch := t.TempDir()
	ok := `{"AudioLength":2000,"AudioFormat":"mp3","Cancelled":false}`
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-00-00", "mp3", ok, []byte("a"), old)
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-01-00", "mp3", "\xef\xbb\xbf"+ok, []byte("b"), old) // with a BOM
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-02-00", "mp3", `{"AudioLength":2000,"Cancelled":true}`, []byte("c"), old)
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-03-00", "mp3", `{"AudioLength":0}`, []byte("d"), old)
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-04-00", "wav", `{"AudioLength":2000,"AudioFormat":"wav"}`, nil, old)
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-05-00", "mp3", `{"AudioFormat":"mp3"}`, []byte("e"), old) // no length
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-06-00", "mp3", `not json`, []byte("f"), old)
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-07-00", "mp3", ok, []byte{}, old)                      // empty audio
	writeDictation(t, arch, "2026-12-07", "2026-12-07 11-59-55", "mp3", ok, []byte("g"), now.Add(-5*time.Second)) // still settling
	writeDictation(t, arch, "2026-12-07", "2026-12-06 08-00-00", "mp3", ok, []byte("h"), old)                   // not its day's
	writeDictation(t, arch, "2026-12-07", "notes", "mp3", ok, []byte("i"), old)
	writeDictation(t, arch, "2026-12-05", "2026-12-05 10-00-00", "mp3", `{"AudioLength":900,"AudioFormat":"MP3"}`, []byte("j"), old)
	os.MkdirAll(filepath.Join(arch, "not-a-day"), 0o755)

	got, err := Scan(Source{App: "whispertyping", Dir: arch, Settle: whisperSettle}, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	var stems []string
	for _, d := range got {
		stems = append(stems, d.Stem)
	}
	if strings.Join(stems, ",") != "2026-12-05 10-00-00,2026-12-06 09-00-00,2026-12-06 09-01-00" {
		t.Fatalf("finished: %v", stems)
	}
	if got[0].AudioType != "mp3" || got[0].Size != 1 {
		t.Fatalf("%+v", got[0])
	}
	skip := func(app, stem string) bool { return app == "whispertyping" && stem == "2026-12-06 09-00-00" }
	if got, _ := Scan(Source{App: "whispertyping", Dir: arch, Settle: whisperSettle}, now, skip); len(got) != 2 {
		t.Fatalf("skip: %d", len(got))
	}
	if got, err := Scan(Source{App: "whispertyping", Dir: filepath.Join(arch, "absent")}, now, nil); err != nil || got != nil {
		t.Fatal("an absent archive")
	}
	// The listener's pair is complete once its .json is there: no wait.
	listen := t.TempDir()
	writeDictation(t, listen, "2026-12-07", "2026-12-07 11-59-59", "wav", `{"app":"talkify","via":"listener"}`, []byte("k"), now)
	if got, _ := Scan(Source{App: "talkify", Dir: listen, Settle: listenerSettle}, now, nil); len(got) != 1 || got[0].AudioType != "wav" {
		t.Fatalf("listener: %+v", got)
	}
	if got, _ := Scan(Source{App: "whispertyping", Dir: listen, Settle: whisperSettle}, now, nil); len(got) != 0 {
		t.Fatal("a WhisperTyping pair 0 s old was taken")
	}
	// The pass leaves the archive as it was.
}

type blobServer struct {
	mu     sync.Mutex
	key    *ecdh.PrivateKey
	blobs  map[string][]byte
	status int // forced answer, 0: store
	puts   int
	bad    string
}

func (s *blobServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts++
	switch {
	case r.Method != http.MethodPut, r.Header.Get("x-ms-blob-type") != "BlockBlob", r.Header.Get("If-None-Match") != "*",
		!strings.Contains(r.URL.RawQuery, "sig=invented"), !strings.HasPrefix(r.URL.Path, "/dictation-in/testmachine/"):
		s.bad = r.Method + " " + r.URL.Path
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/dictation-in/")
	if _, ok := s.blobs[name]; ok {
		w.WriteHeader(http.StatusConflict)
		return
	}
	b, _ := io.ReadAll(r.Body)
	s.blobs[name] = b
	w.WriteHeader(http.StatusCreated)
}

func testSettings(k *ecdh.PrivateKey) Settings {
	return Settings{StorageAccount: "teststorage", Container: "dictation-in", SAS: "sv=2025-01-01&sp=c&sig=invented",
		RecipientPub: base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())}
}

func TestPass(t *testing.T) {
	k := testKey(t)
	srv := &blobServer{key: k, blobs: map[string][]byte{}}
	hs := httptest.NewServer(srv)
	defer hs.Close()
	old := BlobBase
	BlobBase = func(string) string { return hs.URL }
	t.Cleanup(func() { BlobBase = old })

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	arch := t.TempDir()
	meta := `{"AudioLength":2000,"AudioFormat":"mp3","Cancelled":false,"Transcription":"invented words"}`
	for _, stem := range []string{"2026-12-06 09-00-00", "2026-12-06 09-01-00", "2026-12-06 09-02-00"} {
		writeDictation(t, arch, "2026-12-06", stem, "mp3", meta, []byte("invented audio "+stem), now.Add(-time.Hour))
	}
	before := snapshot(t, arch)
	sent, err := LoadSent(filepath.Join(t.TempDir(), "dictation-sent.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	var slept time.Duration
	p := Pass{Settings: testSettings(k), Machine: "testmachine", Sent: sent, Client: hs.Client(), Now: func() time.Time { return now },
		Until: now.Add(time.Minute), Rate: 1 << 20, Sleep: func(_ context.Context, d time.Duration) { slept += d }}
	src := []Source{{App: "whispertyping", Dir: arch}}

	r := p.Run(context.Background(), src)
	if r.Sent != 3 || r.Left != 0 || r.Denied || r.Failed || srv.bad != "" {
		t.Fatalf("first pass: %+v (%s)", r, srv.bad)
	}
	if slept <= 0 {
		t.Error("no throttle")
	}
	// Each blob opens with the recipient's key to the dictation it was.
	for name, b := range srv.blobs {
		pt, err := Open(k, name, b)
		if err != nil {
			t.Fatal(err)
		}
		var pl payload
		json.Unmarshal(pt, &pl)
		if BlobName(pl.Machine, pl.AudioSha256) != name || !strings.HasPrefix(string(pl.Audio), "invented audio ") || !strings.Contains(string(pl.Source), "invented words") {
			t.Fatalf("payload %s", pt)
		}
	}
	// The archive is untouched; the record holds no word.
	if snapshot(t, arch) != before {
		t.Fatal("the archive changed")
	}
	rec, _ := os.ReadFile(sent.path)
	if strings.Contains(string(rec), "invented") || strings.Count(string(rec), "\n") != 3 {
		t.Fatalf("record: %q", rec)
	}

	// Nothing is sent twice, even from a fresh load of the record.
	sent2, _ := LoadSent(sent.path)
	p.Sent = sent2
	if r := p.Run(context.Background(), src); r.Sent != 0 || srv.puts != 3 {
		t.Fatalf("second pass: %+v, %d puts", r, srv.puts)
	}

	// Already there (another machine's copy, or a lost record): recorded.
	writeDictation(t, arch, "2026-12-07", "2026-12-07 08-00-00", "mp3", meta, []byte("invented audio 4"), now.Add(-time.Hour))
	srv.status = http.StatusPreconditionFailed
	if r := p.Run(context.Background(), src); r.There != 1 || !sent2.Done("whispertyping", "2026-12-07 08-00-00") {
		t.Fatalf("already there: %+v", r)
	}

	// A refused SAS stops the pass at once: one request.
	writeDictation(t, arch, "2026-12-07", "2026-12-07 08-01-00", "mp3", meta, []byte("invented audio 5"), now.Add(-time.Hour))
	writeDictation(t, arch, "2026-12-07", "2026-12-07 08-02-00", "mp3", meta, []byte("invented audio 6"), now.Add(-time.Hour))
	srv.status, srv.puts = http.StatusForbidden, 0
	if r := p.Run(context.Background(), src); !r.Denied || r.Left != 2 || srv.puts != 1 {
		t.Fatalf("refused: %+v, %d puts", r, srv.puts)
	}

	// A failure stops it too, and the next pass sends what is left.
	srv.status, srv.puts = http.StatusInternalServerError, 0
	if r := p.Run(context.Background(), src); !r.Failed || srv.puts != 1 {
		t.Fatalf("failed: %+v", r)
	}
	srv.status = 0
	if r := p.Run(context.Background(), src); r.Sent != 2 || r.Left != 0 {
		t.Fatalf("after: %+v", r)
	}

	// On battery: nothing is read or sent.
	writeDictation(t, arch, "2026-12-07", "2026-12-07 09-00-00", "mp3", meta, []byte("invented audio 7"), now.Add(-time.Hour))
	p.OnBattery = func() bool { return true }
	srv.puts = 0
	if r := p.Run(context.Background(), src); !r.Battery || r.Left != 1 || srv.puts != 0 {
		t.Fatalf("battery: %+v", r)
	}
	p.OnBattery = nil

	// Out of time: left for the next pass.
	p.Until = now
	if r := p.Run(context.Background(), src); r.Left != 1 || r.Sent != 0 {
		t.Fatalf("out of time: %+v", r)
	}
	p.Until = now.Add(time.Minute)

	// Too large: not sent, noted once by stem and size.
	big := writeDictation(t, arch, "2026-12-07", "2026-12-07 10-00-00", "mp3", meta, []byte("x"), now.Add(-time.Hour))
	if err := os.Truncate(big.Audio, MaxAudio+1); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(big.Audio, now.Add(-time.Hour), now.Add(-time.Hour))
	var notes []string
	p.Note = func(stem string, size int64) { notes = append(notes, stem) }
	r = p.Run(context.Background(), src)
	if r.TooLarge != 1 || len(notes) != 1 || notes[0] != "2026-12-07 10-00-00" {
		t.Fatalf("too large: %+v %v", r, notes)
	}
	if r := p.Run(context.Background(), src); r.TooLarge != 0 || len(notes) != 1 {
		t.Fatal("too large noted twice")
	}
}

// snapshot is the archive's file names, sizes and times.
func snapshot(t *testing.T, dir string) string {
	var b strings.Builder
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil {
			b.WriteString(p + " " + fi.ModTime().String() + " " + strconv.FormatInt(fi.Size(), 10) + "\n")
		}
		return nil
	})
	return b.String()
}

func TestSettings(t *testing.T) {
	k := testKey(t)
	s := testSettings(k)
	if err := s.Valid(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Settings{
		{StorageAccount: "Bad_Name", Container: s.Container, SAS: s.SAS, RecipientPub: s.RecipientPub},
		{StorageAccount: s.StorageAccount, Container: "x", SAS: s.SAS, RecipientPub: s.RecipientPub},
		{StorageAccount: s.StorageAccount, Container: s.Container, SAS: "sp=c", RecipientPub: s.RecipientPub},
		{StorageAccount: s.StorageAccount, Container: s.Container, SAS: s.SAS, RecipientPub: "c2hvcnQ="},
	} {
		err := bad.Valid()
		if err == nil || strings.Contains(err.Error(), "invented") {
			t.Errorf("%+v: %v", bad, err)
		}
	}

	fleet := make([]byte, 32)
	rand.Read(fleet)
	blob, err := SealShare(fleet, s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(blob, "invented") {
		t.Fatal("the share is not sealed")
	}
	got, err := OpenShare(fleet, blob)
	if err != nil || got != s {
		t.Fatalf("open: %+v, %v", got, err)
	}
	other := make([]byte, 32)
	rand.Read(other)
	if _, err := OpenShare(other, blob); err == nil {
		t.Fatal("opened with another fleet key")
	}
	if Fingerprint(fleet, s) != Fingerprint(fleet, got) || Fingerprint(fleet, s) == Fingerprint(other, s) {
		t.Fatal("fingerprint")
	}

	dir := t.TempDir()
	drop := filepath.Join(dir, "dictation.json")
	b, _ := json.Marshal(map[string]string{"storageAccount": s.StorageAccount, "container": s.Container, "sas": "?" + s.SAS, "recipientPub": s.RecipientPub + "\n"})
	os.WriteFile(drop, b, 0o600)
	if d, w, err := ReadDrop(drop); err != nil || w || d != s {
		t.Fatalf("drop: %+v %v %v", d, w, err)
	}
	for _, body := range []string{`{}`, `{"withdraw":true}`} {
		os.WriteFile(drop, []byte(body), 0o600)
		if _, w, err := ReadDrop(drop); err != nil || !w {
			t.Fatalf("%s: %v %v", body, w, err)
		}
	}
	os.WriteFile(drop, []byte(`{"storageAccount":"teststorage","container":"dictation-in","sas":"sig=invented secret","recipientPub":"x"}`), 0o600)
	if _, _, err := ReadDrop(drop); err == nil || strings.Contains(err.Error(), "invented") {
		t.Fatalf("bad drop: %v", err)
	}
}

func TestLabel(t *testing.T) {
	if Label("tower") != "tower" || Label("mac-studio") != "mac-studio" {
		t.Fatal("configured")
	}
	for _, bad := range []string{"", "Tower", "-x", "a b"} {
		if l := Label(bad); !labelRE.MatchString(l) {
			t.Errorf("%q gave %q", bad, l)
		}
	}
}

// For each app the first folder that exists is read, a later one only when
// it is missing; folders of other apps are read beside it.
func TestPresent(t *testing.T) {
	root := t.TempDir()
	listener, talkify, whisper := filepath.Join(root, "listener"), filepath.Join(root, "talkify"), filepath.Join(root, "whisper")
	srcs := []Source{{App: "talkify", Dir: listener}, {App: "talkify", Dir: talkify}, {App: "whispertyping", Dir: whisper}}
	if got := Present(srcs); len(got) != 0 {
		t.Fatalf("none there: %v", got)
	}
	os.MkdirAll(talkify, 0o755)
	if got := Present(srcs); len(got) != 1 || got[0].Dir != talkify {
		t.Fatalf("fallback: %v", got)
	}
	os.MkdirAll(listener, 0o755)
	os.MkdirAll(whisper, 0o755)
	if got := Present(srcs); len(got) != 2 || got[0].Dir != listener || got[1].Dir != whisper {
		t.Fatalf("first there: %v", got)
	}
	os.WriteFile(filepath.Join(root, "file"), nil, 0o644)
	if got := Present([]Source{{App: "talkify", Dir: filepath.Join(root, "file")}}); len(got) != 0 {
		t.Fatal("a file is not an archive")
	}
}

// The newest dictation goes first: with time for one upload, it is the one
// sent, ahead of the older ones.
func TestPassNewestFirst(t *testing.T) {
	k := testKey(t)
	srv := &blobServer{key: k, blobs: map[string][]byte{}}
	hs := httptest.NewServer(srv)
	defer hs.Close()
	old := BlobBase
	BlobBase = func(string) string { return hs.URL }
	t.Cleanup(func() { BlobBase = old })

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	arch := t.TempDir()
	meta := `{"AudioLength":2000,"AudioFormat":"mp3"}`
	writeDictation(t, arch, "2026-12-05", "2026-12-05 08-00-00", "mp3", meta, []byte("invented audio a"), now.Add(-time.Hour))
	writeDictation(t, arch, "2026-12-07", "2026-12-07 11-58-00", "mp3", meta, []byte("invented audio c"), now.Add(-time.Minute))
	writeDictation(t, arch, "2026-12-06", "2026-12-06 09-00-00", "mp3", meta, []byte("invented audio b"), now.Add(-time.Hour))
	sent, _ := LoadSent(filepath.Join(t.TempDir(), "dictation-sent.tsv"))
	calls := 0
	clock := func() time.Time {
		calls++
		if calls <= 2 { // the scan, and the first upload's check
			return now
		}
		return now.Add(time.Hour)
	}
	p := Pass{Settings: testSettings(k), Machine: "testmachine", Sent: sent, Client: hs.Client(), Now: clock, Until: now.Add(time.Minute)}
	r := p.Run(context.Background(), []Source{{App: "whispertyping", Dir: arch, Settle: whisperSettle}})
	if r.Sent != 1 || r.Left != 2 || !sent.Done("whispertyping", "2026-12-07 11-58-00") {
		t.Fatalf("pass %+v", r)
	}
}
