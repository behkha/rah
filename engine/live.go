package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"

	xlog "github.com/xtls/xray-core/common/log"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf"
)

// Spec describes the running connection. The privileged helper gets exactly this and builds the core's config itself:
// nothing in it can name a file, a program or any setting the app does not know.
type Spec struct {
	Link       string       `json:"link"`
	Front      bool         `json:"front"`
	Addr       string       `json:"addr"`
	Setup      Setup        `json:"setup"`
	ECH        string       `json:"ech,omitempty"`
	Iface      string       `json:"iface"`
	Port       int          `json:"port"`  // local proxy port, 0 for none
	Whole      bool         `json:"whole"` // the whole computer, through a virtual network card
	IranDirect bool         `json:"iranDirect"`
	DNS        []NameServer `json:"dns,omitempty"` // the person's own choice; empty asks encrypted servers through the tunnel
}

func (s Spec) route() (Route, error) {
	l, err := ParseLink(s.Link)
	if err != nil {
		return Route{}, err
	}
	if !isIP(s.Addr) {
		return Route{}, errors.New("the server address is not known yet")
	}
	if s.Port != 0 && (s.Port < 1024 || s.Port > 65535) {
		return Route{}, errors.New("the local port is out of range")
	}
	return Route{Link: l, Front: s.Front, Addr: s.Addr, Setup: s.Setup, ECH: s.ECH}, nil
}

const (
	tunName = "Rah"
	iranDNS = "217.218.155.155"

	// The virtual card has two pairs of addresses, one for traffic and one for name lookups alone.
	//
	// The core files UDP that comes in over the card by the address and port it comes from, wherever it goes, and keeps a
	// quiet flow for five to ten minutes. With one address for everything, a lookup that got a port from such an old flow
	// went where that flow goes. It was never answered, however often it was repeated: one site stayed dead until the next
	// reconnect. From an address of their own lookups cannot meet another program's flow. build/test/ports.py shows it.
	// ownWay has since taken the cause away for all UDP. The pair stays: lookups then share nothing with other traffic.
	tunGateway  = "172.19.0.1/30"
	nameGateway = "172.19.0.5/30"
)

// tunDNS is the address programs ask for names, nameSide the one their questions come from. tunDNS must lie at the far end
// of the pair, or the questions stay inside the computer: macOS gives the computer the second address of a pair, Windows
// the first.
var tunDNS, nameSide = "172.19.0.5", "172.19.0.6"

func init() {
	if runtime.GOOS == "windows" {
		tunDNS, nameSide = nameSide, tunDNS
	}
}

var privateRanges = []string{"10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
	"224.0.0.0/4", "255.255.255.255/32", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8"}

// Large Iranian sites whose names do not end in .ir. Needed only where the app sees names and not addresses.
var iranianSites = []string{"domain:ir", "domain:digikala.com", "domain:aparat.com", "domain:torob.com", "domain:varzesh3.com",
	"domain:filimo.com", "domain:sheypoor.com", "domain:zarinpal.com", "domain:jabama.com", "domain:neshan.org", "domain:eitaa.com",
	"domain:telewebion.com", "domain:ninisite.com", "domain:blogfa.com", "domain:khabaronline.com", "domain:tgju.org", "domain:arvancloud.com"}

// Live is the running connection. Its route can be exchanged while it runs.
type Live struct {
	mu   sync.Mutex
	inst *core.Instance
	spec Spec
	undo func() // puts back what the system was told (name servers)
}

// StartLive brings the connection up.
func StartLive(s Spec) (*Live, error) {
	r, err := s.route()
	if err != nil {
		return nil, err
	}
	for _, d := range s.DNS {
		if a, err := parseDNS(d.Addr); err != nil || len(a) != 1 {
			return nil, errors.New("a DNS address is not valid")
		}
	}
	sniff := obj{"enabled": true, "destOverride": []string{"http", "tls", "quic"}, "routeOnly": true}
	var inbounds []obj
	if s.Port > 0 {
		inbounds = append(inbounds, obj{"tag": "local", "listen": "127.0.0.1", "port": s.Port, "protocol": "mixed",
			"settings": obj{"auth": "noauth", "udp": true}, "sniffing": sniff})
	}
	card := tunName
	if s.Whole {
		if runtime.GOOS == "darwin" { // there a card cannot have just any name
			if card, err = conf.GetAvailableTunName(); err != nil {
				return nil, err
			}
		}
		t := obj{"name": card, "mtu": 1500, "gateway": []string{tunGateway, nameGateway, "fdfe:dcba:9876::1/126"}, "dns": []string{tunDNS},
			"autoSystemRoutingTable": []string{"0.0.0.0/0", "::/0"}, "autoOutboundsInterface": s.Iface}
		if runtime.GOOS == "windows" {
			t["desc"] = tunName
			t["autoSystemWfpBlockLeak"] = []string{"dns", "misconfigtun"}
		}
		inbounds = append(inbounds, obj{"tag": "tun", "protocol": "tun", "settings": t, "sniffing": sniff})
	}

	// First match wins. The first outbound is "block": if the proxy is missing for a moment during a change of route,
	// nothing leaves in the clear.
	rules := []obj{
		// The filter's own answers for blocked sites. A program that still holds one gets the real site: the server reads
		// the name from the request.
		{"ip": []string{"10.10.34.0/24"}, "outboundTag": "proxy"},
		{"ip": []string{iranDNS}, "outboundTag": "direct"},
		{"inboundTag": []string{"names-direct"}, "outboundTag": "direct"},
		{"inboundTag": []string{"names"}, "outboundTag": "proxy"},
		{"port": 53, "outboundTag": "dns"},
		{"ip": privateRanges, "outboundTag": "direct"},
	}
	var servers []any
	for _, d := range s.DNS {
		// An answer from the filter's own range counts as none: the next server is asked instead.
		o := obj{"address": d.Addr, "unexpectedIPs": []string{"10.10.34.0/24"}, "timeoutMs": 2500}
		if d.Direct {
			o["tag"] = "names-direct"
			if isIP(d.Addr) { // some of these also carry the traffic of the sites they answer for
				rules = append(rules, obj{"ip": []string{d.Addr}, "outboundTag": "direct"})
			}
		}
		servers = append(servers, o)
	}
	servers = append(servers, "https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query")
	if s.IranDirect {
		rules = append(rules, obj{"domain": iranianSites, "outboundTag": "direct"}, obj{"ip": iranianRanges(), "outboundTag": "direct"})
		// skipFallback: without it this server is asked about every other site as well, and answers with the filter's address.
		servers = append([]any{obj{"address": iranDNS, "domains": iranianSites, "skipFallback": true}}, servers...)
	}
	if r.Link.Network != "hysteria" {
		// QUIC inside a tunnel over TCP is slow. Refused, browsers fall back to TCP at once.
		rules = append(rules, obj{"network": "udp", "port": 443, "outboundTag": "block"})
	}
	rules = append(rules, obj{"network": "tcp,udp", "outboundTag": "proxy"})

	direct := obj{"tag": "direct", "protocol": "freedom"}
	if s.Iface != "" {
		direct["streamSettings"] = obj{"sockopt": obj{"interface": s.Iface}}
	}
	inst, err := startCore(obj{
		"log": obj{"loglevel": "none"}, "inbounds": inbounds,
		"outbounds": []obj{{"tag": "block", "protocol": "blackhole"}, r.outbound("proxy", s.Iface), direct, {"tag": "dns", "protocol": "dns"}},
		"routing":   obj{"domainStrategy": "AsIs", "rules": rules},
		"dns":       obj{"tag": "names", "servers": servers, "queryStrategy": "UseIPv4"},
	}, &r)
	if err != nil {
		return nil, err
	}
	if journal.helper { // the core puts its own listener in place at every start; beside a search only trials would be heard
		xlog.RegisterHandler(&heard)
	}
	v := &Live{inst: inst, spec: s, undo: func() {}}
	if s.Whole {
		undo, err := useNameServer(card)
		if err != nil {
			inst.Close()
			return nil, err
		}
		v.undo = undo
	}
	return v, nil
}

// Swap moves the connection to another route. Open downloads break; everything new uses the new route at once.
func (v *Live) Swap(s Spec) (err error) {
	defer caught(&err)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inst == nil {
		return errors.New("not connected")
	}
	r, err := s.route()
	if err != nil {
		return err
	}
	data, err := json.Marshal(r.outbound("proxy", s.Iface))
	if err != nil {
		return err
	}
	var d conf.OutboundDetourConfig
	if err := json.Unmarshal(data, &d); err != nil {
		return err
	}
	next, err := d.Build()
	if err != nil {
		return fmt.Errorf("the core refused the config: %w", err)
	}
	if err := r.direct([]*core.OutboundHandlerConfig{next}, "proxy"); err != nil {
		return err
	}
	v.inst.Outbound.RemoveHandler(v.inst.Ctx, "proxy")
	if err := core.AddOutboundHandler(v.inst, next); err != nil {
		return err
	}
	v.spec.Link, v.spec.Front, v.spec.Addr, v.spec.Setup, v.spec.ECH = s.Link, s.Front, s.Addr, s.Setup, s.ECH
	return nil
}

// Same says whether only the route differs between two specs, so that Swap is enough.
func (s Spec) sameFrame(o Spec) bool {
	hy := func(x Spec) bool { return strings.HasPrefix(x.Link, "hy") }
	return s.Iface == o.Iface && s.Port == o.Port && s.Whole == o.Whole && s.IranDirect == o.IranDirect && hy(s) == hy(o) && sameServers(s.DNS, o.DNS)
}

// Stop ends the connection and puts the system's settings back.
func (v *Live) Stop() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inst != nil {
		if journal.helper { // what breaks from here on breaks because it is closed
			xlog.RegisterHandler(quiet{})
		}
		v.undo()
		v.inst.Close()
		v.inst = nil
	}
}
