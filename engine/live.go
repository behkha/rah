package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"sync"

	xlog "github.com/xtls/xray-core/common/log"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf"
)

// Spec describes the running connection. The privileged helper gets exactly this and builds the core's config itself:
// nothing in it can name a file or any setting the app does not know, and the programs its rules name are only compared with.
type Spec struct {
	Link       string       `json:"link"`
	Front      bool         `json:"front"`
	Addr       string       `json:"addr"`
	Setup      Setup        `json:"setup"`
	ECH        string       `json:"ech,omitempty"`
	Iface      string       `json:"iface"`
	Port       int          `json:"port"`             // local proxy port, 0 for none
	Own        int          `json:"own"`              // another one, 0 for none, for what the app itself asks for: always through the tunnel
	OwnKey     string       `json:"ownKey,omitempty"` // the password of Own and of those of the extra tunnels
	Whole      bool         `json:"whole"`            // the whole computer, through a virtual network card
	Door       *Door        `json:"door,omitempty"`   // the proxy for programs that are told its address, in place of Port
	IranDirect bool         `json:"iranDirect"`
	Rules      []Rule       `json:"rules,omitempty"`   // the person's own, for apps, sites and addresses
	Extra      []Exit       `json:"extra,omitempty"`   // the tunnels beside the main one
	RestDirect bool         `json:"restDirect"`        // everything without a rule skips the tunnel
	DNS        []NameServer `json:"dns,omitempty"`     // the person's own choice; empty asks encrypted servers through the tunnel
	LineDNS    []string     `json:"lineDNS,omitempty"` // the line's own name servers, for sites that skip the tunnel by a rule
}

func (s Spec) route() (Route, error) {
	for _, p := range []int{s.Port, s.Own} {
		if p != 0 && (p < 1024 || p > 65535) {
			return Route{}, errors.New("the local port is out of range")
		}
	}
	return routeTo(s.Link, s.Front, s.Addr, s.Setup, s.ECH)
}

// narrow says whether everything goes through a few connections inside name lookups.
func (s Spec) narrow() bool {
	l, err := ParseLink(s.Link)
	return err == nil && l.zone != ""
}

func routeTo(link string, front bool, addr string, setup Setup, ech string) (Route, error) {
	l, err := ParseLink(link)
	if err != nil {
		return Route{}, err
	}
	if !isIP(addr) && (l.zone == "" || addr != l.zone) {
		return Route{}, errors.New("the server address is not known yet")
	}
	return Route{Link: l, Front: front, Addr: addr, Setup: setup, ECH: ech}, nil
}

// ownPort is where the app asks for something itself. A rule of the person's about Google or GitHub must neither keep it from
// noticing that the route is dead nor make it leave one that works.
func (s Spec) ownPort() int { return first2(s.Own, s.Port) }

const (
	tunName = "Rah"
	ownTag  = "own" // the inbound at Spec.Own; with a way behind it that of an extra tunnel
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

// filterRange is where the filter leads those who ask for a blocked site.
var filterRange = []string{"10.10.34.0/24"}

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
	for _, d := range s.LineDNS {
		if a, err := netip.ParseAddr(d); err != nil || !a.Is4() {
			return nil, errors.New("a DNS address is not valid")
		}
	}
	s.Rules, s.Extra = slices.Clone(s.Rules), slices.Clone(s.Extra)
	for i, x := range s.Rules {
		if s.Rules[i], err = x.tidied(); err != nil {
			return nil, err
		}
	}
	if err := s.checkExtras(); err != nil {
		return nil, err
	}
	sniff := obj{"enabled": true, "destOverride": []string{"http", "tls", "quic"}, "routeOnly": true}
	var inbounds []obj
	if s.Door != nil {
		for _, in := range s.Door.inbounds() {
			in["sniffing"] = sniff
			inbounds = append(inbounds, in)
		}
	} else if s.Port > 0 {
		inbounds = append(inbounds, obj{"tag": "local", "listen": "127.0.0.1", "port": s.Port, "protocol": "mixed",
			"settings": obj{"auth": "noauth", "udp": true}, "sniffing": sniff})
	}
	if s.Own > 0 {
		inbounds = append(inbounds, ownInbound(ownTag, s.Own, s.OwnKey))
	}
	// The first outbound is "block": if the proxy is missing for a moment during a change of route, nothing leaves in the clear.
	outbounds, routes := []obj{blocked("block"), r.outbound("proxy", s.Iface)}, map[string]*Route{"proxy": &r}
	for _, x := range s.Extra {
		out, to, err := x.outbound(s.Iface)
		if err != nil {
			return nil, err
		}
		if outbounds = append(outbounds, out); to != nil {
			routes[exits[x.Way]] = to
		}
		inbounds = append(inbounds, ownInbound(ownTag+x.Way, x.Own, s.OwnKey))
	}
	card := tunName
	if s.Whole {
		if runtime.GOOS == "darwin" { // there a card cannot have just any name
			if card, err = lowestCard(); err != nil {
				return nil, err
			}
		}
		t := obj{"name": card, "mtu": 1500, "gateway": []string{tunGateway, nameGateway, "fdfe:dcba:9876::1/126"}, "dns": []string{tunDNS},
			"autoSystemRoutingTable": []string{"0.0.0.0/0", "::/0"}, "autoOutboundsInterface": s.Iface}
		if runtime.GOOS == "windows" {
			t["desc"] = tunName
			t["autoSystemWfpBlockLeak"] = []string{"dns", "misconfigtun"}
		}
		// The card comes up before the ports. The core looks for the apps of this computer's addresses alone, and it reads those
		// once a minute: with a program at a port already, the card's would be missing.
		inbounds = append([]obj{{"tag": "tun", "protocol": "tun", "settings": t, "sniffing": sniff}}, inbounds...)
	}

	// First match wins. Of the person's own rules those for sites come first, then addresses, then apps, but an app
	// that is blocked is so everywhere. Neither a rule for an app nor the way of the rest changes that addresses in the house
	// are reached directly and that Iranian sites skip the tunnel if the person wants them to.
	var rules []obj
	send := func(way string, match obj) {
		if s.extra(way) != nil || way == WayTunnel && !r.Link.carriesQUIC() {
			// QUIC inside a tunnel over TCP is slow. Refused, browsers fall back to TCP at once. An extra tunnel always refuses it:
			// it may change between configs of both kinds, and the rules stay as they are then.
			quic := maps.Clone(match)
			quic["network"], quic["port"], quic["outboundTag"] = "udp", 443, "block"
			rules = append(rules, quic)
		}
		match["outboundTag"] = exits[way]
		rules = append(rules, match)
	}
	apps, sites, addresses := newOwners(s.Rules), narrowFirst(s.Rules, RuleSite), narrowFirst(s.Rules, RuleAddress)
	if s.Door != nil { // other devices get no further than the network: what listens on this computer for itself alone stays closed to them
		rules = append(rules, obj{"inboundTag": []string{doorNet}, "ip": []string{"127.0.0.0/8", "0.0.0.0/8", "::1/128", "::/128"}, "outboundTag": "block"},
			obj{"inboundTag": []string{doorNet}, "domain": []string{"domain:localhost"}, "outboundTag": "block"})
	}
	rules = append(rules,
		obj{"inboundTag": []string{ownTag}, "outboundTag": "proxy"},
		obj{"user": []string{appUser + WayBlock}, "outboundTag": "block"},
	)
	for _, x := range s.Extra {
		rules = append(rules, obj{"inboundTag": []string{ownTag + x.Way}, "outboundTag": exits[x.Way]})
	}
	// The filter's own answers for blocked sites. A program that still holds one gets the real site: the server reads the name
	// from the request. That goes for a site that skips the tunnel as well, since past it the address leads nowhere, but not for
	// one the person has blocked.
	for _, g := range sites {
		to := exits[g.way]
		if g.way == WayDirect {
			to = "proxy"
		}
		rules = append(rules, obj{"domain": g.domains(), "ip": filterRange, "outboundTag": to})
	}
	for _, x := range s.Extra {
		rules = append(rules, obj{"user": []string{appUser + x.Way}, "ip": filterRange, "outboundTag": exits[x.Way]},
			obj{"inboundTag": []string{"names-" + x.Way}, "outboundTag": exits[x.Way]})
	}
	rules = append(rules,
		obj{"ip": filterRange, "outboundTag": "proxy"},
		obj{"ip": []string{iranDNS}, "outboundTag": "direct"},
		obj{"inboundTag": []string{"names-direct"}, "outboundTag": "direct"},
		obj{"inboundTag": []string{"names"}, "outboundTag": "proxy"},
		obj{"port": 53, "outboundTag": "dns"},
	)
	var servers []any
	for _, g := range sites {
		names := g.domains()
		send(g.way, obj{"domain": names})
		// The core asks the first server that is there for a name, so these have the order of the rules. Where a site is nearest
		// without the tunnel only the line's own servers know, and names inside a company nobody else knows at all.
		switch g.way {
		case WayDirect:
			for _, d := range s.LineDNS {
				servers = append(servers, obj{"address": d, "domains": names, "skipFallback": true, "tag": "names-direct", "unexpectedIPs": filterRange, "timeoutMs": 1500})
			}
		case WayTunnel:
			servers = append(servers, obj{"address": "https://1.1.1.1/dns-query", "domains": names, "skipFallback": true})
		case WayBlock:
		default: // through the same tunnel, so that the site is near where that comes out
			// Where that comes out this server may be out of reach, in Iran for example. Then the main tunnel is asked, and nobody after
			// it (finalQuery): the line's own servers would see the name.
			servers = append(servers, obj{"address": "https://1.1.1.1/dns-query", "domains": names, "skipFallback": true, "timeoutMs": 2500, "tag": "names-" + g.way},
				obj{"address": "https://1.1.1.1/dns-query", "domains": names, "skipFallback": true, "finalQuery": true})
		}
	}
	for _, g := range addresses {
		send(g.way, obj{"ip": g.names})
	}
	rules = append(rules, obj{"ip": privateRanges, "outboundTag": "direct"})
	if s.IranDirect {
		// skipFallback: without it this server is asked about every other site as well, and answers with the filter's address.
		servers = append(servers, obj{"address": iranDNS, "domains": iranianSites, "skipFallback": true})
	}
	for _, d := range s.DNS {
		// An answer from the filter's own range counts as none: the next server is asked instead.
		o := obj{"address": d.Addr, "unexpectedIPs": filterRange, "timeoutMs": 2500}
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
	}
	send(WayDirect, obj{"user": []string{appUser + WayDirect}})
	send(WayTunnel, obj{"user": []string{appUser + WayTunnel}})
	for _, x := range s.Extra {
		send(x.Way, obj{"user": []string{appUser + x.Way}})
	}
	send(s.rest(), obj{"network": "tcp,udp"})
	strategy := "AsIs"
	if !s.Whole && len(addresses) > 0 { // browsers only give names. They are looked up, or no rule for an address would ever count
		strategy = "IPOnDemand"
	}

	direct := obj{"tag": "direct", "protocol": "freedom"}
	if s.Iface != "" {
		direct["streamSettings"] = obj{"sockopt": obj{"interface": s.Iface}}
	}
	cfg := obj{
		"log": obj{"loglevel": "none"}, "inbounds": inbounds,
		"outbounds": append(outbounds, direct, obj{"tag": "dns", "protocol": "dns"}),
		"routing":   obj{"domainStrategy": strategy, "rules": rules},
		"dns":       obj{"tag": "names", "servers": servers, "queryStrategy": "UseIPv4"},
	}
	if s.narrow() { // many programs share a connection there. One that stops reading, a paused video, must not hold the others up at once
		cfg["policy"] = obj{"levels": obj{"0": obj{"bufferSize": 16 << 10}}} // KB for each
	}
	inst, err := startCore(cfg, routes, apps)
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
		note("helper: the virtual card is %s", card) // build/test/drop.py reads this
	}
	return v, nil
}

// lowestCard is the first utunN that is free on a Mac. Firewall rules there name the cards they let through, and expect the low numbers
// macOS gives; the core would take any up to 1024.
func lowestCard() (string, error) {
	cards, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for i := 0; ; i++ {
		name := fmt.Sprintf("utun%d", i)
		if !slices.ContainsFunc(cards, func(c net.Interface) bool { return c.Name == name }) {
			return name, nil
		}
	}
}

// Swap moves one tunnel to another route, the main one when way is empty. Its open downloads break; everything new uses the new route at
// once.
func (v *Live) Swap(s Spec, way string) (err error) {
	defer caught(&err)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inst == nil {
		return errors.New("not connected")
	}
	tag, out, r := "proxy", obj(nil), (*Route)(nil)
	if way == "" {
		main, err := s.route()
		if err != nil {
			return err
		}
		out, r = main.outbound(tag, v.spec.Iface), &main
	} else {
		x := s.extra(way)
		if x == nil || v.spec.extra(way) == nil {
			return errors.New("there is no such tunnel")
		}
		if tag = exits[way]; tag == "" {
			return errors.New("there is no such tunnel")
		}
		if out, r, err = x.outbound(v.spec.Iface); err != nil {
			return err
		}
	}
	data, err := json.Marshal(out)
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
	if r != nil {
		if err := r.direct([]*core.OutboundHandlerConfig{next}, tag); err != nil {
			return err
		}
	}
	v.inst.Outbound.RemoveHandler(v.inst.Ctx, tag)
	if err := core.AddOutboundHandler(v.inst, next); err != nil {
		return err
	}
	if way == "" {
		v.spec.Link, v.spec.Front, v.spec.Addr, v.spec.Setup, v.spec.ECH = s.Link, s.Front, s.Addr, s.Setup, s.ECH
	} else {
		own := v.spec.extra(way).Own
		*v.spec.extra(way) = *s.extra(way)
		v.spec.extra(way).Own = own
	}
	return nil
}

// sameFrame says whether only routes differ between two specs, so that Swap is enough.
func (s Spec) sameFrame(o Spec) bool {
	hy := func(x Spec) bool { l, err := ParseLink(x.Link); return err == nil && l.carriesQUIC() }
	return s.Iface == o.Iface && s.Port == o.Port && s.Own == o.Own && s.Whole == o.Whole && s.sameDoor(o) && s.IranDirect == o.IranDirect && hy(s) == hy(o) && s.narrow() == o.narrow() &&
		sameServers(s.DNS, o.DNS) && s.RestDirect == o.RestDirect && slices.Equal(s.Rules, o.Rules) && slices.Equal(s.LineDNS, o.LineDNS) &&
		slices.EqualFunc(s.Extra, o.Extra, func(x, y Exit) bool { return x.Way == y.Way && x.Own == y.Own })
}

func (s Spec) sameDoor(o Spec) bool {
	return s.Door == o.Door || s.Door != nil && o.Door != nil && *s.Door == *o.Door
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
