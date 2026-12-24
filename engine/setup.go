package engine

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/miekg/dns"
)

// Setup is one combination of everything that can be varied about a config from this side, without touching the server.
// The zero value is the config exactly as its link says. What only the server decides (WebSocket or gRPC, TLS or not,
// REALITY or not) is covered by testing every config the server offers.
type Setup struct {
	Hello string `json:"hello,omitempty"` // how the TLS hello leaves: whole, or cut up in one of the ways below
	Name  string `json:"name,omitempty"`  // how the site's name is written, which is what a filter looks for
	Look  string `json:"look,omitempty"`  // the browser the hello imitates
	Mux   int    `json:"mux,omitempty"`   // how many pages share one connection, 0 for one each
	Mode  string `json:"mode,omitempty"`  // XHTTP mode
	H3    bool   `json:"h3,omitempty"`    // HTTP/3, over UDP
	Port  int    `json:"port,omitempty"`  // another of Cloudflare's ports
	Pool  int    `json:"pool,omitempty"`  // XHTTP: connections kept open, 0 for the core's 3
}

// Ways to send the hello. A filter reads the site's name in it; cut up, most filters do not find the name.
const (
	HelloSplit  = "split"  // several TLS records in one packet: no added delay
	HelloPieces = "pieces" // about 15 records in packets 1-3 ms apart
	HelloSlow   = "slow"   // 10-20 bytes every 10-20 ms, up to 2 s per connection: what most apps call "fragment"
	HelloTCP    = "tcp"    // whole as TLS, cut into small packets below it
)

// Ways to write the site's name.
const (
	NamePort = "port" // plain HTTP with the port in the Host line
	NameCase = "case" // mIxEd cAsE
	NameECH  = "ech"  // encrypted, with a key Cloudflare publishes
)

// fragment is how the hello is cut up, nil for whole. Every value is text: V2Box drops all of it over a single number.
func (s Setup) fragment() map[string]any {
	switch s.Hello {
	case HelloSplit:
		return map[string]any{"packets": "tlshello", "length": "100-200", "delay": "0"}
	case HelloPieces:
		return map[string]any{"packets": "tlshello", "length": "100-200", "delay": "1-3"}
	case HelloSlow:
		return map[string]any{"packets": "tlshello", "length": "10-20", "delay": "10-20"}
	case HelloTCP:
		return map[string]any{"packets": "1-1", "length": "100-200", "delay": "1-2"}
	}
	return nil
}

// xmux is how XHTTP shares its connections, nil for the core's own way.
func (s Setup) xmux() map[string]any {
	if s.Pool == 0 {
		return nil
	}
	return map[string]any{"maxConnections": s.Pool, "hMaxRequestTimes": "600-900", "hMaxReusableSecs": "1800-3000"}
}

// Words describes the setup for someone who knows the terms.
func (s Setup) Words() string {
	var w []string
	switch s.Hello {
	case "":
		w = append(w, "no fragment")
	default:
		f := s.fragment()
		w = append(w, fmt.Sprintf("fragment %v, %v, %v", f["packets"], f["length"], f["delay"]))
	}
	w = append(w, map[string]string{NamePort: "port in Host", NameCase: "mixed-case name", NameECH: "ECH"}[s.Name], s.Look, s.Mode)
	if s.H3 {
		w = append(w, "HTTP/3")
	}
	if s.Port > 0 {
		w = append(w, fmt.Sprintf("port %d", s.Port))
	}
	if s.Pool > 0 {
		w = append(w, fmt.Sprintf("%d connections", s.Pool))
	}
	if s.Mux > 0 {
		w = append(w, fmt.Sprintf("mux %d", s.Mux))
	} else {
		w = append(w, "no mux")
	}
	var out []string
	for _, x := range w {
		if x != "" {
			out = append(out, x)
		}
	}
	return strings.Join(out, ", ")
}

// doors lists the setups that decide whether a config gets through at all, likeliest first. The first two are tried on
// every config, the rest on those that stay silent.
func (l *Link) doors(front, ech bool) (out []Setup) {
	modes := func(base ...Setup) (more []Setup) {
		if l.Network == "xhttp" {
			for _, m := range []string{"packet-up", "stream-up", "stream-one"} {
				if m != l.mode {
					for _, b := range base {
						b.Mode = m
						more = append(more, b)
					}
				}
			}
		}
		return
	}
	switch {
	case l.Network == "hysteria" || l.Protocol == "ss":
		return []Setup{{}}
	case l.Security == "reality":
		out = []Setup{{}, {Look: "safari"}, {Look: "firefox"}, {Hello: HelloSplit}, {Hello: HelloTCP}}
		if l.canMux() {
			out = append(out, Setup{Mux: 8})
		}
		return append(out, modes(Setup{}, Setup{Look: "safari"})...)
	case l.Security == "tls":
		out = []Setup{{Hello: HelloSplit}, {}}
		if ech {
			out = append(out, Setup{Name: NameECH})
		}
		out = append(out, Setup{Hello: HelloTCP}, Setup{Hello: HelloPieces}, Setup{Hello: HelloSlow}, Setup{Name: NameCase},
			Setup{Hello: HelloSplit, Look: "firefox"}, Setup{Hello: HelloSplit, Look: "safari"}, Setup{Hello: HelloTCP, Name: NameCase})
		if l.Network == "xhttp" {
			out = append(out, Setup{H3: true})
			if ech {
				out = append(out, Setup{H3: true, Name: NameECH})
			}
		}
		if l.canMux() {
			out = append(out, Setup{Hello: HelloSplit, Mux: 8})
		}
		return append(out, modes(Setup{Hello: HelloSplit})...)
	case front && l.Network != "tcp":
		out = []Setup{{Name: NamePort}, {}, {Name: NameCase}}
		if l.canMux() {
			out = append(out, Setup{Name: NamePort, Mux: 8})
		}
		return append(out, modes(Setup{Name: NamePort})...)
	}
	if out = []Setup{{}}; l.canMux() {
		out = append(out, Setup{Mux: 8})
	}
	return out
}

// canMux: the core shares connections itself only for VLESS without a flow and for VMess.
func (l *Link) canMux() bool { return l.Protocol == "vless" && l.flow == "" || l.Protocol == "vmess" }

// knob is one setting and the values worth comparing.
type knob struct {
	name   string
	values []Setup // the base with this one setting changed
}

// knobs lists every single-setting change to base that fits the link, for finding what makes a working config faster.
func (l *Link) knobs(base Setup, front, ech bool) (out []knob) {
	add := func(name string, change ...func(*Setup)) {
		k := knob{name: name}
		for _, f := range change {
			s := base
			if f(&s); s != base {
				k.values = append(k.values, s)
			}
		}
		if len(k.values) > 0 {
			out = append(out, k)
		}
	}
	if l.canMux() {
		add("mux", func(s *Setup) { s.Mux = 8 }, func(s *Setup) { s.Mux = 0 }, func(s *Setup) { s.Mux = 32 })
	}
	if l.Security == "tls" && !base.H3 && l.Network != "hysteria" {
		add("hello", func(s *Setup) { s.Hello = "" }, func(s *Setup) { s.Hello = HelloSplit }, func(s *Setup) { s.Hello = HelloTCP },
			func(s *Setup) { s.Hello = HelloPieces }, func(s *Setup) { s.Hello = HelloSlow })
		if ech {
			add("name", func(s *Setup) { s.Name, s.Hello = NameECH, "" }, func(s *Setup) { s.Name = NameCase })
		} else {
			add("name", func(s *Setup) { s.Name = NameCase })
		}
	}
	if l.Security == "none" && front && l.Network != "tcp" {
		add("name", func(s *Setup) { s.Name = "" }, func(s *Setup) { s.Name = NamePort }, func(s *Setup) { s.Name = NameCase })
	}
	if (l.Security == "tls" && !base.H3 || l.Security == "reality") && l.Network != "hysteria" {
		add("look", func(s *Setup) { s.Look = "" }, func(s *Setup) { s.Look = "firefox" }, func(s *Setup) { s.Look = "safari" })
	}
	if l.Network == "xhttp" {
		add("mode", func(s *Setup) { s.Mode = "stream-up" }, func(s *Setup) { s.Mode = "packet-up" }, func(s *Setup) { s.Mode = "stream-one" })
		if l.Security == "tls" && front {
			add("http", func(s *Setup) { s.H3, s.Hello = true, "" })
		}
		add("pool", func(s *Setup) { s.Pool = 1 }, func(s *Setup) { s.Pool = 8 })
	}
	if front && l.Security == "tls" {
		var ports []func(*Setup)
		for _, p := range []int{443, 2053, 2083, 2087, 2096, 8443} {
			if p != l.Port {
				ports = append(ports, func(s *Setup) { s.Port = p })
			}
		}
		add("port", ports...)
	}
	return out
}

// take copies the setting a knob turned from one setup into another.
func (s Setup) take(name string, from Setup) Setup {
	switch name {
	case "mux":
		s.Mux = from.Mux
	case "hello":
		s.Hello = from.Hello
	case "name":
		s.Name = from.Name
		if from.Name == NameECH {
			s.Hello = ""
		}
	case "look":
		s.Look = from.Look
	case "mode":
		s.Mode = from.Mode
	case "http":
		s.H3, s.Hello = from.H3, from.Hello
	case "pool":
		s.Pool = from.Pool
	case "port":
		s.Port = from.Port
	}
	return s
}

// mixCase writes a name with every other letter large. Names are the same to a server either way.
func mixCase(s string) string {
	up := true
	return strings.Map(func(r rune) rune {
		if !unicode.IsLetter(r) {
			return r
		}
		up = !up
		if up {
			return unicode.ToUpper(r)
		}
		return unicode.ToLower(r)
	}, s)
}

// overHTTPS sends one packed question to a DNS-over-HTTPS server.
func overHTTPS(ctx context.Context, c *http.Client, server string, wire []byte) (*dns.Msg, error) {
	sep := "?"
	if strings.Contains(server, "?") {
		sep = "&"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", server+sep+"dns="+base64.RawURLEncoding.EncodeToString(wire), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-message")
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	a := new(dns.Msg)
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("answer %d", res.StatusCode)
	}
	return a, a.Unpack(body)
}

// askHTTPS checks that a DNS-over-HTTPS server answers.
func askHTTPS(ctx context.Context, dial dialFunc, server string) error {
	q := question("www.google.com")
	q.Id = 0
	wire, err := q.Pack()
	if err != nil {
		return err
	}
	_, err = overHTTPS(ctx, httpClient(dial, true, 7*time.Second), server, wire)
	return err
}

// echKey asks for the key that hides a domain's name in the hello, over an encrypted lookup. Cloudflare changes it now
// and then, so it is asked for again before each search and each connection. Empty when there is none.
func echKey(ctx context.Context, plain dialFunc, domain string) string {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(domain), dns.TypeHTTPS)
	q.Id = 0
	wire, err := q.Pack()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for _, r := range resolvers {
		c := httpClient(func(ctx context.Context, network, _ string) (net.Conn, error) { return plain(ctx, network, r+":443") }, true, 3*time.Second)
		a, err := overHTTPS(ctx, c, "https://cloudflare-dns.com/dns-query", wire)
		if err != nil {
			continue
		}
		for _, rr := range a.Answer {
			if h, ok := rr.(*dns.HTTPS); ok {
				for _, v := range h.Value {
					if e, ok := v.(*dns.SVCBECHConfig); ok {
						return base64.StdEncoding.EncodeToString(e.ECH)
					}
				}
			}
		}
		return ""
	}
	return ""
}
