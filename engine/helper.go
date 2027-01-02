package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

// Version is shown in the app.
var Version = "1.7.0" // a test builds one that thinks it is older

// helperVersion changes when the helper's own work changes. Only then is it installed again, which asks for permission.
const helperVersion = "18"

// The helper is this same program, running with the rights to carry the whole computer's traffic. It listens on a
// local channel that only people signed in at this computer can open (on the Mac only the one who installed it), and
// knows six commands. Another program of the same person could still ask for a tunnel of its own while none is up; it
// could as well change the app's stored configs, so that line is not defended here.
type request struct {
	Cmd  string `json:"cmd"` // hello, begin, start, swap, stop, pings
	Spec *Spec  `json:"spec,omitempty"`
	Way  string `json:"way,omitempty"` // which tunnel to swap, the main one when empty

	// For "pings", see lendEcho: the server, the network card and the port that asks.
	Addr  string `json:"addr,omitempty"`
	Iface string `json:"iface,omitempty"`
	Port  int    `json:"port,omitempty"`
}

type reply struct {
	Error   string    `json:"error,omitempty"`
	Version string    `json:"version,omitempty"`
	Port    int       `json:"port,omitempty"` // where the helper takes the pings
	Log     []logLine `json:"log,omitempty"`  // what the helper has to say to this person since the last answer
}

var (
	errNoHelper  = errors.New("the helper does not answer")
	errOldHelper = errors.New("the helper is an older copy")
)

// ErrDeclined means the person said no to the system's permission question.
var ErrDeclined = errors.New("permission was not given")

// stopServing ends a running tunnel when the system stops the helper.
var stopServing = func() {}

// serveHelper answers one app at a time. When the app goes away, by quitting or by crashing, the tunnel goes with it,
// so the computer is never left behind a connection nobody controls.
func serveHelper(l net.Listener) error {
	journal.helper, journal.kept = true, map[string][]logLine{}
	if self, err := os.Executable(); err == nil {
		catchCrash(self + ".crash") // only the system can write there
	}
	note("helper %s starts", helperVersion)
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
			who := caller(c) // the person, not the program: what is said about a crashed app is for its next run
			if who == "" {
				return
			}
			defer func() {
				mu.Lock()
				defer mu.Unlock()
				if owner == c && live != nil {
					live.Stop()
					live, owner = nil, nil
					note("helper: the app went away, tunnel taken down")
				}
			}()
			var endPings func() // of those this channel has, see lendEcho
			defer func() {
				if endPings != nil {
					endPings()
				}
			}()
			in, out := bufio.NewScanner(c), json.NewEncoder(c)
			in.Buffer(nil, 256<<10) // one request per line, and no program can fill the memory with one
			for in.Scan() {
				var q request
				if json.Unmarshal(in.Bytes(), &q) != nil {
					return
				}
				var err error
				port, t0 := 0, time.Now()
				mu.Lock()
				switch {
				case q.Cmd == "hello":
				case q.Cmd == "pings" && endPings == nil:
					port, endPings, err = lendEcho(q.Addr, q.Iface, q.Port)
				case q.Cmd == "begin":
					// A start follows. What is nobody's yet goes ahead of it: that may be why the last one brought the helper down,
					// and the next one may do the same.
					if live == nil {
						claim(who)
					}
				case live != nil && owner != c:
					// A running tunnel belongs to the window that started it. Nothing else may move or stop it.
					err = errors.New("another copy of Rah is connected")
				case q.Cmd == "start" && q.Spec != nil:
					if live != nil {
						live.Stop()
						live = nil
					}
					claim(who)
					if live, err = StartLive(*q.Spec); err == nil {
						owner = c
					}
				case q.Cmd == "swap" && q.Spec != nil:
					if live == nil {
						err = errors.New("not connected")
					} else {
						err = live.Swap(*q.Spec, q.Way)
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
				heard.turn(q.Cmd == "stop" && err == nil)
				r := reply{Version: helperVersion, Port: port}
				if err != nil {
					r.Error = err.Error()
					noteFor(who, "helper: %s failed after %.1f s: %v", q.Cmd, time.Since(t0).Seconds(), err)
				} else if q.Cmd != "hello" && q.Cmd != "begin" && q.Cmd != "pings" {
					noteFor(who, "helper: %s done in %.1f s", q.Cmd, time.Since(t0).Seconds())
				}
				r.Log = fetched(who)
				if out.Encode(r) != nil {
					returned(who, r.Log)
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
	r, err := h.ask(context.Background(), request{Cmd: "hello"}, 5*time.Second)
	if err != nil {
		c.Close()
		return nil, err
	}
	if r.Version != helperVersion {
		c.Close()
		return nil, errOldHelper // this one is installed over it
	}
	return h, nil
}

// ask sends one request. When ctx ends first the channel is closed, and the helper takes the tunnel down.
func (h *helperLink) ask(ctx context.Context, q request, limit time.Duration) (r reply, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	defer context.AfterFunc(ctx, func() { h.c.Close() })()
	h.c.SetDeadline(time.Now().Add(limit))
	if err = h.out.Encode(q); err != nil {
		return
	}
	if err = h.in.Decode(&r); err != nil {
		return
	}
	for _, e := range r.Log {
		record("", e)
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
