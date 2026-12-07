package accountusage

// A small client for a browser's own debugging connection (the Chrome
// DevTools Protocol over a WebSocket), enough to open one page in a browser
// this collector started and read one answer the page loads. It only ever
// connects to this machine (127.0.0.1), to a browser started by claude_web.go.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const wsMaxMessage = 32 << 20

type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	// mu keeps whole frames apart when two goroutines write (the Chrome
	// link answers pings while it relays).
	mu sync.Mutex
}

// cdpPipe carries whole debugging messages to and from a browser: its own
// WebSocket (wsConn), or the Chrome link's relay (chromeLinkPipe).
type cdpPipe interface {
	send([]byte) error
	recv() ([]byte, error)
	setDeadline(time.Time)
	close()
}

func (w *wsConn) send(b []byte) error     { return w.frame(0x1, b) }
func (w *wsConn) recv() ([]byte, error)   { return w.read() }
func (w *wsConn) setDeadline(t time.Time) { w.conn.SetDeadline(t) }

// errNotListening: nothing listens at the browser's address.
var errNotListening = errors.New("browser connection refused")

func wsDial(ctx context.Context, raw string) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ws" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return nil, errors.New("browser connection is not local")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, errNotListening
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		conn.Close()
		return nil, errors.New("browser connection failed")
	}
	key := base64.StdEncoding.EncodeToString(nonce)
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		u.RequestURI(), u.Host, key); err != nil {
		conn.Close()
		return nil, errors.New("browser connection failed")
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		return nil, errors.New("browser connection failed")
	}
	resp.Body.Close()
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		conn.Close()
		return nil, errors.New("browser refused the connection")
	}
	return &wsConn{conn: conn, br: br}, nil
}

func (w *wsConn) close() { w.conn.Close() }

func (w *wsConn) frame(opcode byte, payload []byte) error {
	head := []byte{0x80 | opcode}
	switch n := len(payload); {
	case n < 126:
		head = append(head, 0x80|byte(n))
	case n <= 0xffff:
		head = append(head, 0x80|126, byte(n>>8), byte(n))
	default:
		head = append(head, 0x80|127)
		head = binary.BigEndian.AppendUint64(head, uint64(n))
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	out := append(head, mask...)
	for i, b := range payload {
		out = append(out, b^mask[i%4])
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.conn.Write(out)
	return err
}

// read returns the next whole text or binary message.
func (w *wsConn) read() ([]byte, error) {
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return nil, err
		}
		fin, opcode, n := h[0]&0x80 != 0, h[0]&0x0f, uint64(h[1]&0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if h[1]&0x80 != 0 || n > wsMaxMessage || uint64(len(msg))+n > wsMaxMessage {
			return nil, errors.New("browser sent an unexpected frame")
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(w.br, payload); err != nil {
			return nil, err
		}
		switch opcode {
		case 0x8:
			return nil, io.EOF
		case 0x9:
			if err := w.frame(0xA, payload); err != nil {
				return nil, err
			}
			continue
		case 0xA:
			continue
		}
		msg = append(msg, payload...)
		if fin {
			return msg, nil
		}
	}
}

// cdpConn is one page's debugging session: calls are answered in order, and
// everything else the browser says goes to onEvent. On a connection to the
// whole browser (the Chrome link), session is the page it speaks to
// (Target.attachToTarget, flat): its calls carry it, and only that page's
// answers and events are its own.
type cdpConn struct {
	ws      cdpPipe
	next    int
	session string
	onEvent func(method string, params json.RawMessage)
}

type cdpMessage struct {
	ID        int             `json:"id"`
	SessionID string          `json:"sessionId"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *cdpConn) deadline(ctx context.Context) {
	if dl, ok := ctx.Deadline(); ok {
		c.ws.setDeadline(dl)
	} else {
		c.ws.setDeadline(time.Now().Add(time.Minute))
	}
}

func (c *cdpConn) readOne(ctx context.Context) (*cdpMessage, error) {
	c.deadline(ctx)
	raw, err := c.ws.recv()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("browser stopped answering")
	}
	var m cdpMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, errors.New("browser sent an unreadable answer")
	}
	if m.ID == 0 && m.Method != "" && c.onEvent != nil && m.SessionID == c.session {
		c.onEvent(m.Method, m.Params)
	}
	return &m, nil
}

func (c *cdpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.next++
	id := c.next
	if params == nil {
		params = struct{}{}
	}
	msg := map[string]any{"id": id, "method": method, "params": params}
	if c.session != "" {
		msg["sessionId"] = c.session
	}
	req, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	c.deadline(ctx)
	if err := c.ws.send(req); err != nil {
		return nil, errors.New("browser stopped answering")
	}
	for {
		m, err := c.readOne(ctx)
		if err != nil {
			return nil, err
		}
		if m.ID != id || m.SessionID != c.session {
			continue
		}
		if m.Error != nil {
			return nil, errors.New("browser refused " + method)
		}
		return m.Result, nil
	}
}

// wait reads events until done reports true or ctx ends.
func (c *cdpConn) wait(ctx context.Context, done func() bool) error {
	for !done() {
		if _, err := c.readOne(ctx); err != nil {
			return err
		}
	}
	return nil
}
