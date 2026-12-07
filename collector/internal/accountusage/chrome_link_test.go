package accountusage

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeChrome is a stand-in for Chrome's browser connection: it accepts one
// WebSocket, answers Target.createTarget with a new target id and every
// other call with an empty result, and records the methods called.
type fakeChrome struct {
	ln    net.Listener
	mu    sync.Mutex
	calls []string
	conn  net.Conn
}

func newFakeChrome(t *testing.T) *fakeChrome {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeChrome{ln: ln}
	go f.serve()
	t.Cleanup(func() {
		ln.Close()
		f.mu.Lock()
		c := f.conn
		f.mu.Unlock()
		if c != nil {
			c.Close()
		}
	})
	return f
}

func (f *fakeChrome) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeChrome) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// hangUp ends the connection, as Chrome quitting does.
func (f *fakeChrome) hangUp() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil {
		f.conn.Close()
	}
}

func (f *fakeChrome) serve() {
	c, err := f.ln.Accept()
	if err != nil {
		return
	}
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		c.Close()
		return
	}
	sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+
		base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n")
	f.mu.Lock()
	f.conn = c
	f.mu.Unlock()
	targets := 0
	for {
		msg, err := readClientFrame(br)
		if err != nil {
			c.Close()
			return
		}
		var m struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		json.Unmarshal(msg, &m)
		f.mu.Lock()
		f.calls = append(f.calls, m.Method)
		f.mu.Unlock()
		result := `{}`
		if m.Method == "Target.createTarget" {
			targets++
			result = `{"targetId":"T` + strconv.Itoa(targets) + `"}`
		}
		writeServerFrame(c, []byte(`{"id":`+strconv.Itoa(m.ID)+`,"result":`+result+`}`))
	}
}

func readClientFrame(br *bufio.Reader) ([]byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return nil, err
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		io.ReadFull(br, b[:])
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		io.ReadFull(br, b[:])
		n = binary.BigEndian.Uint64(b[:])
	}
	var mask [4]byte
	io.ReadFull(br, mask[:])
	p := make([]byte, n)
	if _, err := io.ReadFull(br, p); err != nil {
		return nil, err
	}
	for i := range p {
		p[i] ^= mask[i%4]
	}
	return p, nil
}

func writeServerFrame(w io.Writer, p []byte) {
	head := []byte{0x81}
	switch n := len(p); {
	case n < 126:
		head = append(head, byte(n))
	default:
		head = append(head, 126, byte(n>>8), byte(n))
	}
	w.Write(append(head, p...))
}

// TestChromeLink: the link connects to Chrome's address from
// DevToolsActivePort, says it is open with a port and key, relays one
// client's calls and answers, closes the tabs a client left open when it
// goes, refuses a client with the wrong key, and ends, saying so, when
// Chrome hangs up.
func TestChromeLink(t *testing.T) {
	chrome := newFakeChrome(t)
	data := t.TempDir()
	t.Setenv("LOCALAPPDATA", data)
	t.Setenv("HOME", data)
	userData := ChromeUserData()
	os.MkdirAll(userData, 0o700)
	os.WriteFile(filepath.Join(userData, devToolsPortFile), []byte(strconv.Itoa(chrome.port())+"\n/devtools/browser/abc\n"), 0o600)
	file := filepath.Join(t.TempDir(), "chrome-link.json")

	ended := make(chan error, 1)
	go func() { ended <- RunChromeLink(file) }()
	deadline := time.Now().Add(5 * time.Second)
	for ChromeLinkStatus(file).State != LinkOpen {
		if time.Now().After(deadline) {
			t.Fatalf("the link did not open: %+v", ReadChromeLink(file))
		}
		time.Sleep(20 * time.Millisecond)
	}
	l := ReadChromeLink(file)
	if l.Pid != os.Getpid() || l.Port == 0 || len(l.Key) != 48 || !strings.HasSuffix(l.Chrome, "/devtools/browser/abc") {
		t.Fatalf("link state: %+v", l)
	}

	// A wrong key gets nothing.
	bad, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(l.Port))
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(bad, "nope\n")
	bad.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := bad.Read(make([]byte, 1)); err == nil {
		t.Fatal("a wrong key was answered")
	}
	bad.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialChromeLink(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := conn.call(ctx, "Target.createTarget", map[string]any{"url": "https://example.com/", "hidden": true, "background": true})
	if err != nil || !strings.Contains(string(raw), `"T1"`) {
		t.Fatalf("relayed call: %s %v", raw, err)
	}
	conn.call(ctx, "Target.createTarget", map[string]any{"url": "https://example.com/"})
	conn.call(ctx, "Target.closeTarget", map[string]string{"targetId": "T2"})
	conn.ws.close()
	// T1 was left open: the link closes it once the client has gone.
	for {
		m := chrome.methods()
		if len(m) == 4 && m[3] == "Target.closeTarget" {
			break
		}
		if time.Now().After(deadline.Add(5 * time.Second)) {
			t.Fatalf("Chrome was asked: %v", m)
		}
		time.Sleep(20 * time.Millisecond)
	}

	chrome.hangUp()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the link did not end when Chrome hung up")
	}
	if s := ChromeLinkStatus(file).State; s != LinkClosed {
		t.Fatalf("after Chrome hung up: %s", s)
	}
	// The same Chrome start is not asked again; nothing to dial.
	if _, err := dialChromeLink(ctx, file); err != ErrNoChromeLink {
		t.Fatalf("dialled a closed link: %v", err)
	}
	// Ended with Chrome's address unchanged: lost, to be connected again.
	if l := ChromeLinkStatus(file); !l.Lost(l.Chrome) || l.Lost("ws://127.0.0.1:1/devtools/browser/other") {
		t.Fatalf("lost: %+v", l)
	}
	// Nothing listening at the address (Chrome quit, or its switch is off):
	// closed, saying so, and not lost; nobody refused.
	chrome.ln.Close()
	if err := RunChromeLink(file); err == nil {
		t.Fatal("connected to nothing")
	}
	if l := ChromeLinkStatus(file); l.State != LinkClosed || l.Error == "" || l.Lost(l.Chrome) {
		t.Fatalf("not listening: %+v", l)
	}
}
