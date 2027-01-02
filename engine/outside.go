package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What the world sees of this computer while it is connected: the address it comes from, and who hears the names it asks for.

// Place is a public address and the country it is in.
type Place struct {
	IP      string `json:"ip"`
	Country string `json:"country"` // two letters, empty when nobody knows
}

// Leak says whether anybody on the computer's own line hears which names it asks for.
type Leak struct {
	State string    `json:"state"`
	By    []string  `json:"by,omitempty"` // whose servers were asked
	At    time.Time `json:"at"`
}

// States of a Leak.
const (
	LeakAsking  = "asking"
	LeakNone    = "none"
	LeakThere   = "leak"    // a server of the line's operator or country was asked
	LeakChosen  = "chosen"  // it is the person's wish: a DNS server past the tunnel, or a rest that skips it. The line can read along
	LeakAside   = "aside"   // something else on this computer answers for names, and Rah cannot tell whether the line hears it
	LeakUnknown = "unknown" // nobody could tell
)

const outsideFor = 10 * time.Minute // what was found out is asked for again after that, when somebody looks. By the clock on the wall, which goes on during sleep

// lookOutside finds out both for the connection that is up, beside everything else. What is known already stays until there is an answer.
func (a *App) lookOutside(s Spec) {
	var ctx context.Context
	var line Identity
	a.set(func() {
		if a.outside != nil {
			a.outside()
		}
		ctx, a.outside = context.WithCancel(a.root)
		a.outsideAt, a.runs, line = time.Now().Round(0), s, a.id
		if a.leak == nil && s.Door == nil {
			a.leak = &Leak{State: LeakAsking}
		}
	})
	still := func(f func()) { // otherwise a later look, for another connection or line, has taken over
		a.set(func() {
			if ctx.Err() == nil {
				f()
			}
		})
	}
	go func() {
		dial := portDial(s.ownPort())
		out := comesOut(ctx, dial)
		if out != nil {
			still(func() { a.there = out })
		}
		if s.Door == nil { // each program that is told the proxy's address looks names up its own way
			l := s.leak(ctx, line, out, systemNames)
			if still(func() { a.leak = &l }); ctx.Err() == nil {
				note("names: %s, %d kinds of servers were asked", l.State, len(l.By))
			}
		}
		for tries := 0; out == nil && tries < 3 && ctx.Err() == nil; tries++ {
			pause(ctx, 3*time.Second)
			if out = comesOut(ctx, dial); out != nil || tries == 2 {
				still(func() { a.there = out })
			}
		}
	}()
}

// LookOutside asks again when what is known is not fresh any more, or at once when the person wants it. The line may have got another
// address as well: a router does that without a word.
func (a *App) LookOutside(now bool) {
	a.mu.Lock()
	on, age := a.phase == On, time.Since(a.outsideAt)
	due := on && (now || age > outsideFor || a.there == nil && age > time.Minute)
	line, open, no, moved := a.line, a.open, a.lineNo, a.online() && time.Since(a.looked) > outsideFor
	if moved {
		a.looked = time.Now().Round(0)
	}
	s, root := a.runs, a.root
	if due { // keep asks the extra tunnels again when it looks after them the next time
		for way, e := range a.ends {
			e.old = true
			a.ends[way] = e
		}
	}
	a.mu.Unlock()
	if due {
		if now {
			a.set(func() { a.leak = nil })
		}
		a.lookOutside(s)
	}
	if moved {
		go func() {
			// Whoever does not answer now proves nothing: the connection has checks of its own for that.
			if id, reach := line.Look(root, open); reach == ReachWorld {
				a.set(func() {
					if no == a.lineNo && id.Key == a.id.Key {
						a.id = id
					}
				})
			}
		}()
	}
}

// comesOut asks Cloudflare which address a connection arrives from. By address, so that IPv4 is asked about.
func comesOut(ctx context.Context, dial dialFunc) *Place {
	for _, edge := range knownEdges[:2] {
		ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		ip, loc := trace(ctx, dial, edge, true)
		cancel()
		if ip != "" {
			return &Place{ip, loc}
		}
	}
	return nil
}

// ---- who hears the names ----

// nameAsker looks a name up the way some programs do.
type nameAsker func(ctx context.Context, name string) ([]string, error)

// systemNames is the way of every program that does nothing special. The dot at the end keeps the system from trying endings of its own.
func systemNames(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, name+".")
}

// server is one that was seen asking for a name.
type server struct{ ip, country, owner string }

// leak finds out who hears the names. It has a name looked up that nobody has ever asked for, so that the question goes all the way to
// the one who answers for it. That is a public service, which then tells whose servers came with the question.
//
// Where only browsers are covered it is asked for as they do it: they leave the name to the proxy.
func (s Spec) leak(ctx context.Context, line Identity, out *Place, system nameAsker) Leak {
	l := Leak{State: LeakUnknown, At: time.Now()}
	if s.Whole {
		for _, d := range s.DNS {
			if d.Direct {
				l.State, l.By = LeakChosen, append(l.By, d.Addr)
			}
		}
		if l.State == LeakChosen {
			return l
		}
	}
	if !s.Whole && s.RestDirect { // a browser gives the name to Rah, which looks it up where the site is reached: on the line
		l.State = LeakChosen
		return l
	}
	dial, custom := portDial(s.ownPort()), slices.ContainsFunc(s.DNS, func(d NameServer) bool { return publicDNS[d.Addr] == "" })
	ask := system
	if !s.Whole {
		covered := portDial(s.Port)
		ask = func(ctx context.Context, name string) ([]string, error) {
			// The core says yes to a connection before the far end has looked the name up. Only an answer shows that it has.
			c := httpClient(covered, true, 8*time.Second)
			req, err := http.NewRequestWithContext(ctx, "GET", "http://"+name+"/", nil)
			if err != nil {
				return nil, err
			}
			res, err := c.Do(req)
			if err == nil {
				res.Body.Close()
			}
			return nil, err
		}
	}
	for _, service := range []leakService{bashWS, ipAPI} {
		each, cancel := context.WithTimeout(ctx, 12*time.Second)
		seen, err := service(each, ask, dial)
		cancel()
		if ctx.Err() != nil {
			return l // the connection has changed meanwhile
		}
		if errors.Is(err, errFiltered) {
			return Leak{State: LeakThere, By: []string{line.Name}, At: l.At}
		}
		if err == nil && len(seen) == 0 {
			err = errors.New("nobody was seen")
		}
		if err != nil {
			note("names: no telling who was asked: %v", why(err))
			continue
		}
		l.State = LeakNone
		var mine, others []string
		for _, x := range seen {
			if x.on(line, out, custom) {
				mine = append(mine, x.name())
			} else {
				others = append(others, x.name())
			}
		}
		if l.By = others; len(mine) > 0 {
			l.State, l.By = LeakThere, mine
		} else if s.Whole && !asksRah() {
			l.State = LeakAside // the servers alone do not show it: a router can pass questions on to Google, in the open
		}
		slices.Sort(l.By)
		l.By = slices.Compact(l.By)
		return l
	}
	return l
}

// on says whether a server belongs to the line: to its operator, or to another one in its country. Only the operator's own count where the
// connection comes out in the same country, because the server at its end may ask the others, and where the person has chosen a server
// nobody knows, because that may be one of them. The well-known ones are in every country at once.
func (x server) on(line Identity, out *Place, custom bool) bool {
	own := identify(x.ip, x.country)
	if own.Key == line.Key { // abroad a key stands for a neighbourhood of addresses
		return true
	}
	if custom || out != nil && out.Country == line.Country || slices.Contains(everywhere, x.name()) {
		return false
	}
	return own.iranian() && line.iranian() || x.country != "" && x.country == line.Country
}

var everywhere = []string{"Cloudflare", "Google", "Quad9", "OpenDNS", "AdGuard"}

// Whose a server is, in the words people know. "AS42 Woodynet Inc." is where Quad9 stands.
var (
	ownerNumber = regexp.MustCompile(`^AS\d+ `)
	ownerForm   = regexp.MustCompile(`(?i)[, ]+(llc|inc|ltd|limited|gmbh|corp|sas|b\.?v|s\.?a)\.?$`)
	ownerCalled = map[string]string{"cloudflare": "Cloudflare", "woodynet": "Quad9", "cisco opendns": "OpenDNS"}
)

func (x server) name() string {
	if own := identify(x.ip, x.country); own.iranian() {
		return own.Name
	}
	return first(ownerName(ownerNumber.ReplaceAllString(x.owner, "")), x.ip)
}

func ownerName(s string) string {
	s = ownerForm.ReplaceAllString(tidyTitle(s), "")
	if known := ownerCalled[strings.ToLower(s)]; known != "" {
		return known
	}
	words := strings.Fields(s) // some are as long as "TEKNOSOS BILISIM HIZMETLERI VE TIC. LTD. STI."
	if words = words[:min(3, len(words))]; s == strings.ToUpper(s) {
		for i, w := range words {
			if len(w) > 4 {
				words[i] = w[:1] + strings.ToLower(w[1:])
			}
		}
	}
	return strings.Join(words, " ")
}

// leakService has names looked up by ask and tells, over dial, who came with the question.
type leakService func(ctx context.Context, ask nameAsker, dial dialFunc) ([]server, error)

var errFiltered = errors.New("the filter answered in the server's place")

// filtered says whether an answer is the one the filter gives. No server outside the country gives that.
func filtered(addrs []string) bool {
	return slices.ContainsFunc(addrs, func(a string) bool { return within(prefixes(strings.Join(filterRange, " ")), a) })
}

func randomName(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = "abcdefghijklmnopqrstuvwxyz0123456789"[rand.IntN(36)]
	}
	return string(b)
}

// bashWS notes who asks for a name under bash.ws. Several, because some resolvers send each question from another server.
func bashWS(ctx context.Context, ask nameAsker, dial dialFunc) (seen []server, err error) {
	id, answered, wrong := randomName(16), 0, false
	var mu sync.Mutex
	pool(ctx, 6, []int{1, 2, 3, 4, 5, 6}, func(n int) {
		addrs, e := ask(ctx, strconv.Itoa(n)+"."+id+".bash.ws")
		mu.Lock()
		defer mu.Unlock()
		if wrong = wrong || filtered(addrs); e == nil {
			answered++
		} else if err == nil {
			err = e
		}
	})
	if wrong {
		return nil, errFiltered
	}
	if answered == 0 {
		return nil, err
	}
	// A system that asks on two ways at once, as Windows can, goes on with the first answer. The other question may still be on its way.
	pause(ctx, time.Second)
	var rows []struct{ IP, Country, ASN, Type string }
	if err := getJSON(ctx, dial, "https://bash.ws/dnsleak/test/"+id+"?json", "", &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if _, err := netip.ParseAddr(r.IP); err == nil && r.Type == "dns" {
			seen = append(seen, server{r.IP, strings.ToUpper(r.Country), r.ASN})
		}
	}
	return seen, nil
}

// ipAPI does the same for one server at a time.
func ipAPI(ctx context.Context, ask nameAsker, dial dialFunc) (seen []server, err error) {
	for range 2 {
		host := randomName(32) + ".edns.ip-api.com"
		addrs, err := ask(ctx, host)
		if filtered(addrs) {
			return nil, errFiltered
		}
		if err != nil {
			return nil, err
		}
		at := "" // fetched from there, or the far end would look the name up as well and be the one who came with the question
		if i := slices.IndexFunc(addrs, func(a string) bool { return !strings.Contains(a, ":") }); i >= 0 {
			at = addrs[i]
		}
		var r struct{ DNS struct{ IP, Geo string } }
		if err := getJSON(ctx, dial, "https://"+host+"/json", at, &r); err != nil {
			return nil, err
		}
		if _, err := netip.ParseAddr(r.DNS.IP); err != nil {
			continue
		}
		land, owner, _ := strings.Cut(r.DNS.Geo, " - ")
		code := ""
		for k, v := range countryNames {
			if v == land {
				code = k
			}
		}
		seen = append(seen, server{r.DNS.IP, code, owner})
	}
	return seen, nil
}

// getJSON fetches a page over dial, from the address at when there is one.
func getJSON(ctx context.Context, dial dialFunc, page, at string, to any) error {
	c := browser(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, port, err := net.SplitHostPort(addr); err == nil && at != "" {
			addr = net.JoinHostPort(at, port)
		}
		return dial(ctx, network, addr)
	}, true, 10*time.Second)
	req, err := http.NewRequestWithContext(ctx, "GET", page, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", clientName)
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("answer %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(to)
}
