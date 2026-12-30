package engine

import (
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

// What a connection covers, the person's choice.
const (
	ModeVPN    = "vpn"    // every app, through a virtual network card
	ModeSystem = "system" // the programs that follow the system's proxy setting
	ModeProxy  = "proxy"  // only programs that are told the proxy's address; nothing on the computer changes
)

// Door is the proxy that other programs are told to use in ModeProxy.
type Door struct {
	HTTP  bool   `json:"http,omitempty"` // instead of SOCKS5
	Port  int    `json:"port"`
	Share bool   `json:"share,omitempty"` // other devices can use it, at this computer's address on the network
	User  string `json:"user,omitempty"`
	Pass  string `json:"pass,omitempty"`
	IP    string `json:"ip,omitempty"` // that address while it is open, never kept
}

const (
	usualPort = 21080
	home      = "127.0.0.1"
	doorNet   = "local-net" // the inbound for other devices
)

// tidied is the door as it is kept, or what is wrong with it.
func (d Door) tidied() (Door, error) {
	d.User, d.IP = strings.TrimSpace(d.User), ""
	switch {
	case d.Port < 1024 || d.Port > 65535:
		return d, errors.New("the port must be between 1024 and 65535")
	case (d.User == "") != (d.Pass == ""):
		return d, errors.New("a username and a password go together")
	case len(d.User) > 255 || len(d.Pass) > 255: // more does not fit into SOCKS5
		return d, errors.New("the username or the password is too long")
	case strings.Contains(d.User, ":"): // HTTP ends the name there
		return d, errors.New("the username cannot have a colon")
	}
	return d, nil
}

// at is the door on a line: with the address other devices reach it at, if they may.
func (d Door) at(l Line) Door {
	if d.IP = ""; d.Share {
		d.IP = l.IP
	}
	return d
}

// places are the addresses it listens on. Not simply all of the computer's: that would open it to other VPNs as well. This computer's
// own programs reach it at 127.0.0.1 in any case.
func (d Door) places() []string {
	if d.IP == "" {
		return []string{home}
	}
	return []string{home, d.IP}
}

type portTaken int

func (p portTaken) Error() string { return "another program uses port " + strconv.Itoa(int(p)) }

// free says why the door cannot open. No other port is taken in its place: programs have this one entered.
func (d Door) free() error {
	for _, ip := range d.places() {
		at := net.JoinHostPort(ip, strconv.Itoa(d.Port))
		// A program that listens on all addresses at once does not keep others from taking a single one. It answers, though.
		if c, err := net.DialTimeout("tcp", at, 500*time.Millisecond); err == nil {
			c.Close()
			return portTaken(d.Port)
		}
		l, err := net.Listen("tcp", at)
		if errors.Is(err, addrInUse) {
			return portTaken(d.Port)
		} else if err != nil {
			return errors.New("port " + strconv.Itoa(d.Port) + " cannot be opened on this computer")
		}
		l.Close()
	}
	return nil
}

func (d Door) inbounds() (out []obj) {
	for i, ip := range d.places() {
		in := obj{"tag": []string{"local", doorNet}[i], "listen": ip, "port": d.Port, "protocol": "mixed"}
		set := obj{"auth": "noauth", "udp": true}
		if d.HTTP {
			in["protocol"], set = "http", obj{}
		}
		if d.User != "" {
			set["accounts"] = []obj{{"user": d.User, "pass": d.Pass}}
			if !d.HTTP {
				set["auth"] = "password"
			}
		}
		in["settings"] = set
		out = append(out, in)
	}
	return out
}

// ownKey locks the ports where the app asks for something itself. They always lead through the tunnel, so with an open one any
// program could walk past the password of the door.
var ownKey = rand.Text()

func ownInbound(tag string, port int, key string) obj {
	set := obj{"auth": "noauth"}
	if key != "" {
		set = obj{"auth": "password", "accounts": []obj{{"user": "rah", "pass": key}}}
	}
	return obj{"tag": tag, "listen": "127.0.0.1", "port": port, "protocol": "mixed", "settings": set}
}

// mode is the person's choice. Files from before 1.4 know only whether it is the whole computer.
func (d *data) mode() string {
	switch {
	case !d.Browsers:
		return ModeVPN
	case d.Proxy:
		return ModeProxy
	}
	return ModeSystem
}

// setMode keeps browsersOnly right as well, for an older version that is put back.
func (d *data) setMode(m string) error {
	if m != ModeVPN && m != ModeSystem && m != ModeProxy {
		return errors.New("there is no such mode")
	}
	d.Browsers, d.Proxy = m != ModeVPN, m == ModeProxy
	return nil
}

func (d *data) door() Door {
	if d.Door == nil {
		return Door{Port: usualPort}
	}
	return *d.Door
}

func (a *App) setMode(m string) (err error) {
	changed := false
	a.store.change(func(d *data) { was := d.mode(); err = d.setMode(m); changed = err == nil && m != was })
	a.mu.Lock()
	again := m == ModeVPN && (a.declined || a.want && a.covers != "whole") // it was not to be had before, and is wanted after all
	a.mu.Unlock()
	if changed || again {
		a.remake(func() { a.declined = false })
	}
	return err
}

// setDoor keeps new settings of the proxy once it is clear that they can work.
func (a *App) setDoor(n Door) error {
	n, err := n.tidied()
	if err != nil {
		return err
	}
	var was Door
	inUse := false
	a.store.read(func(d *data) { was, inUse = d.door(), d.mode() == ModeProxy })
	if n == was {
		return nil
	}
	if !inUse || n.Port != was.Port { // the same one may be open already, by this app
		if err := n.free(); err != nil {
			return err
		}
	}
	if err := a.store.change(func(d *data) { d.Door = &n }); err != nil {
		return err
	}
	if inUse {
		a.remake(func() {})
	} else {
		a.set(func() {})
	}
	return nil
}
