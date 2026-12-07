package accountusage

// The Chrome link (owner direction 2026-12-07: "this private browser profile
// idea, one distinct profile per account, is not going to fly ... We need to
// be logged in on the main Chrome profile ... drop this Chrome profile per
// account idea ... main profile only"). The owner's everyday Chrome is read
// through Chrome's own remote-debugging switch (chrome://inspect/#remote-
// debugging, "Allow remote debugging for this browser instance"): Chrome
// then writes its address to DevToolsActivePort in its user data folder and
// asks "Allow remote debugging?" for every new connection. So one process,
// `tokenmaxr chrome-link`, makes the one connection and keeps it for as
// long as Chrome runs: Chrome asks once per Chrome start, not at every
// start or update of the app (the owner, 2026-12-04, of the same prompt:
// "use a persistent cdp bridge"). It is started apart from the app, so it
// outlives the app's restarts, and ends when Chrome closes the connection.
//
// The link relays whole debugging messages between Chrome and one client at
// a time (the app or a collection round) over a local TCP port: the client
// first sends the key from the link's state file, then each message as a
// 4-byte big-endian length and the message. It knows nothing of claude.ai;
// the client does everything (chrome_main.go), so an update of the app
// changes the reading without a new connection. The pages a client opened
// and left open are closed when it goes.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The link's states, in its state file.
const (
	// LinkAsking: Chrome is asking the owner "Allow remote debugging?".
	LinkAsking = "asking"
	// LinkOpen: connected; clients can use it.
	LinkOpen = "open"
	// LinkRefused: the owner did not allow it (or Chrome would not answer):
	// not asked again until Chrome restarts or the owner asks for it.
	LinkRefused = "refused"
	// LinkClosed: the connection ended (Chrome quit, or the link's process
	// ended), or nothing listened at Chrome's address (Error says so).
	LinkClosed = "closed"
)

// ChromeLink is the link's state file.
type ChromeLink struct {
	Pid  int    `json:"pid"`
	Port int    `json:"port,omitempty"`
	Key  string `json:"key,omitempty"`
	// State is one of the Link states; Chrome the address it is for
	// (DevToolsActivePort's two lines), so a new Chrome start is seen.
	State  string    `json:"state"`
	Chrome string    `json:"chrome"`
	Since  time.Time `json:"since"`
	Error  string    `json:"error,omitempty"`
}

// ErrNoChromeLink: no link to Chrome is open on this machine.
var ErrNoChromeLink = errors.New("no link to Chrome")

// ErrChromeDebugOff: Chrome's remote-debugging switch is off here (or Chrome
// is not running).
var ErrChromeDebugOff = errors.New("Chrome's remote debugging is off")

// ChromeUserData is the folder of the owner's everyday Chrome.
func ChromeUserData() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "Google", "Chrome", "User Data")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Google", "Chrome")
	}
	return filepath.Join(home, ".config", "google-chrome")
}

// ChromeDebugAddress is the address Chrome's remote-debugging switch gives
// its browser connection, from DevToolsActivePort: ErrChromeDebugOff when
// there is none.
func ChromeDebugAddress() (string, error) {
	b, err := os.ReadFile(filepath.Join(ChromeUserData(), devToolsPortFile))
	if err != nil || len(b) > 1024 {
		return "", ErrChromeDebugOff
	}
	lines := strings.Fields(string(b))
	if len(lines) != 2 {
		return "", ErrChromeDebugOff
	}
	port, err := strconv.Atoi(lines[0])
	if err != nil || port <= 0 || port > 65535 || !strings.HasPrefix(lines[1], "/devtools/browser/") {
		return "", ErrChromeDebugOff
	}
	return "ws://127.0.0.1:" + lines[0] + lines[1], nil
}

// ReadChromeLink reads the link's state file; a zero ChromeLink when none.
func ReadChromeLink(file string) ChromeLink {
	var l ChromeLink
	if b, err := os.ReadFile(file); err == nil && len(b) < 8<<10 {
		json.Unmarshal(b, &l)
	}
	return l
}

func writeChromeLink(file string, l ChromeLink) {
	if b, err := json.Marshal(l); err == nil {
		os.MkdirAll(filepath.Dir(file), 0o700)
		writeAtomic(file, append(b, '\n'))
	}
}

// Running reports whether the link's process still runs (asking or open).
func (l ChromeLink) Running() bool {
	return (l.State == LinkAsking || l.State == LinkOpen) && l.Pid > 0 && pidRunning(l.Pid)
}

// Lost reports whether the link was open, or asking, for Chrome's address
// and its connection ended with Chrome still writing that address: Chrome
// quit and left its file, or the link's process ended while Chrome runs.
// Only connecting again tells which.
func (l ChromeLink) Lost(address string) bool {
	return l.State == LinkClosed && l.Error == "" && l.Chrome == address
}

// Status is the link of file as it stands now: a link whose process has
// gone counts as closed.
func ChromeLinkStatus(file string) ChromeLink {
	l := ReadChromeLink(file)
	if (l.State == LinkAsking || l.State == LinkOpen) && !l.Running() {
		l.State = LinkClosed
	}
	return l
}

// StartChromeLink starts `exe chrome-link` apart from this process, so it
// outlives it, unless a link for the Chrome running now already runs. A
// refusal is not asked again for the same Chrome start unless again.
func StartChromeLink(exe, home, file string, again bool) error {
	address, err := ChromeDebugAddress()
	if err != nil {
		return err
	}
	l := ChromeLinkStatus(file)
	switch {
	case l.Running():
		return nil
	case l.Chrome == address && !again:
		return nil // asked once already for this Chrome start
	}
	cmd := exec.Command(exe, "chrome-link", "--home", home)
	detachCommand(cmd, true)
	if err := cmd.Start(); err != nil {
		// A job that keeps its processes (some terminals and schedulers):
		// started inside it, the link ends with the app.
		cmd = exec.Command(exe, "chrome-link", "--home", home)
		detachCommand(cmd, false)
		if err := cmd.Start(); err != nil {
			return errors.New("the link to Chrome did not start")
		}
	}
	// Recorded at once, so a second start in the next seconds sees it.
	writeChromeLink(file, ChromeLink{Pid: cmd.Process.Pid, State: LinkAsking, Chrome: address, Since: time.Now().UTC()})
	go cmd.Wait()
	return nil
}

// chromeLinkOwnIDs are the ids of the link's own calls (closing a client's
// pages), far above any client's.
const chromeLinkOwnIDs = 1 << 30

// RunChromeLink is `tokenmaxr chrome-link`: connect to Chrome (it asks the
// owner) and relay until Chrome closes the connection.
func RunChromeLink(file string) error {
	address, err := ChromeDebugAddress()
	if err != nil {
		return err
	}
	if l := ReadChromeLink(file); l.Pid != os.Getpid() && l.Running() && l.Chrome == address {
		return nil // another link holds it
	}
	me := ChromeLink{Pid: os.Getpid(), State: LinkAsking, Chrome: address, Since: time.Now().UTC()}
	writeChromeLink(file, me)
	// No deadline: Chrome answers once the owner has.
	ws, err := wsDial(context.Background(), address)
	if err != nil {
		me.State, me.Error, me.Since = LinkRefused, err.Error(), time.Now().UTC()
		if errors.Is(err, errNotListening) {
			// Chrome is not running, or its switch is off: nobody refused.
			me.State = LinkClosed
		}
		writeChromeLink(file, me)
		return err
	}
	ws.conn.SetDeadline(time.Time{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		ws.close()
		me.State, me.Error = LinkClosed, "no local port"
		writeChromeLink(file, me)
		return err
	}
	key := make([]byte, 24)
	rand.Read(key)
	me.State, me.Port, me.Key, me.Since = LinkOpen, ln.Addr().(*net.TCPAddr).Port, hex.EncodeToString(key), time.Now().UTC()
	writeChromeLink(file, me)

	r := &linkRelay{ws: ws, created: map[string]bool{}, creating: map[int]bool{}, closing: map[int]string{}, next: chromeLinkOwnIDs}
	done := make(chan struct{})
	go func() {
		r.fromChrome()
		close(done)
		ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			break
		}
		r.serve(c, me.Key)
	}
	<-done
	me.State, me.Since = LinkClosed, time.Now().UTC()
	writeChromeLink(file, me)
	return nil
}

// linkRelay is the link's one connection to Chrome and its client.
type linkRelay struct {
	ws *wsConn
	mu sync.Mutex
	// client is the client served now (nil when none).
	client net.Conn
	// creating are the client's Target.createTarget calls by id, created
	// the pages they made, closing the client's own closes by id.
	creating map[int]bool
	closing  map[int]string
	created  map[string]bool
	next     int
}

// linkIdle is how long a client may say nothing before it is dropped.
const linkIdle = 3 * time.Minute

// fromChrome passes everything Chrome says to the client, until Chrome
// closes the connection.
func (r *linkRelay) fromChrome() {
	for {
		msg, err := r.ws.read()
		if err != nil {
			return
		}
		var m struct {
			ID     int `json:"id"`
			Result struct {
				TargetID string `json:"targetId"`
			} `json:"result"`
		}
		json.Unmarshal(msg, &m)
		r.mu.Lock()
		if m.ID >= chromeLinkOwnIDs {
			r.mu.Unlock()
			continue
		}
		if m.ID != 0 && r.creating[m.ID] {
			delete(r.creating, m.ID)
			if m.Result.TargetID != "" {
				r.created[m.Result.TargetID] = true
			}
		}
		if t, ok := r.closing[m.ID]; ok && m.ID != 0 {
			delete(r.closing, m.ID)
			delete(r.created, t)
		}
		c := r.client
		r.mu.Unlock()
		if c != nil {
			if writeLinkMessage(c, msg) != nil {
				c.Close()
			}
		}
	}
}

// serve relays one client until it goes, then closes the pages it left.
func (r *linkRelay) serve(c net.Conn, key string) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(line)), []byte(key)) != 1 {
		return
	}
	r.mu.Lock()
	r.client = c
	r.mu.Unlock()
	for {
		c.SetReadDeadline(time.Now().Add(linkIdle))
		c.SetWriteDeadline(time.Time{})
		msg, err := readLinkMessage(br)
		if err != nil {
			break
		}
		var m struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				TargetID string `json:"targetId"`
			} `json:"params"`
		}
		if json.Unmarshal(msg, &m) != nil || m.ID <= 0 || m.ID >= chromeLinkOwnIDs {
			break
		}
		r.mu.Lock()
		switch m.Method {
		case "Target.createTarget":
			r.creating[m.ID] = true
		case "Target.closeTarget":
			r.closing[m.ID] = m.Params.TargetID
		}
		r.mu.Unlock()
		if r.ws.send(msg) != nil {
			break
		}
	}
	r.mu.Lock()
	r.client = nil
	left := make([]string, 0, len(r.created))
	for t := range r.created {
		left = append(left, t)
	}
	clear(r.created)
	clear(r.creating)
	clear(r.closing)
	for _, t := range left {
		r.next++
		b, _ := json.Marshal(map[string]any{"id": r.next, "method": "Target.closeTarget", "params": map[string]string{"targetId": t}})
		r.ws.send(b)
	}
	r.mu.Unlock()
}

// linkMax bounds one relayed message.
const linkMax = wsMaxMessage

func writeLinkMessage(w io.Writer, msg []byte) error {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(msg)))
	_, err := w.Write(append(n[:], msg...))
	return err
}

func readLinkMessage(r io.Reader) ([]byte, error) {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(n[:])
	if size == 0 || size > linkMax {
		return nil, errors.New("the link sent an unexpected message")
	}
	msg := make([]byte, size)
	if _, err := io.ReadFull(r, msg); err != nil {
		return nil, err
	}
	return msg, nil
}

// chromeLinkPipe is a client's end of the link (cdpPipe).
type chromeLinkPipe struct {
	conn net.Conn
	br   *bufio.Reader
}

func (p *chromeLinkPipe) send(b []byte) error     { return writeLinkMessage(p.conn, b) }
func (p *chromeLinkPipe) recv() ([]byte, error)   { return readLinkMessage(p.br) }
func (p *chromeLinkPipe) setDeadline(t time.Time) { p.conn.SetDeadline(t) }
func (p *chromeLinkPipe) close()                  { p.conn.Close() }

// dialChromeLink connects to the open link of file, as its one client (a
// client being served makes this one wait until ctx ends).
func dialChromeLink(ctx context.Context, file string) (*cdpConn, error) {
	l := ChromeLinkStatus(file)
	if l.State != LinkOpen || l.Port == 0 || l.Key == "" {
		return nil, ErrNoChromeLink
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(l.Port))
	if err != nil {
		return nil, ErrNoChromeLink
	}
	if _, err := conn.Write([]byte(l.Key + "\n")); err != nil {
		conn.Close()
		return nil, ErrNoChromeLink
	}
	return &cdpConn{ws: &chromeLinkPipe{conn: conn, br: bufio.NewReader(conn)}}, nil
}
