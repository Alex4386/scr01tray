// Package rtprelay is the pipe protocol between the companion and its voice helper
// (`libscr01pty.so voice`, under su). The helper owns what needs root or must
// outlive the app: the call's RTP sockets, the 20 ms uplink clock, and the
// sipserverDebug property, which it clears itself once a call is over even when
// the companion has died.
//
// A frame is [kind 1][port uint16 BE][length uint16 BE][payload].
package rtprelay

import (
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// MaxPayload bounds a frame's payload.
const MaxPayload = 2048

// Companion to helper.
const (
	KindKeepAlive = 'k' // the keepalive payload; port 0
	KindUplink    = 'u' // an uplink payload for a port
	KindMediaOn   = 'm'
	KindMediaOff  = 'x'
	KindArm       = 'a' // set sipserverDebug, when idle
	KindDisarm    = 'd' // clear it, once idle
)

// Helper to companion.
const (
	KindHello  = 'h' // once: Hello
	KindPacket = 'p' // a downlink RTP packet, RTCP already dropped
	KindProp   = 's' // the property's state: 1 byte, 1 for armed
	KindIMS    = 'i' // Samsung IMS's pid changed: the pid
	KindError  = 'e' // what failed, with errno names only
	KindStats  = 't' // while media is on: counters as text, ports and counts only
)

// Frame is one frame either way.
type Frame struct {
	Kind    byte
	Port    uint16
	Payload []byte
}

// Event is a frame from the helper.
type Event = Frame

var errTooLarge = errors.New("rtprelay: frame too large")

// Writer sends frames; it is safe for concurrent use.
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Write sends one frame.
func (w *Writer) Write(kind byte, port uint16, payload []byte) error {
	if len(payload) > MaxPayload {
		return errTooLarge
	}
	frame := make([]byte, 5+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint16(frame[1:], port)
	binary.BigEndian.PutUint16(frame[3:], uint16(len(payload)))
	copy(frame[5:], payload)
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.w.Write(frame)
	return err
}

// ReadFrame reads the next frame.
func ReadFrame(r io.Reader) (Frame, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Frame{}, err
	}
	length := binary.BigEndian.Uint16(header[3:])
	if length > MaxPayload {
		return Frame{}, errTooLarge
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	return Frame{Kind: header[0], Port: binary.BigEndian.Uint16(header[1:]), Payload: payload}, nil
}

// Hello is the helper's first frame.
type Hello struct {
	// Armed: the property is set already, e.g. by a helper this one replaced.
	Armed     bool
	ResetProp bool
	// Escaped: the helper left the app's cgroup, so Android killing the app spares it.
	Escaped bool
	IMSPid  string
}

func (h Hello) Encode() []byte {
	flag := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	resetprop := "missing"
	if h.ResetProp {
		resetprop = "found"
	}
	return []byte("armed=" + flag(h.Armed) + "\nresetprop=" + resetprop + "\nescaped=" + flag(h.Escaped) + "\nims=" + h.IMSPid + "\n")
}

func ParseHello(payload []byte) Hello {
	var h Hello
	for _, line := range strings.Split(string(payload), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "armed":
			h.Armed = value == "1"
		case "resetprop":
			h.ResetProp = value == "found"
		case "escaped":
			h.Escaped = value == "1"
		case "ims":
			h.IMSPid = value
		}
	}
	return h
}

// Client is the companion's end of a running helper.
type Client struct {
	stdin  io.WriteCloser
	frames *Writer
	events chan Event
	done   chan struct{}
	close  sync.Once
}

// NewClient talks to a helper over its stdin and stdout.
func NewClient(stdin io.WriteCloser, stdout io.Reader) *Client {
	c := &Client{stdin: stdin, frames: NewWriter(stdin), events: make(chan Event, 256), done: make(chan struct{})}
	go c.read(stdout)
	return c
}

// read delivers the helper's frames. Downlink packets are dropped when no one keeps
// up; any other frame waits for room.
func (c *Client) read(stdout io.Reader) {
	defer close(c.done)
	defer close(c.events)
	for {
		frame, err := ReadFrame(stdout)
		if err != nil {
			return
		}
		if frame.Kind == KindPacket {
			select {
			case c.events <- frame:
			default:
			}
			continue
		}
		c.events <- frame
	}
}

// Events are the helper's frames; the channel closes when the helper's stdout ends.
func (c *Client) Events() <-chan Event { return c.events }

// Done closes when the helper's stdout ends.
func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) KeepAlive(payload []byte) error { return c.frames.Write(KindKeepAlive, 0, payload) }

func (c *Client) Uplink(port uint16, payload []byte) error {
	return c.frames.Write(KindUplink, port, payload)
}

func (c *Client) MediaOn() error  { return c.frames.Write(KindMediaOn, 0, nil) }
func (c *Client) MediaOff() error { return c.frames.Write(KindMediaOff, 0, nil) }
func (c *Client) Arm() error      { return c.frames.Write(KindArm, 0, nil) }
func (c *Client) Disarm() error   { return c.frames.Write(KindDisarm, 0, nil) }

// Close closes the helper's stdin: it finishes any call, disarms and exits.
func (c *Client) Close() error {
	var err error
	c.close.Do(func() { err = c.stdin.Close() })
	return err
}

// errnoNames are the errors sockets and processes give here.
var errnoNames = map[syscall.Errno]string{
	syscall.EACCES:        "EACCES",
	syscall.EADDRINUSE:    "EADDRINUSE",
	syscall.EADDRNOTAVAIL: "EADDRNOTAVAIL",
	syscall.EAGAIN:        "EAGAIN",
	syscall.EBADF:         "EBADF",
	syscall.ECONNREFUSED:  "ECONNREFUSED",
	syscall.EHOSTUNREACH:  "EHOSTUNREACH",
	syscall.EINVAL:        "EINVAL",
	syscall.EMSGSIZE:      "EMSGSIZE",
	syscall.ENETDOWN:      "ENETDOWN",
	syscall.ENETUNREACH:   "ENETUNREACH",
	syscall.ENOBUFS:       "ENOBUFS",
	syscall.ENODEV:        "ENODEV",
	syscall.ENOENT:        "ENOENT",
	syscall.EPERM:         "EPERM",
	syscall.EPIPE:         "EPIPE",
}

// ErrnoName names err's errno, and never says more: a net error's text carries
// addresses. Without an errno it is "failed".
func ErrnoName(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return "failed"
	}
	if name, ok := errnoNames[errno]; ok {
		return name
	}
	return "errno " + strconv.Itoa(int(errno))
}
