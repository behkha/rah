package engine

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/proxy"
)

// What sites see of this computer. The person keeps a list of them. Some say it themselves: a site behind Cloudflare can answer at one of
// its pages with the address and the country a request comes from. For all others it is worked out from the way their traffic takes, and
// the window says that it is.

// Seen is what one site sees.
type Seen struct {
	Site  string `json:"site"`
	Name  string `json:"name"`            // the same as people read it
	State string `json:"state,omitempty"` // empty before the first check
	Place
	Owner string `json:"owner,omitempty"` // whose address that is
	Own   bool   `json:"own,omitempty"`   // it is the line's own
	Way   string `json:"way,omitempty"`   // where its traffic goes, empty without a connection
	Why   string `json:"why,omitempty"`   // what sends it past the tunnel, or nowhere
	Named string `json:"named,omitempty"` // in the mode Proxy: where it goes for a program that leaves the name to the proxy, if elsewhere
	Other bool   `json:"other,omitempty"` // it sees another address than the one where that way comes out
	Old   bool   `json:"old,omitempty"`   // something has changed since
	from  string
}

// States of a Seen.
const (
	SeenAsking  = "asking"
	SeenSaid    = "said"    // the site says so
	SeenShould  = "should"  // it has to be so by the way its traffic takes
	SeenLed     = "led"     // a name server leads it to somebody who carries it, see ledAway. Owner says to whom
	SeenHouse   = "house"   // it is in a private network: the person's own, or the one behind the tunnel it goes through
	SeenBlocked = "blocked" // nothing gets there
	SeenNoName  = "noname"  // no address was found for it
)

// Why a site skips the tunnel or gets nothing.
const (
	WhyRule   = "rule"
	WhyIran   = "iran"
	WhyRest   = "rest"
	WhyHouse  = "house"  // it is in the person's own network
	WhyDNS    = "dns"    // it has the address of a name server that is reached past the tunnel
	WhyFilter = "filter" // without a connection: its name leads to the filter
)

// firstSites are on the list until the person changes it.
var firstSites = []string{"google.com", "youtube.com", "instagram.com", "chatgpt.com", "x.com", "github.com", "telegram.org", "digikala.com"}

func (d *data) sites() []string {
	if d.Sites == nil {
		return firstSites
	}
	return d.Sites
}

// AddSites puts the sites in a text on the list.
func (a *App) AddSites(text string) (r Answer) {
	list, bad := places(text)
	r.Bad = bad
	a.store.change(func(d *data) {
		all := slices.Clone(d.sites())
		for _, x := range list {
			if x.Kind != RuleSite || !strings.Contains(x.Name, ".") {
				r.Bad = append(r.Bad, BadLine{Name: x.label(), Reason: "this is no site"})
			} else if r.Count++; !slices.Contains(all, x.Name) {
				all = append([]string{x.Name}, all...) // where it is seen at once
			}
		}
		d.Sites = all
	})
	a.set(func() {})
	return
}

// RemoveSite takes one off the list.
func (a *App) RemoveSite(site string) {
	a.store.change(func(d *data) {
		d.Sites = slices.DeleteFunc(slices.Clone(d.sites()), func(s string) bool { return s == site })
	})
	a.set(func() { delete(a.seen, site) })
}

// standpoint changes with everything that can change what sites see. Call with mu held.
func (a *App) standpoint() string {
	out := fmt.Sprint(a.lineNo, a.id.Key, a.other, a.ownDNS, leavesFrom())
	if a.phase == On {
		out += fmt.Sprint(a.redo, a.runs.Addr, a.runs.Setup, a.runs.Link, a.sides)
		if a.there != nil {
			out += a.there.IP
		}
	}
	return out
}

// leavesFrom is the address that programs leave from when nothing is set for them. It changes when a VPN goes on or off. Nothing is sent.
func leavesFrom() string {
	c, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		return ""
	}
	defer c.Close()
	from, _, _ := net.SplitHostPort(c.LocalAddr().String())
	return from
}

// views lists the sites with what is known about each. Call with mu held.
func (a *App) views(sites []string) []Seen {
	out, now := make([]Seen, len(sites)), a.standpoint()
	for i, s := range sites {
		x, asked := a.seen[s]
		x.Site, x.Name = s, Rule{Kind: RuleSite, Name: s}.label()
		x.Old = asked && x.State != SeenAsking && x.from != now
		if x.State == SeenShould && x.IP == "" && !x.Old { // where an extra tunnel comes out is known a little later
			if at, _ := a.exit(x.Way); at != nil {
				x.Place = *at
			}
		}
		out[i] = x
	}
	return out
}

// See asks all of them.
func (a *App) See() (err error) {
	var ctx context.Context
	var sites []string
	a.store.read(func(d *data) { sites = slices.Clone(d.sites()) })
	a.set(func() {
		if !a.online() {
			err = errOffline
			return
		}
		if a.seeing != nil {
			a.seeing()
		}
		ctx, a.seeing = context.WithCancel(a.root)
		for _, s := range sites {
			a.seen[s] = Seen{State: SeenAsking}
		}
	})
	if err != nil {
		return
	}
	go func() {
		t0, said := time.Now(), 0
		at, from := a.viewpoint(ctx)
		pool(ctx, 8, sites, func(site string) {
			x := at.see(ctx, site)
			a.set(func() {
				if ctx.Err() != nil {
					return // the person has asked again
				}
				if x.from = from; x.State == SeenSaid {
					said++
				}
				if _, there := a.seen[site]; there { // it may have been taken off meanwhile
					a.seen[site] = x
				}
			})
		})
		if ctx.Err() == nil {
			note("sites: %d asked what they see, %d say it, %.1f s", len(sites), said, time.Since(t0).Seconds())
		}
	}()
	return
}

// viewpoint is what all sites of one check have in common.
type viewpoint struct {
	app   *App
	on    bool
	named bool // programs leave a site's name to Rah. Elsewhere they look it up themselves and come with the address
	s     Spec
	line  Identity
	raw   dialFunc // past everything
	there *Place   // without a connection: where programs come out now. Another VPN may be on
	own   []string // name servers that Rah has not chosen
	ask   asker    // for what Rah itself wants to know
	tried *sync.Map
}

// asker looks up one kind of record.
type asker func(ctx context.Context, name string, kind uint16) ([]string, error)

// viewpoint also says what a.standpoint was at that moment.
func (a *App) viewpoint(ctx context.Context) (v viewpoint, from string) {
	a.mu.Lock()
	for n := 0; a.phase == On && a.there == nil && n < 28 && ctx.Err() == nil; n++ { // where it comes out is known a moment after it is up
		a.mu.Unlock()
		pause(ctx, 250*time.Millisecond)
		a.mu.Lock()
	}
	v = viewpoint{app: a, on: a.phase == On, s: a.runs, line: a.id, raw: a.line.Dial, own: slices.Concat(a.ownDNS, a.runs.LineDNS), tried: new(sync.Map)}
	from = a.standpoint()
	a.mu.Unlock()
	if v.on {
		v.named = !v.s.Whole && (v.s.Door == nil || v.s.Door.HTTP)
		for _, d := range v.s.DNS {
			if d.Direct {
				v.own = append(v.own, d.Addr)
			}
		}
		inside := portDial(v.s.ownPort())
		v.ask = func(ctx context.Context, name string, kind uint16) ([]string, error) {
			return askOver(ctx, inside, name, kind)
		}
		return
	}
	v.ask = askOpenly // Iranian lines cut off names over HTTPS
	if v.there = comesOut(ctx, v.s.covered(false)); v.there == nil {
		v.there = &Place{v.line.IP, v.line.Country}
	}
	return
}

// askOpenly asks a public name server like any program. The filter answers in its place for what it blocks.
func askOpenly(ctx context.Context, name string, kind uint16) (out []string, err error) {
	q, c := new(dns.Msg), dns.Client{Timeout: 2 * time.Second}
	q.SetQuestion(dns.Fqdn(name), kind)
	for _, at := range []string{"8.8.8.8", "1.1.1.1", "9.9.9.9"} {
		var r *dns.Msg
		if r, _, err = c.ExchangeContext(ctx, q, at+":53"); err != nil {
			continue
		}
		if r.Rcode != dns.RcodeSuccess && r.Rcode != dns.RcodeNameError {
			err = errors.New(dns.RcodeToString[r.Rcode])
			continue
		}
		for _, x := range r.Answer {
			switch x := x.(type) {
			case *dns.A:
				out = append(out, x.A.String())
			case *dns.TXT:
				out = append(out, strings.Join(x.Txt, ""))
			}
		}
		return out, nil
	}
	return nil, err
}

// end is where a way comes out, nil while that is not known, whether anything gets through it at all, and whether that is the line's own
// address.
func (v viewpoint) end(way string) (at *Place, open, own bool) {
	switch {
	case !v.on:
		return v.there, true, identify(v.there.IP, v.there.Country).Key == v.line.Key
	case way == WayDirect:
		return &Place{v.line.IP, v.line.Country}, true, true
	case way == WayBlock:
		return nil, false, false
	}
	v.app.mu.Lock()
	at, open = v.app.exit(way)
	v.app.mu.Unlock()
	return at, open, at != nil && at.IP == v.line.IP
}

// lookUp finds a site's addresses, also under www. where the bare name has none.
func lookUp(site string, ask func(name string) ([]string, error)) (addrs []string, err error) {
	for _, name := range []string{site, "www." + site} {
		if addrs, err = ask(name); len(addrs) > 0 {
			return
		}
	}
	return
}

// see finds out what one site sees, the way a program goes that is covered now and has no rule of its own.
func (v viewpoint) see(ctx context.Context, site string) (x Seen) {
	s, whole := v.s, ctx
	ctx, cancel := context.WithTimeout(whole, 14*time.Second)
	defer cancel()
	here := func(ctx context.Context) []string { // as the system finds them
		list, _ := lookUp(site, func(name string) ([]string, error) { return systemNames(ctx, name) })
		return list
	}
	var wg sync.WaitGroup
	var ip, loc string
	var addrs, far, found []string
	var silent error
	wg.Go(func() { ip, loc = says(ctx, s.covered(v.on), site) })
	if !v.named {
		wg.Go(func() { addrs = here(ctx) })
	}
	if v.on && !s.Whole {
		wg.Go(func() { // as the far end finds them
			far, silent = lookUp(site, func(name string) ([]string, error) { return v.ask(ctx, name, dns.TypeA) })
		})
	}
	wg.Wait()
	// The rest takes a time of its own: a site that kept silent has used up the other.
	more, end := context.WithTimeout(whole, 6*time.Second)
	defer end()
	if len(narrowFirst(s.Rules, RuleAddress)) > 0 { // then the core looks a name up before it takes a way, see StartLive
		found = far
	}
	nowhere := !v.named && len(addrs) == 0
	if v.on {
		x.Way, x.Why = s.way(site, addrs)
	}
	if v.named {
		x.Way, x.Why = s.way(site, found)
		if nowhere = silent == nil && len(far) == 0; x.Way == WayDirect { // the core asks the system then, which knows names that nobody abroad does
			addrs = here(more)
			nowhere = len(addrs) == 0
		}
	} else if v.on && !s.Whole {
		if way, _ := s.way(site, found); way != x.Way {
			x.Named = way
		}
	}
	at, open, own := v.end(x.Way)
	if ip != "" {
		x.State, x.Place = SeenSaid, Place{ip, loc}
		x.Own = v.isOwn(x.Place, x.Way, at, own)
		x.Other = !x.Own && at != nil && (ip != at.IP && !strings.Contains(ip, ":") || loc != at.Country)
	} else {
		private := slices.ContainsFunc(addrs, func(a string) bool { return within(houses, a) })
		switch {
		case nowhere:
			x.State = SeenNoName
		case !open:
			x.State = SeenBlocked
		case filtered(addrs) && (!v.on || v.named):
			x.State, x.Why = SeenBlocked, WhyFilter
		case private && !filtered(addrs):
			x.State = SeenHouse
		case v.doubtful(x.Way, site):
			if x.Owner = v.ledAway(more, addrs); x.Owner != "" {
				x.State = SeenLed
			}
		}
		if x.State != "" {
			return
		}
		if x.State, x.Own = SeenShould, own; at != nil {
			x.Place = *at
		}
	}
	if x.Own {
		x.Owner = v.line.Name
	} else if x.IP != "" {
		x.Owner = ownerOf(more, v.ask, x.IP)
	}
	return
}

// isOwn says whether an address that a site has named is the line's. Any of the operator's counts, because on mobile data sites can see
// different ones of them at the same time. Not so where the tunnel comes out at the same operator. An IPv6 address tells its country only.
func (v viewpoint) isOwn(p Place, way string, at *Place, own bool) bool {
	switch {
	case p.IP == v.line.IP:
		return true
	case way != WayDirect && v.on && at != nil && p.IP == at.IP:
		return false
	case strings.Contains(p.IP, ":"):
		return p.Country == v.line.Country && (own || at != nil && p.Country != at.Country)
	}
	return identify(p.IP, p.Country).Key == v.line.Key
}

// doubtful says whether a site's address came from a name server that Rah has not chosen. None of them leads Iranian sites elsewhere.
func (v viewpoint) doubtful(way, site string) bool {
	switch {
	case under(iranianSites, site):
		return false
	case v.named:
		return way == WayDirect
	case !v.on || !v.s.Whole:
		return true
	}
	return way == WayDirect && len(v.s.LineDNS) > 0 || slices.ContainsFunc(v.s.DNS, func(d NameServer) bool { return d.Direct })
}

// ledAway names who carries a site whose name leads to them, "" when all is well. Some name servers in Iran, made for sites that shut the
// country out, answer with an address of their own and take the traffic along from there. Such a site sees neither the line's address nor
// the tunnel's.
func (v viewpoint) ledAway(ctx context.Context, addrs []string) string {
	i := slices.IndexFunc(addrs, func(a string) bool { return !strings.Contains(a, ":") })
	if i < 0 || !slices.Contains(v.own, addrs[i]) && !(identify(addrs[i], "").iranian() && v.carrier(ctx, addrs[i])) {
		return ""
	}
	return first(ownerOf(ctx, v.ask, addrs[i]), addrs[i])
}

// carrier says whether somebody at an address takes along what is meant for others: two companies that have nothing to do with each other
// show their certificates there.
func (v viewpoint) carrier(ctx context.Context, addr string) bool {
	if yes, ok := v.tried.Load(addr); ok {
		return yes.(bool)
	}
	var shown atomic.Int32
	pool(ctx, 2, []string{"www.google.com", "github.com"}, func(name string) {
		c, err := v.raw(ctx, "tcp", net.JoinHostPort(addr, "443"))
		if err != nil {
			return
		}
		defer c.Close()
		if tls.Client(c, &tls.Config{ServerName: name}).HandshakeContext(ctx) == nil {
			shown.Add(1)
		}
	})
	if ctx.Err() == nil {
		v.tried.Store(addr, shown.Load() == 2)
	}
	return shown.Load() == 2
}

// exit is where a way through a tunnel comes out, nil while that is not known, and whether anything gets through it at all. Call with mu
// held.
func (a *App) exit(way string) (at *Place, open bool) {
	switch s := a.sides[way]; {
	case way == WayTunnel || s.state == SideMain:
		return a.there, true
	case s.state != SideOn:
		return nil, false
	case a.ends[way].route == s.route:
		return a.ends[way].at, true
	}
	return nil, true
}

// covered is how programs connect that the connection covers: like any, because of the virtual card, or through the local proxy. To one
// that speaks SOCKS5 many bring an address, as curl does with socks5://.
func (s Spec) covered(on bool) dialFunc {
	switch d := s.Door; {
	case !on || s.Whole:
		return (&net.Dialer{Timeout: 8 * time.Second}).DialContext
	case d == nil:
		return portDial(s.Port)
	case d.HTTP:
		return connectDial(net.JoinHostPort("127.0.0.1", strconv.Itoa(d.Port)), d.User, d.Pass)
	default:
		x, _ := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(d.Port)), &proxy.Auth{User: d.User, Password: d.Pass}, nil)
		return func(ctx context.Context, network, to string) (net.Conn, error) {
			if name, port, err := net.SplitHostPort(to); err == nil && !isIP(name) {
				addrs, err := systemNames(ctx, name)
				if err != nil {
					return nil, err
				}
				to = net.JoinHostPort(addrs[0], port)
			}
			return x.(proxy.ContextDialer).DialContext(ctx, network, to)
		}
	}
}

// connectDial goes through an HTTP proxy.
func connectDial(at, user, pass string) dialFunc {
	return func(ctx context.Context, _, to string) (net.Conn, error) {
		c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", at)
		if err != nil {
			return nil, err
		}
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		q := &http.Request{Method: "CONNECT", URL: &url.URL{Opaque: to}, Host: to, Header: http.Header{}}
		if user != "" {
			q.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
		}
		if err = q.Write(c); err == nil {
			var r *http.Response
			if r, err = http.ReadResponse(bufio.NewReader(c), q); err == nil && r.StatusCode != 200 {
				err = fmt.Errorf("the proxy answered %d", r.StatusCode)
			}
		}
		if err != nil {
			c.Close()
			return nil, err
		}
		return c, nil
	}
}

// says asks a site for the page on which Cloudflare tells what it sees, also at its name with www.
func says(ctx context.Context, dial dialFunc, site string) (ip, loc string) {
	type answer struct{ ip, loc string }
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second) // those that can, answer in one or two
	defer cancel()
	names := []string{site, "www." + site}
	out := make(chan answer, len(names))
	c := browser(dial, true, 10*time.Second)
	for _, name := range names {
		go func() {
			ip, loc := traceOf(ctx, c, name)
			out <- answer{ip, loc}
		}()
	}
	for range names {
		if a := <-out; a.ip != "" {
			return a.ip, a.loc
		}
	}
	return
}

func traceOf(ctx context.Context, c *http.Client, name string) (ip, loc string) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+name+"/cdn-cgi/trace", nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", browserUA)
	res, err := c.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	said := map[string]string{}
	for _, l := range strings.Split(string(body), "\n") {
		k, v, _ := strings.Cut(l, "=")
		said[k] = v
	}
	if _, err := netip.ParseAddr(said["ip"]); err != nil || said["h"] != name || res.StatusCode != 200 {
		return "", "" // a page of its own at that address
	}
	return said["ip"], said["loc"]
}

// under says whether a site is one of these or belongs to one.
func under(names []string, site string) bool {
	return slices.ContainsFunc(names, func(n string) bool {
		n = strings.TrimPrefix(n, "domain:")
		return site == n || strings.HasSuffix(site, "."+n)
	})
}

// houses are the networks nobody reaches from outside.
var houses = prefixes(strings.Join(privateRanges, " "))

// way says where a site's traffic goes for a program without a rule of its own, and why when that is past the tunnel: in the order in
// which StartLive gives the core its rules. addrs are the site's addresses where the rules get to see them. Programs take any of them, so
// one is enough for a rule.
func (s Spec) way(site string, addrs []string) (way, why string) {
	wrong := filtered(addrs) // the filter's own answer leads into the tunnel, where the server reads the name
	for _, g := range narrowFirst(s.Rules, RuleSite) {
		if under(g.names, site) {
			if g.way == WayDirect && wrong {
				return WayTunnel, ""
			}
			return g.way, WhyRule
		}
	}
	if wrong {
		return WayTunnel, ""
	}
	in := func(ranges []netip.Prefix) bool {
		return slices.ContainsFunc(addrs, func(a string) bool { return within(ranges, a) })
	}
	for _, g := range narrowFirst(s.Rules, RuleAddress) {
		if in(spans(g.names)) {
			return g.way, WhyRule
		}
	}
	switch {
	case in(houses):
		return WayDirect, WhyHouse
	case slices.ContainsFunc(s.DNS, func(d NameServer) bool { return d.Direct && slices.Contains(addrs, d.Addr) }):
		return WayDirect, WhyDNS
	case s.IranDirect && (under(iranianSites, site) || slices.ContainsFunc(addrs, func(a string) bool { return identify(a, "").iranian() })):
		return WayDirect, WhyIran
	case s.RestDirect:
		return WayDirect, WhyRest
	}
	return WayTunnel, ""
}

// spans reads the places of rules for addresses: single ones and ranges.
func spans(names []string) (out []netip.Prefix) {
	for _, n := range names {
		if p, err := netip.ParsePrefix(n); err == nil {
			out = append(out, p)
		} else if a, err := netip.ParseAddr(n); err == nil {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	return
}

// ---- whose an address is ----

// origins remembers what Team Cymru's public list says, by the name that was asked for.
var origins sync.Map

func origin(ctx context.Context, ask asker, name string) string {
	if v, ok := origins.Load(name); ok {
		return v.(string)
	}
	list, err := ask(ctx, name, dns.TypeTXT)
	if err != nil || len(list) == 0 { // which may be the fault of this line or this moment
		return ""
	}
	origins.Store(name, list[0])
	return list[0]
}

// ownerOf names the company behind an address: DigitalOcean, Cloudflare. A site can look that up as well, and tell a rented server from a
// home. The country in that list is where the company is registered, which says nothing about the address.
func ownerOf(ctx context.Context, ask asker, ip string) string {
	if id := identify(ip, ""); id.iranian() {
		return id.Name
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	back, zone := "", "origin.asn.cymru.com"
	if a.Is4() {
		for _, b := range a.As4() {
			back = strconv.Itoa(int(b)) + "." + back
		}
	} else {
		zone = "origin6.asn.cymru.com"
		for _, b := range a.As16() {
			back = fmt.Sprintf("%x.%x.", b&15, b>>4) + back
		}
	}
	n, _, _ := strings.Cut(origin(ctx, ask, back+zone), " ") // the network's number: "14061 | 192.0.2.0/24 | US | arin | 2012-09-25"
	if n == "" {
		return ""
	}
	f := strings.Split(origin(ctx, ask, "AS"+n+".asn.cymru.com"), " | ") // "14061 | US | arin | 2012-09-25 | DIGITALOCEAN-ASN - DigitalOcean, LLC, US"
	name := f[len(f)-1]
	if i := strings.LastIndex(name, ", "); i >= 0 && len(name)-i == 4 {
		name = name[:i]
	}
	if _, long, ok := strings.Cut(name, " - "); ok {
		name = long
	}
	return ownerName(name)
}
