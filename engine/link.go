// Package engine finds the best way out of the current network for a person's own configs and keeps
// the connection on it. It has no user interface: the window and the command line both drive it.
package engine

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Link is one share link, parsed.
type Link struct {
	Raw      string `json:"raw"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"` // vless, trojan, vmess, hysteria2, ss
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Network  string `json:"network"`  // tcp, ws, grpc, xhttp, httpupgrade, hysteria
	Security string `json:"security"` // none, tls, reality
	Sub      string `json:"-"`        // address of the subscription it came with, empty when it was added by hand

	secret, sni, host, path, serviceName, mode, alpn, fp, flow, headerType, encryption string
	publicKey, shortID, spiderX, mldsa                                                 string
	obfs, obfsPassword, up, down, cipher, pinned                                       string
	alterID                                                                            int
	pings                                                                              bool   // Hysteria2 inside pings, see echo.go
	zone                                                                               string // inside questions for names in this zone, see lookup.go
	extra                                                                              json.RawMessage
}

var networks = map[string]string{"": "tcp", "tcp": "tcp", "raw": "tcp", "ws": "ws", "websocket": "ws", "grpc": "grpc",
	"gun": "grpc", "xhttp": "xhttp", "splithttp": "xhttp", "httpupgrade": "httpupgrade"}

// ParseLink reads one vless://, trojan://, vmess://, hysteria2:// or ss:// link.
func ParseLink(raw string) (*Link, error) {
	raw = strings.TrimSpace(raw)
	scheme, _, ok := strings.Cut(raw, "://")
	if !ok {
		return nil, errors.New("not a config link")
	}
	var l *Link
	var err error
	switch strings.ToLower(scheme) {
	case "vless", "trojan":
		l, err = parseURL(raw)
	case "vmess":
		l, err = parseVMess(raw)
	case "hysteria2", "hy2":
		l, err = parseHysteria(raw)
	case "ss":
		l, err = parseShadowsocks(raw)
	default:
		return nil, fmt.Errorf("%s links are not supported", scheme)
	}
	if err != nil {
		return nil, err
	}
	l.Raw = raw
	if l.secret == "" {
		return nil, errors.New("the link has no user ID or password")
	}
	if l.Address == "" || l.Port < 1 || l.Port > 65535 {
		return nil, errors.New("the link has no server address or port")
	}
	if l.Name == "" {
		l.Name = fmt.Sprintf("%s %d", l.Network, l.Port)
	}
	return l, nil
}

func parseURL(raw string) (*Link, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("the link is damaged")
	}
	q := u.Query()
	port, _ := strconv.Atoi(u.Port())
	l := &Link{Protocol: strings.ToLower(u.Scheme), Address: u.Hostname(), Port: port, Name: u.Fragment,
		Security: strings.ToLower(q.Get("security")), secret: u.User.Username(), sni: first(q.Get("sni"), q.Get("peer")),
		host: q.Get("host"), path: q.Get("path"), serviceName: q.Get("serviceName"), mode: q.Get("mode"),
		alpn: q.Get("alpn"), fp: q.Get("fp"), flow: q.Get("flow"), headerType: q.Get("headerType"),
		encryption: first(q.Get("encryption"), "none"), publicKey: q.Get("pbk"), shortID: q.Get("sid"),
		spiderX: q.Get("spx"), mldsa: q.Get("pqv"), pinned: q.Get("pcs")}
	if a := q.Get("authority"); a != "" && l.host == "" {
		l.host = a
	}
	if l.Security == "" {
		l.Security = "none"
		if l.Protocol == "trojan" {
			l.Security = "tls"
		}
	}
	if l.Security != "none" && l.Security != "tls" && l.Security != "reality" {
		return nil, fmt.Errorf("security %q is not supported", l.Security)
	}
	if l.Security == "reality" && l.publicKey == "" {
		return nil, errors.New("the REALITY link has no public key")
	}
	if t := strings.ToLower(q.Get("type")); t == "kcp" || t == "mkcp" {
		if l.zone, err = zoneIn(q.Get("fm")); err != nil {
			return nil, err
		}
		l.Network, l.Address = "kcp", l.zone // the server is never dialled: its zone is all the name servers need
	} else if l.Network, err = network(t); err != nil {
		return nil, err
	}
	if x := q.Get("extra"); x != "" {
		if !json.Valid([]byte(x)) {
			return nil, errors.New("the link's extra settings are damaged")
		}
		l.extra = json.RawMessage(x)
	}
	// "host=name:2086" is a trick against a name filter. The app knows it as one of its ways, so the name is kept bare.
	if h, p, ok := strings.Cut(l.host, ":"); ok && p == strconv.Itoa(l.Port) && l.CanFront() {
		l.host = h
	}
	return l, nil
}

// zoneIn reads which zone a link travels in, in the core's own words ("finalmask"). mKCP goes no other way here.
func zoneIn(text string) (string, error) {
	var m struct {
		UDP []struct {
			Type     string `json:"type"`
			Settings struct {
				Domains []struct {
					Names []string `json:"names"`
				} `json:"domains"`
			} `json:"settings"`
		} `json:"udp"`
	}
	if text != "" && json.Unmarshal([]byte(text), &m) != nil {
		return "", errors.New("the link's finalmask settings are damaged")
	}
	if len(m.UDP) != 1 || m.UDP[0].Type != "xdns" || len(m.UDP[0].Settings.Domains) == 0 || len(m.UDP[0].Settings.Domains[0].Names) == 0 {
		return "", errors.New("mKCP is supported inside DNS only")
	}
	return m.UDP[0].Settings.Domains[0].Names[0], nil
}

func network(t string) (string, error) {
	n, ok := networks[strings.ToLower(t)]
	if !ok {
		return "", fmt.Errorf("transport %q is not supported", t)
	}
	return n, nil
}

func parseVMess(raw string) (*Link, error) {
	body, _, _ := strings.Cut(raw[len("vmess://"):], "#")
	data, err := decodeBase64(body)
	if err != nil {
		return nil, errors.New("the vmess link is damaged")
	}
	var j map[string]any
	if json.Unmarshal(data, &j) != nil {
		return nil, errors.New("the vmess link is damaged")
	}
	s := func(k string) string {
		switch v := j[k].(type) {
		case string:
			return v
		case float64:
			return strconv.Itoa(int(v))
		}
		return ""
	}
	port, _ := strconv.Atoi(s("port"))
	l := &Link{Protocol: "vmess", Address: s("add"), Port: port, Name: s("ps"), Security: "none", secret: s("id"),
		sni: s("sni"), host: s("host"), path: s("path"), alpn: s("alpn"), fp: s("fp"), headerType: s("type"),
		cipher: first(s("scy"), "auto")}
	if aid := s("aid"); aid != "" && aid != "0" {
		return nil, errors.New("this vmess link uses the old alterId format, which the core no longer speaks")
	}
	if t := s("tls"); t == "tls" {
		l.Security = "tls"
	} else if t != "" && t != "none" {
		return nil, fmt.Errorf("security %q is not supported", t)
	}
	if l.Network, err = network(s("net")); err != nil {
		return nil, err
	}
	if l.Network == "grpc" {
		l.serviceName, l.mode, l.headerType = l.path, s("type"), ""
	}
	return l, nil
}

func parseHysteria(raw string) (*Link, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("the link is damaged")
	}
	q := u.Query()
	port, _ := strconv.Atoi(u.Port())
	if port == 0 {
		port = 443
	}
	secret := u.User.Username()
	if p, ok := u.User.Password(); ok {
		secret += ":" + p
	}
	l := &Link{Protocol: "hysteria2", Address: u.Hostname(), Port: port, Name: u.Fragment, Network: "hysteria",
		Security: "tls", secret: secret, sni: q.Get("sni"), obfs: q.Get("obfs"), obfsPassword: q.Get("obfs-password"),
		up: q.Get("up"), down: q.Get("down"), pinned: first(q.Get("pcs"), q.Get("pinSHA256"))}
	if err := l.masks(q.Get("fm")); err != nil {
		return nil, err
	}
	if l.obfs != "" && l.obfs != "none" && l.obfs != "salamander" {
		return nil, fmt.Errorf("hysteria2 obfuscation %q is not supported", l.obfs)
	}
	return l, nil
}

// masks reads what a Hysteria2 link says its packets travel in, in the core's own words ("finalmask").
func (l *Link) masks(text string) error {
	var m struct {
		UDP []struct {
			Type     string `json:"type"`
			Settings struct {
				Password string `json:"password"`
			} `json:"settings"`
		} `json:"udp"`
	}
	if text == "" {
		return nil
	}
	if json.Unmarshal([]byte(text), &m) != nil {
		return errors.New("the link's finalmask settings are damaged")
	}
	for i, x := range m.UDP {
		switch {
		case x.Type == "salamander":
			l.obfs, l.obfsPassword = x.Type, x.Settings.Password
		case x.Type == "xicmp" && i == len(m.UDP)-1: // the last one is the outermost, and there is nothing around a ping
			l.pings = true
		default:
			return fmt.Errorf("hysteria2 inside %q is not supported", x.Type)
		}
	}
	return nil
}

func parseShadowsocks(raw string) (*Link, error) {
	body, name, _ := strings.Cut(raw[len("ss://"):], "#")
	name, _ = url.PathUnescape(name)
	body, query, _ := strings.Cut(body, "?")
	if strings.Contains(query, "plugin=") {
		return nil, errors.New("shadowsocks plugins are not supported")
	}
	if !strings.Contains(body, "@") {
		data, err := decodeBase64(body)
		if err != nil {
			return nil, errors.New("the shadowsocks link is damaged")
		}
		body = string(data)
	}
	at := strings.LastIndex(body, "@")
	if at < 0 {
		return nil, errors.New("the shadowsocks link is damaged")
	}
	user, server := body[:at], strings.TrimSuffix(body[at+1:], "/")
	if !strings.Contains(user, ":") {
		if data, err := decodeBase64(user); err == nil {
			user = string(data)
		}
	} else if dec, err := url.PathUnescape(user); err == nil {
		user = dec
	}
	method, password, ok := strings.Cut(user, ":")
	ap, err := url.Parse("ss://" + server)
	if !ok || err != nil {
		return nil, errors.New("the shadowsocks link is damaged")
	}
	port, _ := strconv.Atoi(ap.Port())
	return &Link{Protocol: "ss", Address: ap.Hostname(), Port: port, Name: name, Network: "tcp", Security: "none",
		secret: password, cipher: method}, nil
}

// plainText is a pasted text or a subscription answer, taken out of its Base64 if it is in one.
func plainText(text string) string {
	if !strings.Contains(text, "://") {
		if data, err := decodeBase64(strings.Join(strings.Fields(text), "")); err == nil {
			return string(data)
		}
	}
	return text
}

// ParseLinks reads every config link in a pasted text or a subscription answer (plain or base64). Lines that
// look like a link but cannot be used come back in bad, with the reason.
func ParseLinks(text string) (links []*Link, bad []BadLine) {
	text = plainText(text)
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "://") || seen[line] {
			continue
		}
		seen[line] = true
		if l, err := ParseLink(line); err != nil {
			name := line
			if _, n, ok := strings.Cut(line, "#"); ok {
				name, _ = url.PathUnescape(n)
			} else if len(name) > 24 {
				name = name[:24]
			}
			bad = append(bad, BadLine{Name: name, Reason: err.Error()})
		} else {
			links = append(links, l)
		}
	}
	return links, bad
}

// BadLine is a pasted line that could not be used.
type BadLine struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Key identifies a config apart from its name and, behind Cloudflare, its address: links that differ only in
// the Cloudflare address are one config with several known addresses.
func (l *Link) Key() string {
	addr := l.Address
	if l.CanFront() && (isCloudflare(addr) || addr == l.domain()) {
		addr = ""
	}
	mode := l.mode
	if l.Network == "xhttp" {
		mode = "" // the app tries the modes itself
	}
	carrier := l.Network
	if l.pings {
		carrier = "pings" // over UDP it would be another config
	}
	h := sha256.Sum256([]byte(strings.Join([]string{l.Protocol, addr, strconv.Itoa(l.Port), carrier, l.Security, l.secret,
		l.serverName(), l.hostHeader(), l.path, l.serviceName, mode, l.flow, l.publicKey, l.shortID, l.obfsPassword, l.cipher}, "\x00")))
	return hex.EncodeToString(h[:6])
}

// domain is the name Cloudflare needs to keep seeing once the address is a bare IP.
func (l *Link) domain() string {
	d := first(l.host, l.sni)
	if d == "" && !isIP(l.Address) {
		d = l.Address
	}
	if h, _, ok := strings.Cut(d, ":"); ok {
		d = h
	}
	return d
}

func (l *Link) serverName() string {
	if l.sni != "" {
		return l.sni
	}
	return l.domain()
}

func (l *Link) hostHeader() string { return first(l.host, l.domain()) }

// CanFront says whether the link's kind can pass through a CDN at all.
func (l *Link) CanFront() bool {
	if l.Security == "reality" || l.Network == "hysteria" || l.Network == "tcp" || l.Protocol == "ss" || l.zone != "" || l.domain() == "" {
		return false
	}
	if l.Security == "tls" {
		return cfHTTPSPorts[l.Port]
	}
	return cfHTTPPorts[l.Port]
}

// carriesQUIC says whether browsers may use QUIC inside it. Inside pings they may not: downloads ran at 36 and 81 Mbit/s with it and at
// 120 without.
func (l *Link) carriesQUIC() bool { return l.Network == "hysteria" && !l.pings }

// Kind is the sort of connection it makes, in the word people know it by.
func (l *Link) Kind() string {
	switch {
	case l.Security == "reality":
		return "REALITY"
	case l.Protocol == "ss":
		return "Shadowsocks"
	case l.pings:
		return "ICMP"
	case l.zone != "":
		return "DNS"
	}
	return map[string]string{"tcp": "TCP", "ws": "WebSocket", "grpc": "gRPC", "xhttp": "XHTTP", "httpupgrade": "HTTPUpgrade",
		"hysteria": "Hysteria2"}[l.Network]
}

// Label describes the link by what it is, for configs that carry several names.
func (l *Link) Label() string {
	if l.pings || l.zone != "" { // these have no port
		return l.Kind()
	}
	return fmt.Sprintf("%s %d", l.Kind(), l.Port)
}

// ForOtherApps is the link's text for one route, with its settings, to use in another app. What a link cannot carry
// (mux, and in a vmess link the fragment) is said beside it.
func (r Route) ForOtherApps(name string) string {
	l, addr := r.Link, r.addr()
	if l.zone != "" { // nothing about it changes from network to network
		raw, _, _ := strings.Cut(l.Raw, "#")
		return raw + "#" + url.PathEscape(name)
	}
	port := first2(r.Setup.Port, l.Port)
	host, sni := l.host, l.serverName()
	switch r.Setup.Name {
	case NamePort:
		host = joinHostPort(l.domain(), port)
	case NameCase:
		host, sni = mixCase(l.hostHeader()), mixCase(sni)
	}
	if l.Protocol == "vmess" {
		body, _, _ := strings.Cut(l.Raw[len("vmess://"):], "#")
		data, err := decodeBase64(body)
		var j map[string]any
		if err != nil || json.Unmarshal(data, &j) != nil {
			return l.Raw
		}
		j["add"], j["port"], j["ps"], j["host"] = addr, strconv.Itoa(port), name, first(host, l.domain())
		if l.Security == "tls" {
			j["sni"], j["fp"] = sni, r.look()
		}
		out, _ := json.Marshal(j)
		return "vmess://" + base64.StdEncoding.EncodeToString(out)
	}
	u, err := url.Parse(l.Raw)
	if err != nil || l.Protocol == "ss" {
		return l.Raw
	}
	q := u.Query()
	put := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	if l.Network != "hysteria" {
		if l.Network != "grpc" && l.Network != "tcp" {
			put("host", first(host, l.domain()))
		}
		if l.Security == "tls" {
			put("sni", sni)
			if r.Setup.H3 {
				put("alpn", "h3")
			}
			if r.Setup.Name == NameECH {
				put("ech", r.ECH)
			}
		}
		if l.Security != "none" && !r.Setup.H3 {
			put("fp", r.look())
		}
		put("mode", r.Setup.Mode)
		if m := r.Setup.xmux(); m != nil && l.Network == "xhttp" {
			e := l.safeExtra()
			e["xmux"] = m
			b, _ := json.Marshal(e)
			put("extra", string(b))
		}
		if m := r.mask(); m != nil {
			b, _ := json.Marshal(m)
			put("fm", string(b))
		}
	}
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	u.Host = joinHostPort(addr, port)
	u.Fragment = name
	return u.String()
}

func joinHostPort(host string, port int) string {
	if a, err := netip.ParseAddr(host); err == nil && a.Is6() {
		host = "[" + host + "]"
	}
	return host + ":" + strconv.Itoa(port)
}

func decodeBase64(s string) ([]byte, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "=")
	s = strings.NewReplacer("-", "+", "_", "/").Replace(s)
	return base64.RawStdEncoding.DecodeString(s)
}

func isIP(s string) bool { _, err := netip.ParseAddr(s); return err == nil }

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
