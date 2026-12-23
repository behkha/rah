package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"
)

// Version is shown in the app.
const Version = "1.0.0"

// helperVersion changes when the helper's own work changes. Only then is it installed again, which asks for permission.
const helperVersion = "3"

// The helper is this same program, running with the rights to carry the whole computer's traffic. It listens on a
// local channel that only the person who installed it can open, and knows four commands.
type request struct {
	Cmd  string `json:"cmd"` // hello, start, swap, stop
	Spec *Spec  `json:"spec,omitempty"`
}

type reply struct {
	Error   string `json:"error,omitempty"`
	Version string `json:"version,omitempty"`
}

var errNoHelper = errors.New("the helper is not installed")

// ErrDeclined means the person said no to the system's permission question.
var ErrDeclined = errors.New("permission was not given")

// stopServing ends a running tunnel when the system stops the helper.
var stopServing = func() {}

// serveHelper answers one app at a time. When the app goes away, by quitting or by crashing, the tunnel goes with it,
// so the computer is never left behind a connection nobody controls.
func serveHelper(l net.Listener) error {
	forgetNameServer()
	var mu sync.Mutex
	var live *Live
	var owner net.Conn
	stopServing = func() {
		mu.Lock()
		defer mu.Unlock()
		if live != nil {
			live.Stop()
			live, owner = nil, nil
		}
	}
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			defer func() {
				mu.Lock()
				defer mu.Unlock()
				if owner == c && live != nil {
					live.Stop()
					live, owner = nil, nil
				}
			}()
			in, out := json.NewDecoder(bufio.NewReader(c)), json.NewEncoder(c)
			for {
				var q request
				if in.Decode(&q) != nil {
					return
				}
				var err error
				mu.Lock()
				switch {
				case q.Cmd == "hello":
				case q.Cmd == "start" && q.Spec != nil:
					if live != nil {
						live.Stop()
						live = nil
					}
					if live, err = StartLive(*q.Spec); err == nil {
						owner = c
					}
				case q.Cmd == "swap" && q.Spec != nil:
					if live == nil {
						err = errors.New("not connected")
					} else {
						err = live.Swap(*q.Spec)
					}
				case q.Cmd == "stop":
					if live != nil {
						live.Stop()
						live, owner = nil, nil
					}
				default:
					err = errors.New("unknown command")
				}
				mu.Unlock()
				r := reply{Version: helperVersion}
				if err != nil {
					r.Error = err.Error()
				}
				if out.Encode(r) != nil {
					return
				}
			}
		}()
	}
}

// helperLink is the app's end of the channel.
type helperLink struct {
	mu  sync.Mutex
	c   net.Conn
	in  *json.Decoder
	out *json.Encoder
}

func openHelper() (*helperLink, error) {
	c, err := dialHelper()
	if err != nil {
		return nil, errNoHelper
	}
	h := &helperLink{c: c, in: json.NewDecoder(bufio.NewReader(c)), out: json.NewEncoder(c)}
	r, err := h.ask(request{Cmd: "hello"}, 5*time.Second)
	if err != nil {
		c.Close()
		return nil, err
	}
	if r.Version != helperVersion {
		c.Close()
		return nil, errNoHelper // an older copy: install this one over it
	}
	return h, nil
}

func (h *helperLink) ask(q request, limit time.Duration) (r reply, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.c.SetDeadline(time.Now().Add(limit))
	if err = h.out.Encode(q); err != nil {
		return
	}
	if err = h.in.Decode(&r); err != nil {
		return
	}
	if r.Error != "" {
		err = errors.New(r.Error)
	}
	return
}

func (h *helperLink) close() { h.c.Close() }

// HelperReady says whether this version's helper is installed and answering.
func HelperReady() bool {
	h, err := openHelper()
	if err != nil {
		return false
	}
	h.close()
	return true
}

// waitHelper gives a freshly installed helper a moment to come up.
func waitHelper() error {
	for range 100 {
		if HelperReady() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the helper was installed but does not answer")
}
