package engine

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

type obj = map[string]any

// Route is one concrete way to connect: a config, the address it dials and the setup it uses.
type Route struct {
	Link  *Link
	Front bool   // through Cloudflare: Addr may be any Cloudflare address
	Addr  string // address to dial; empty keeps the link's own
	Setup Setup
	ECH   string // the domain's current key, for setups that hide the name
}

func (r Route) addr() string { return first(r.Addr, r.Link.Address) }

// look is the browser the hello imitates.
func (r Route) look() string { return first(r.Setup.Look, r.Link.fp, "chrome") }

// mask cuts up the TLS hello, nil where it leaves whole or there is none.
func (r Route) mask() obj {
	f := r.Setup.fragment()
	if f == nil || r.Link.Security == "none" || r.Setup.H3 || r.Link.Network == "hysteria" {
		return nil
	}
	return obj{"tcp": []obj{{"type": "fragment", "settings": f}}}
}

// outbound builds what the core needs to dial the route, bound to iface (empty: no binding).
func (r Route) outbound(tag, iface string) obj {
	l, addr := r.Link, r.addr()
	domain := l.domain()
	sock := obj{}
	if iface != "" {
		sock["interface"] = iface
	}
	stream := obj{"network": map[bool]string{true: "raw", false: l.Network}[l.Network == "tcp"], "security": l.Security, "sockopt": sock}
	out := obj{"tag": tag, "protocol": l.Protocol, "streamSettings": stream}
	dial := addr
	if r.open() {
		dial = "127.0.0.1" // see direct
	}
	port := first2(r.Setup.Port, l.Port)
	set := obj{"address": dial, "port": port}
	if l.zone != "" {
		// All programs share a few connections: each would ask on its own, and questions are what there is least of.
		set["multiplex"] = obj{"maxInnerConns": 16, "xudpMaxInnerConns": 16, "xudpProxyUDP443": "reject"}
		sock["mark"] = lookupMark
		room := lookupRoom(l.zone)
		stream["kcpSettings"] = obj{"mtu": room, "tti": 50, "uplinkCapacity": 1, "downlinkCapacity": 20, "maxSendingWindow": 200 * room}
	} else if r.Setup.Mux > 0 && l.canMux() {
		set["multiplex"] = obj{"maxInnerConns": r.Setup.Mux, "xudpMaxInnerConns": r.Setup.Mux, "xudpProxyUDP443": "reject"}
	}
	out["settings"] = set
	switch l.Protocol {
	case "vless":
		set["id"], set["encryption"] = l.secret, first(l.encryption, "none")
		if l.flow != "" {
			set["flow"] = l.flow
		}
	case "trojan":
		set["password"] = l.secret
	case "vmess":
		set["id"], set["security"] = l.secret, first(l.cipher, "auto")
	case "ss":
		out["protocol"] = "shadowsocks"
		set["method"], set["password"] = l.cipher, l.secret
	case "hysteria2":
		out["protocol"] = "hysteria"
		set["version"] = 2
		quic := obj{"congestion": "bbr"}
		if l.up != "" && l.down != "" {
			quic = obj{"congestion": "brutal", "brutalUp": l.up + " mbps", "brutalDown": l.down + " mbps"}
		}
		mask := obj{"quicParams": quic}
		if l.obfs == "salamander" {
			mask["udp"] = []obj{{"type": "salamander", "settings": obj{"password": l.obfsPassword}}}
		}
		if l.pings {
			sock["mark"] = echoMark
			// Routers forget who sent a ping after half a minute, and after a restart of the server nobody tells this side.
			quic["keepAlivePeriod"], quic["maxIdleTimeout"] = 5, 15
		}
		stream["hysteriaSettings"] = obj{"version": 2, "auth": l.secret}
		stream["finalmask"] = mask
	}

	host := l.hostHeader()
	switch r.Setup.Name {
	case NamePort:
		host = joinHostPort(domain, port)
	case NameCase:
		host = mixCase(host)
	}
	path := first(l.path, "/")
	switch l.Network {
	case "tcp":
		if l.headerType == "http" {
			stream["rawSettings"] = obj{"header": obj{"type": "http", "request": obj{"path": []string{path}, "headers": obj{"Host": []string{host}}}}}
		}
	case "ws":
		stream["wsSettings"] = obj{"path": path, "host": host}
	case "httpupgrade":
		stream["httpupgradeSettings"] = obj{"path": path, "host": host}
	case "grpc":
		stream["grpcSettings"] = obj{"serviceName": first(l.serviceName, l.path), "multiMode": l.mode == "multi", "authority": host}
	case "xhttp":
		x := obj{"path": path, "host": host}
		if m := first(r.Setup.Mode, l.mode); m != "" {
			x["mode"] = m
		}
		e := l.safeExtra()
		if m := r.Setup.xmux(); m != nil {
			e["xmux"] = m
		}
		if len(e) > 0 {
			x["extra"] = e
		}
		stream["xhttpSettings"] = x
	}

	switch l.Security {
	case "tls":
		name := l.serverName()
		if r.Setup.Name == NameCase {
			name = mixCase(name)
		}
		t := obj{"serverName": name, "fingerprint": r.look()}
		if l.Network == "hysteria" || r.Setup.H3 {
			t = obj{"serverName": name, "alpn": []string{"h3"}}
		} else if l.alpn != "" {
			t["alpn"] = strings.Split(l.alpn, ",")
		}
		if r.Setup.Name == NameECH {
			t["echConfigList"] = first(r.ECH, "AQEBAQ==") // without a key: a wrong one, so the name never goes out in the clear
		}
		if l.pinned != "" {
			t["pinnedPeerCertSha256"] = l.pinned
		}
		stream["tlsSettings"] = t
	case "reality":
		stream["realitySettings"] = obj{"serverName": l.serverName(), "fingerprint": r.look(), "publicKey": l.publicKey,
			"shortId": l.shortID, "spiderX": l.spider(), "mldsa65Verify": l.mldsa}
	}
	if m := r.mask(); m != nil {
		stream["finalmask"] = m
	}
	return out
}

// extraKeys are the XHTTP settings a link may bring along. The rest is dropped: "downloadSettings", for one, can name
// files to read and write, and the helper that runs this has the rights to do so.
var extraKeys = map[string]bool{"xPaddingBytes": true, "xPaddingObfsMode": true, "xPaddingKey": true, "xPaddingHeader": true,
	"xPaddingPlacement": true, "xPaddingMethod": true, "uplinkHTTPMethod": true, "sessionIDPlacement": true, "sessionIDKey": true,
	"sessionIDTable": true, "sessionIDLength": true, "seqPlacement": true, "seqKey": true, "uplinkDataPlacement": true,
	"uplinkDataKey": true, "uplinkChunkSize": true, "noGRPCHeader": true, "noSSEHeader": true, "scMaxEachPostBytes": true,
	"scMinPostsIntervalMs": true, "scMaxBufferedPosts": true, "scStreamUpServerSecs": true, "xmux": true, "headers": true}

// sane refuses sizes no server needs. The core takes them at their word: a session ID two billion letters long keeps it
// busy for ever, a padding as large fills the memory.
func sane(key string, v any) bool {
	most := map[string]int{"sessionIDLength": 64, "xPaddingBytes": 65536, "uplinkChunkSize": 1 << 20}[key]
	if most == 0 {
		most = 64 << 20
	}
	switch x := v.(type) {
	case float64:
		return x >= -1 && x <= float64(most)
	case string:
		for _, p := range strings.Split(x, "-") {
			if n, err := strconv.Atoi(p); err == nil && n > most {
				return false
			} else if err != nil && len(p) > 0 && len(p) == len(strings.Trim(p, "+0123456789"))-len(p) {
				return false
			}
		}
		return len(x) <= 4096
	case map[string]any:
		if len(x) > 32 {
			return false
		}
		for k, y := range x {
			if !sane(k, y) {
				return false
			}
		}
	}
	return true
}

func (l *Link) safeExtra() obj {
	in, out := obj{}, obj{}
	if len(l.extra) > 0 && json.Unmarshal(l.extra, &in) == nil {
		for k, v := range in {
			if extraKeys[k] && sane(k, v) {
				out[k] = v
			}
		}
	}
	return out
}

func (l *Link) spider() string {
	if u, err := url.Parse(l.spiderX); err != nil || !strings.HasPrefix(u.Path, "/") {
		return "/"
	}
	return l.spiderX
}

func first2(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}
