package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// Tunnels beside the main one. Each has a few of the configs, and rules can send apps, sites and addresses through it. In the core
// each is one more outbound, which can be exchanged by itself. The connection stands and falls with the main tunnel alone.

// extraWays are the ways through them. There are no others: the helper takes none it does not know. Each tunnel is a connection of
// its own that is checked all the time, so they are few.
var extraWays = []string{"tunnel2", "tunnel3", "tunnel4", "tunnel5"}

// Extra is such a tunnel as the person made it.
type Extra struct {
	Way     string   `json:"way"`
	Name    string   `json:"name"`
	Configs []string `json:"configs"` // Link.Key. The best of them on a network is used there
}

// Exit is where an extra tunnel of the running connection leads.
type Exit struct {
	Way   string `json:"way"`
	Link  string `json:"link,omitempty"` // empty: nowhere, what is sent there is refused
	Front bool   `json:"front,omitempty"`
	Addr  string `json:"addr,omitempty"`
	Setup Setup  `json:"setup"`
	ECH   string `json:"ech,omitempty"`
	Own   int    `json:"own"` // the local port where the app itself asks for something through it
}

func exitTo(way string, own int, r Route) Exit {
	return Exit{Way: way, Link: r.Link.Raw, Front: r.Front, Addr: r.addr(), Setup: r.Setup, ECH: r.ECH, Own: own}
}

// main is an exit by the main tunnel's route.
func (s Spec) main(way string, own int) Exit {
	return Exit{Way: way, Link: s.Link, Front: s.Front, Addr: s.Addr, Setup: s.Setup, ECH: s.ECH, Own: own}
}

func (s Spec) extra(way string) *Exit {
	if i := slices.IndexFunc(s.Extra, func(x Exit) bool { return x.Way == way }); i >= 0 {
		return &s.Extra[i]
	}
	return nil
}

// checkExtras refuses what the app never asks for.
func (s Spec) checkExtras() error {
	seen := map[string]bool{}
	for _, x := range s.Extra {
		if !slices.Contains(extraWays, x.Way) || seen[x.Way] {
			return errors.New("there is no such tunnel")
		}
		if x.Own < 1024 || x.Own > 65535 {
			return errors.New("the local port is out of range")
		}
		seen[x.Way] = true
	}
	for _, r := range s.Rules {
		if slices.Contains(extraWays, r.Way) && !seen[r.Way] {
			return errors.New("a rule is about a tunnel that is not there")
		}
	}
	return nil
}

// outbound is what the core needs for x, with its route when it has one.
func (x Exit) outbound(iface string) (obj, *Route, error) {
	if x.Link == "" {
		return blocked(exits[x.Way]), nil, nil
	}
	r, err := routeTo(x.Link, x.Front, x.Addr, x.Setup, x.ECH)
	if err != nil {
		return nil, nil, err
	}
	return r.outbound(exits[x.Way], iface), &r, nil
}

// blocked is an outbound that refuses everything.
//
// delay: without it the core holds what is blocked open for 30 to 90 seconds. And no condition: with one, even one that always
// fits, it would first look up the name of a blocked site.
func blocked(tag string) obj {
	return obj{"tag": tag, "protocol": "freedom", "settings": obj{"firewall": []obj{{"action": "block", "delay": 0, "logLevel": "none"}}}}
}

// ---- holding them, beside the main tunnel ----

// side is an extra tunnel of the running connection. Only keep touches it.
type side struct {
	exit    Exit // what the core has
	configs []string
	pick    *Pick // its own route, nil while it has none
	lent    bool  // it goes by the main tunnel's route meanwhile
	fails   int
	next    time.Time // no earlier than this another try
}

// sideShown is what the window learns about one. route stands for the way it takes, empty while it has none of its own.
type sideShown struct{ state, config, route string }

// sideEnd is where a route of an extra tunnel comes out.
type sideEnd struct {
	route string
	at    *Place // nil until there is an answer
	old   bool   // to be asked for again
}

// States of an extra tunnel, as the window shows them.
const (
	SideOn      = "on"
	SideTrying  = "trying"
	SideWaiting = "waiting" // no way through: what goes there is refused
	SideMain    = "main"    // no way through: it uses the main tunnel
)

func (x *side) shown() sideShown {
	switch {
	case x.pick != nil:
		return sideShown{SideOn, x.pick.Config, fmt.Sprint(x.exit.Own, x.pick.Config, x.pick.Addr, x.pick.Setup)}
	case x.lent:
		return sideShown{state: SideMain}
	case x.fails > 0:
		return sideShown{state: SideWaiting}
	}
	return sideShown{state: SideTrying}
}

// arrange makes the sides fit the tunnels there are.
func (c *conn) arrange(list []Extra) {
	next := map[string]*side{}
	for _, t := range list {
		if next[t.Way] = c.sides[t.Way]; next[t.Way] == nil {
			next[t.Way] = &side{exit: Exit{Way: t.Way}}
		}
	}
	c.sides = next
}

// order lists the ways of the sides, always the same way round.
func (c *conn) order() []string { return slices.Sorted(maps.Keys(c.sides)) }

// extras are the exits as they are.
func (c *conn) extras() (out []Exit) {
	for _, way := range c.order() {
		out = append(out, c.sides[way].exit)
	}
	return
}

// turn sends an extra tunnel somewhere else.
func (c *conn) turn(ctx context.Context, x *side, to Exit) error {
	s := c.spec
	s.Extra = slices.Clone(s.Extra)
	at := s.extra(to.Way)
	if at == nil {
		return errors.New("this tunnel is not part of the connection")
	}
	*at = to
	if err := c.exchange(ctx, s, to.Way); err != nil {
		return err
	}
	c.spec, x.exit = s, to
	return nil
}

// tend looks after the extra tunnels: it checks those that have a route and finds one for those that have none. looks says that
// there are new results, so that one with a route may find a better one.
func (a *App) tend(ctx context.Context, c *conn, looks bool) {
	if !c.up || len(c.sides) == 0 || ctx.Err() != nil {
		return
	}
	var list []Extra
	lend, stay := false, false
	a.store.read(func(d *data) { list, lend, stay = slices.Clone(d.Tunnels), d.Lend, d.Stay })
	a.mu.Lock()
	lent := maps.Clone(a.lent)
	a.mu.Unlock()
	n, _ := a.store.network(c.key)

	// Finding out takes seconds, so it goes on for all of them at once. Nothing is changed meanwhile.
	type finding struct {
		x     *side
		to    *Pick // the route to take, nil for none
		lost  bool  // the one it has is dead
		tried bool
	}
	var found []*finding
	var wg sync.WaitGroup
	for _, t := range list {
		x := c.sides[t.Way]
		if x == nil {
			continue // made a moment ago: the connection is made anew for it
		}
		keys := slices.DeleteFunc(slices.Clone(t.Configs), func(k string) bool { return a.has(k) == nil })
		look := looks
		if !slices.Equal(keys, x.configs) {
			x.configs, x.fails, x.next, look = keys, 0, time.Time{}, true
		}
		f := &finding{x: x}
		found = append(found, f)
		wg.Go(func() {
			if x.pick != nil && slices.Contains(keys, x.pick.Config) {
				if c.passes(ctx, x.exit.Own) {
					if look && !stay {
						f.to = better(*x.pick, n.Picks, keys)
					}
					return
				}
				note("%s: no page through its route any more", t.Way)
			}
			f.lost = x.pick != nil
			if !f.lost && !look && time.Now().Before(x.next) {
				return
			}
			f.tried = true
			if p, ok := a.firstAnswering(ctx, a.candidates(keys, n)); ok {
				f.to = &p
			}
		})
	}
	wg.Wait()
	for _, f := range found {
		if ctx.Err() != nil {
			break
		}
		x, way := f.x, f.x.exit.Way
		if f.to != nil && a.lead(ctx, c, x, *f.to) {
			a.set(func() { delete(a.lent, way) })
			delete(lent, way)
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if x.pick != nil && !f.lost {
			continue // it goes on as it was
		}
		if f.tried {
			x.pick = nil
			x.fails++
			wait := min(30*time.Second<<min(x.fails-1, 5), 10*time.Minute)
			x.next = time.Now().Add(wait)
			note("%s: no way through with %d configs, next try in %s", way, len(x.configs), wait)
		}
		if x.fails == 0 {
			continue
		}
		to := Exit{Way: way, Own: x.exit.Own}
		borrow := lend || lent[way]
		if borrow {
			to = c.spec.main(way, x.exit.Own)
		}
		if to != x.exit {
			if err := c.turn(ctx, x, to); err != nil {
				note("%s: could not be changed: %v", way, err)
				continue
			}
			note("%s: %s", way, map[bool]string{true: "goes by the main tunnel meanwhile", false: "closed until it finds a way"}[borrow])
		}
		x.lent = borrow
	}
	a.showSides(c)
}

// lead puts an extra tunnel on a route and says whether pages come through it. A better one that turns out not to work is given back.
func (a *App) lead(ctx context.Context, c *conn, x *side, p Pick) bool {
	r, ok := a.route(ctx, p)
	if !ok {
		return false
	}
	before, had, way := x.exit, x.pick, x.exit.Way
	if err := c.turn(ctx, x, exitTo(way, x.exit.Own, r)); err != nil {
		note("%s: could not be moved to %s: %v", way, a.words(p), err)
		return false
	}
	if !c.passes(ctx, x.exit.Own) {
		if ctx.Err() == nil {
			note("%s: no page through %s", way, a.words(p))
		}
		// Also when the person has changed their mind meanwhile: what the core has must be what x says.
		if err := c.turn(context.WithoutCancel(ctx), x, before); err != nil {
			note("%s: could not be put back: %v", way, err)
			x.pick, x.lent = nil, false
		}
		return false
	}
	if had == nil || !had.same(p) {
		note("%s: on %s", way, a.words(p))
	}
	x.pick, x.lent, x.fails, x.next = &p, false, 0, time.Time{}
	return true
}

// passes says whether a page comes through a local port.
func (c *conn) passes(ctx context.Context, port int) bool {
	for i := range 3 {
		if i > 0 {
			pause(ctx, 500*time.Millisecond)
		}
		if ctx.Err() != nil {
			return false
		}
		if _, err := get204(ctx, throughPort(port, 6*time.Second)); err == nil {
			return true
		}
	}
	return false
}

// candidates are the routes to try for some configs on a network: what passed there, best first, then guesses for those without
// a result, and last for those that were silent.
func (a *App) candidates(keys []string, n Network) (out []Pick) {
	tested := map[string]bool{}
	for _, p := range n.Picks {
		if slices.Contains(keys, p.Config) {
			tested[p.Config] = true
			if len(out) < 4 {
				out = append(out, p)
			}
		}
	}
	for _, silent := range []bool{false, true} {
		for _, k := range keys {
			if c := a.has(k); c != nil && !tested[k] && slices.Contains(n.Dead, k) == silent && len(out) < 8 {
				out = append(out, guesses(c, n.Picks)...)
			}
		}
	}
	return out[:min(8, len(out))]
}

// better is the best known route of some configs if it is clearly better than the one in use, else nil.
func better(now Pick, picks []Pick, keys []string) *Pick {
	var best *Pick
	for _, p := range picks {
		if p.same(now) {
			now = p // with its latest result
		}
		if best == nil && slices.Contains(keys, p.Config) {
			best = &p
		}
	}
	if best == nil || best.same(now) || now.M.Works() && best.M.Score() > 0.85*now.M.Score() {
		return nil
	}
	return best
}

// showSides tells the window how the extra tunnels do, and has each new route asked where it comes out.
func (a *App) showSides(c *conn) {
	next := map[string]sideShown{}
	for way, x := range c.sides {
		next[way] = x.shown()
	}
	a.mu.Lock()
	same := maps.Equal(next, a.sides)
	for way, s := range next {
		if e := a.ends[way]; s.route != "" && (e.route != s.route || e.old) {
			if e.route != s.route {
				e.at = nil
			}
			a.ends[way] = sideEnd{route: s.route, at: e.at}
			go a.askEnd(way, s.route, c.sides[way].exit.Own)
		}
	}
	a.mu.Unlock()
	if !same {
		a.set(func() { a.sides = next })
	}
}

func (a *App) askEnd(way, route string, port int) {
	for range 3 {
		p := comesOut(a.root, portDial(port))
		a.mu.Lock()
		mine := a.ends[way].route == route
		a.mu.Unlock()
		if !mine || a.root.Err() != nil {
			return
		}
		if p != nil {
			a.set(func() {
				if a.ends[way].route == route {
					a.ends[way] = sideEnd{route: route, at: p}
				}
			})
			return
		}
		pause(a.root, 5*time.Second)
	}
}

// sideLeak says who hears the names of what goes through an extra tunnel. Its sites are asked for inside it, whatever server the person
// has chosen for the rest. The names an app asks for, and those that lead to an address with a rule, are looked up as everybody's are.
func sideLeak(all *Leak, rules []Rule, way string) string {
	switch {
	case all == nil:
		return ""
	case all.State == LeakChosen && !slices.ContainsFunc(rules, func(r Rule) bool { return r.Way == way && r.Kind != RuleSite }):
		return LeakNone
	}
	return all.State
}

// ---- wishes ----

// SetTunnel makes a tunnel, or changes the one with that way. It returns its way.
func (a *App) SetTunnel(way, name string, keys []string) (string, error) {
	keys = slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return a.has(k) == nil })
	if len(keys) == 0 {
		return "", errors.New("a tunnel needs a config")
	}
	fresh, err := way == "", error(nil)
	saved := a.store.change(func(d *data) {
		i := slices.IndexFunc(d.Tunnels, func(t Extra) bool { return t.Way == way })
		if fresh {
			free := slices.DeleteFunc(slices.Clone(extraWays), func(w string) bool {
				return slices.ContainsFunc(d.Tunnels, func(t Extra) bool { return t.Way == w })
			})
			if len(free) == 0 {
				err = fmt.Errorf("there can be %d extra tunnels", len(extraWays))
				return
			}
			way, i = free[0], len(d.Tunnels)
			d.Tunnels = append(slices.Clone(d.Tunnels), Extra{Way: way})
		}
		if i < 0 {
			err = errors.New("this tunnel is gone")
			return
		}
		d.Tunnels = slices.Clone(d.Tunnels)
		d.Tunnels[i].Name = first(tidyTitle(name), d.Tunnels[i].Name, "Tunnel "+strings.TrimPrefix(way, "tunnel"))
		d.Tunnels[i].Configs = keys
	})
	if err = errors.Join(err, saved); err != nil {
		return "", err
	}
	note("%s: has %d configs now", way, len(keys))
	if fresh {
		a.remake(func() {})
	} else {
		a.set(func() {})
		a.nudge()
	}
	return way, nil
}

// RemoveTunnel takes a tunnel away. What went through it goes through the main one.
func (a *App) RemoveTunnel(way string) error {
	gone := false
	err := a.store.change(func(d *data) {
		n := len(d.Tunnels)
		d.Tunnels = slices.DeleteFunc(slices.Clone(d.Tunnels), func(t Extra) bool { return t.Way == way })
		if gone = len(d.Tunnels) < n; !gone {
			return
		}
		// The rules stay, for the main one. Without its own rule a site could fall to a wider one that skips the tunnel.
		d.Rules = slices.Clone(d.Rules)
		for i, r := range d.Rules {
			if r.Way == way {
				d.Rules[i].Way = WayTunnel
			}
		}
	})
	if err == nil && gone {
		note("%s: removed", way)
		a.remake(func() { delete(a.lent, way) })
	}
	return err
}

// Borrow lets an extra tunnel without a way use the main one until it finds one, or until the connection ends.
func (a *App) Borrow(way string) {
	a.set(func() {
		if a.lent == nil {
			a.lent = map[string]bool{}
		}
		a.lent[way] = true
	})
	a.nudge()
}
