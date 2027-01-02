package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

const (
	freshFor     = 3 * 24 * time.Hour // results older than this are renewed after connecting
	healthEvery  = 15 * time.Second
	recheckPause = 20 * time.Minute
	narrowPause  = 5 * time.Minute // between searches for something better than name lookups
	idle         = time.Hour
)

// conn is the running connection. Only keep touches it.
type conn struct {
	up     bool
	spec   Spec
	live   *Live       // running in this program, for browsers only
	helper *helperLink // or in the helper, for the whole computer
	undo   func()
	sides  map[string]*side // the extra tunnels, by way

	key    string // the network, line and wishes it was made for
	lineNo int
	redo   int
	recent []float64 // seconds the last pages took
	watch  *watch    // what the log says about it
	fails  int
	again  time.Time // when the route in use last got a second chance
	sought time.Time // when something better than name lookups was last looked for
	open   bool      // whether the line reached the world then

	until   context.Context // no page is waited for any longer once this ends, see untilBetter. nil: nothing better is coming
	hurried bool            // that has happened since the last connection that stood, and does not happen twice
}

// ended is why not to go on with a route: the person wants something else, or there is a better one by now.
func (c *conn) ended(ctx context.Context) error {
	if c.until != nil && ctx.Err() == nil {
		return c.until.Err()
	}
	return ctx.Err()
}

// keep holds the connection to what the person wants, until ctx ends.
func (a *App) keep(ctx context.Context) {
	c := &conn{}
	defer close(a.gone)
	defer note("==== Rah ends")
	defer c.down()
	for {
		step, halt := context.WithCancel(ctx)
		a.mu.Lock()
		a.halt = halt
		a.mu.Unlock()
		wait := a.step(step, c)
		halt()
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
		case <-time.After(wait):
		}
	}
}

// step compares the wishes with the state of things, does the next thing and says when to look again. It gives up as
// soon as ctx ends.
func (a *App) step(ctx context.Context, c *conn) time.Duration {
	a.mu.Lock()
	want, known, usable := a.want, a.known, a.passable()
	key, lineNo, redo, count := a.id.Key, a.lineNo, a.redo, len(a.configs)
	offer := a.offer
	a.offer = nil
	a.mu.Unlock()
	switch {
	case want && !known:
		return idle // the look at the new line ends with a nudge
	case !want || !usable:
		c.down()
		c.fails, c.sides = 0, nil
		a.set(func() { a.covers, a.sides, a.lent = "", nil, nil; a.phase = a.rest(); a.now = a.standing() })
		return idle
	case count == 0:
		c.down()
		a.set(func() {
			a.want, a.phase, a.now = false, Off, nil
			a.note = &Note{Kind: "warn", Text: "There are no configs yet.", Label: "Add configs", Do: "add"}
		})
		return idle
	case !c.up || c.key != key || c.lineNo != lineNo || c.redo != redo:
		if c.key != key {
			c.fails = 0
		}
		if c.key != key || c.lineNo != lineNo { // what was found there says nothing here
			c.sides = nil
			a.set(func() { a.sides, a.lent = nil, nil })
		}
		c.key, c.lineNo, c.redo = key, lineNo, redo
		wait := a.establish(ctx, c)
		a.tend(ctx, c, false)
		return wait
	case offer != nil && offer.key == key && offer.lineNo == lineNo:
		a.improve(ctx, c, offer)
		a.tend(ctx, c, true)
		return healthEvery
	}
	wait := a.health(ctx, c)
	a.tend(ctx, c, false)
	return wait
}

// establish gets the computer connected on c's network, by what is remembered or by a search.
func (a *App) establish(ctx context.Context, c *conn) time.Duration {
	a.set(func() { a.phase = Connecting })
	n, _ := a.store.network(c.key)
	a.mu.Lock()
	cut := a.reach != ReachWorld
	a.mu.Unlock()
	picks := slices.DeleteFunc(slices.Clone(n.Picks), func(p Pick) bool { c := a.has(p.Config); return c == nil || cut && !c.direct() })
	pinned := a.has(n.Pinned)
	if pinned != nil {
		if picks = slices.DeleteFunc(picks, func(p Pick) bool { return p.Config != pinned.Key }); len(picks) == 0 {
			picks = guesses(pinned, n.Picks)
		}
	}
	p, ok := a.firstAnswering(ctx, picks[:min(4, len(picks))])
	if !ok && len(picks) > 0 && a.astray(ctx, c) {
		return 0
	}
	if !ok && pinned == nil && ctx.Err() == nil {
		if p, ok = a.firstFromSearch(ctx); !ok && a.astray(ctx, c) {
			return 0
		}
		if ok && !c.hurried {
			until, settled := a.untilBetter(ctx, p)
			c.until = until
			defer func() { settled(); c.until = nil }()
		}
	}
	if ctx.Err() != nil {
		return 0
	}
	if !ok {
		c.down()
		if pinned != nil {
			return a.failed(ctx, c, &Note{Kind: "warn", Text: pinned.Name + " doesn’t get through here.", Label: "Use the best one", Do: "best"})
		}
		if cut { // the window says what is wrong with the line
			a.mu.Lock()
			_, part := a.chosen()
			a.mu.Unlock()
			if part {
				return a.failed(ctx, c, noneOf(true, "gets through here", "retry"))
			}
			return a.failed(ctx, c, nil)
		}
		return a.failed(ctx, c, a.explain(ctx))
	}
	if err := a.bring(ctx, c, p); err != nil {
		if ctx.Err() == nil && c.ended(ctx) != nil {
			note("the search has something better than %s, which has shown no page yet", a.words(p))
			c.hurried, c.redo = true, -1 // connect again, with what the search found. A tunnel that is up stays up meanwhile
			return 0
		}
		c.down()
		n := &Note{Kind: "warn", Text: capital(err.Error()) + ".", Label: "Try again", Do: "retry"}
		if _, ok := errors.AsType[portTaken](err); ok {
			n.Label, n.Do = "Change it", "door"
		}
		return a.failed(ctx, c, n)
	}
	if pinned == nil && (time.Since(n.Checked) > freshFor || !p.When.IsZero() && time.Since(p.When) > freshFor) {
		a.search(false, false) // returns at once; does nothing when one runs already
	}
	return healthEvery
}

// untilBetter ends when the search under way is done and has another route than p to offer. Where packets get lost, the first route it
// lets a page through on can take a quarter of a minute for the next page.
func (a *App) untilBetter(ctx context.Context, p Pick) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	f := a.find
	a.mu.Unlock()
	go func() {
		if f != nil { // else it has just ended
			select {
			case <-f.done:
			case <-ctx.Done():
				return
			}
		}
		a.mu.Lock()
		better := a.offer != nil && len(a.offer.picks) > 0 && !a.offer.picks[0].same(p)
		a.mu.Unlock()
		if better {
			cancel()
		}
	}()
	return ctx, cancel
}

// astray looks at the line when nothing answers. It is true when no config is to blame, because the line is dead or by
// now somebody else's, such as another phone's hotspot under the same address. watchLine takes over then.
func (a *App) astray(ctx context.Context, c *conn) bool {
	if ctx.Err() != nil {
		return true // the wish has changed; nothing was wrong
	}
	a.mu.Lock()
	line, open, cut := a.line, a.open, a.reach != ReachWorld
	a.mu.Unlock()
	t0 := time.Now()
	id, reach := line.Look(ctx, open)
	if ctx.Err() == nil {
		note("line: asked again because no route answers: %s, %.1f s", whose(id, reach), time.Since(t0).Seconds())
	}
	switch {
	case ctx.Err() != nil:
	case reach != ReachWorld && cut: // no news: the configs were tried all the same
		return false
	case reach != ReachWorld:
		a.leaveLine(func() { a.known, a.reach = true, reach })
	case id.Key != c.key:
		a.leaveLine(func() { a.haveLine, a.known = false, false })
		ring(a.peek)
	default:
		a.set(func() { a.id = id }) // its address may be another one by now
		return false
	}
	return true
}

// failed shows why it did not work and tries again later, less and less often.
func (a *App) failed(ctx context.Context, c *conn, n *Note) time.Duration {
	if ctx.Err() != nil {
		return 0
	}
	c.fails++
	a.set(func() { a.phase, a.covers, a.note = a.rest(), "", n; a.now = a.standing() })
	wait := min(30*time.Second<<min(c.fails-1, 5), 10*time.Minute)
	note("next try in %s", wait)
	return wait
}

// guesses are untested routes for a config, likeliest first.
func guesses(c *Config, picks []Pick) (out []Pick) {
	addrs := slices.Clone(c.Addrs)
	if c.Front {
		for _, p := range picks {
			if isCloudflare(p.Addr) {
				addrs = append([]string{p.Addr}, addrs...)
				break
			}
		}
		addrs = append(addrs, knownEdges[0])
	}
	doors := c.Link.doors(c.Front, false)
	for _, addr := range addrs[:min(2, len(addrs))] {
		for _, d := range doors[:min(2, len(doors))] {
			out = append(out, Pick{Config: c.Key, Name: c.Name, Addr: addr, Setup: d})
		}
	}
	return
}

// route turns a remembered pick into something to dial, with the domain's current key when the setup hides the name.
func (a *App) route(ctx context.Context, p Pick) (Route, bool) {
	a.mu.Lock()
	c, plain := a.config(p.Config), a.plain
	a.mu.Unlock()
	if c == nil {
		return Route{}, false
	}
	r := Route{Link: c.Link, Front: c.Front, Addr: p.Addr, Setup: p.Setup}
	if p.Setup.Name == NameECH && plain != nil {
		r.ECH = echKey(ctx, plain.Dial, c.Link.domain())
	}
	return r, true
}

// firstAnswering knocks on several routes at once and takes the best-ranked one that answers soon.
func (a *App) firstAnswering(ctx context.Context, picks []Pick) (p Pick, ok bool) {
	defer func(t0 time.Time) {
		if ok {
			note("of %d known routes %s answers, after %.1f s", len(picks), a.words(p), time.Since(t0).Seconds())
		} else if ctx.Err() == nil && len(picks) > 0 {
			note("of %d known routes none answers in %.1f s", len(picks), time.Since(t0).Seconds())
		}
	}(time.Now())
	a.mu.Lock()
	iface, cut := a.line.Iface, a.reach != ReachWorld
	a.mu.Unlock()
	// Name lookups come last: on a bad day they may answer sooner than a config that carries a hundred times as much.
	picks = slices.Clone(picks)
	slices.SortStableFunc(picks, func(p, q Pick) int { return b2i(a.lastly(p)) - b2i(a.lastly(q)) })
	answers := make(chan int, len(picks))
	for i, p := range picks {
		go func() {
			if r, ok := a.route(ctx, p); ok && knockOnce(ctx, r, iface, cut) {
				answers <- i
			} else {
				answers <- -1
			}
		}()
	}
	best := -1
	var grace <-chan time.Time
	for range picks {
		select {
		case i := <-answers:
			if i >= 0 && (best < 0 || i < best) {
				if best < 0 || a.lastly(picks[best]) && !a.lastly(picks[i]) {
					grace = time.After(map[bool]time.Duration{true: 4 * time.Second, false: 700 * time.Millisecond}[a.lastly(picks[i])])
				}
				best = i
			}
			if best == 0 {
				return picks[0], true
			}
		case <-grace:
			return picks[best], true
		case <-ctx.Done():
			return Pick{}, false
		}
	}
	if best < 0 {
		return Pick{}, false
	}
	return picks[best], true
}

// lastly says whether a route is the last resort: it runs inside name lookups, on a line that reaches the world. Where that is cut off, such
// a route is as good as the few others, or better, and what was measured decides.
func (a *App) lastly(p Pick) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.config(p.Config)
	return c != nil && c.Link.zone != "" && a.reach == ReachWorld
}

// knockOnce asks for a page over a route. On a line that is cut off it has to carry a little more than that, see prove.
func knockOnce(ctx context.Context, r Route, iface string, cut bool) bool {
	t, err := OpenTunnel(r, iface)
	if err != nil {
		return false
	}
	defer t.Close()
	knock, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	_, err = get204(knock, browser(t.Dial, true, 6*time.Second))
	return err == nil && (!cut || loads(ctx, t.Dial, 7*time.Second))
}

// explain finds out why nothing gets through, in words a person can use.
func (a *App) explain(ctx context.Context) *Note {
	a.mu.Lock()
	plain, name := a.plain, a.id.Name
	configs, part := a.chosen()
	a.mu.Unlock()
	seen, down := map[string]bool{}, 0
	for _, c := range configs {
		d := c.Link.domain()
		if !c.Front || plain == nil || seen[d] || len(seen) >= 4 {
			continue
		}
		seen[d] = true
		switch siteState(ctx, plain.Dial, knownEdges[0], d) {
		case "blocked":
			n := &Note{Kind: "warn", Text: "Cloudflare has shut the domain " + d + ". Its configs need a new domain."}
			if part {
				n.Label, n.Do = "Try all", "all"
			}
			return n
		case "down":
			down++
		}
	}
	if down > 0 && !part {
		return &Note{Kind: "warn", Text: "Your server doesn’t answer. The line itself is fine.", Label: "Try again", Do: "retry"}
	}
	return noneOf(part, "gets through on "+name, "retry")
}

// health asks for a page through the running connection. When that stops working it moves to the next good route; when
// it gets much slower than it was, the best routes are tested again beside it.
func (a *App) health(ctx context.Context, c *conn) time.Duration {
	if c.helper != nil {
		fetchNotes()
	}
	took, err := c.page(ctx, 7*time.Second)
	for i := 0; err != nil && i < 2 && ctx.Err() == nil; i++ {
		note("no page through the running route, %.0f s after the last one: %v", time.Since(c.watch.good).Seconds(), why(err))
		pause(ctx, time.Second)
		if took, err = c.page(ctx, 5*time.Second); err == nil {
			note("a page after all, at try %d", i+2)
		}
	}
	if ctx.Err() != nil {
		return 0
	}
	a.mu.Lock()
	now, shown := a.now, a.phase == On
	due := time.Since(a.rechecks) > recheckPause
	a.mu.Unlock()
	if err == nil {
		if c.watch.page(took); c.spec.Whole {
			a.mu.Lock()
			root := a.root
			a.mu.Unlock()
			c.watch.programs(root, c.spec)
		}
		if !shown { // switched off and on again before anything was taken down
			a.set(func() {
				if a.want {
					a.phase = On
				}
			})
		}
		if c.recent = append(c.recent, took.Seconds()); len(c.recent) > 6 {
			c.recent = c.recent[1:]
		}
		if len(c.recent) == 6 && now != nil && now.M.Open > 0 && median(c.recent) > max(1.2, 4*now.M.Open) && due && a.mayMove(c.key) {
			note("pages take %.2f s, %.2f when it was measured: the best routes are tested again", median(c.recent), now.M.Open)
			c.recent = nil
			a.set(func() { a.rechecks = time.Now() })
			a.search(true, false)
		} else if c.spec.narrow() && a.mayMove(c.key) {
			a.mu.Lock()
			open := a.reach == ReachWorld
			a.mu.Unlock()
			n, _ := a.store.network(c.key)
			if last := min(time.Since(n.Checked), time.Since(c.sought)); last > narrowPause || open && !c.open && last > time.Minute {
				note("the connection runs inside name lookups: is there anything better by now?")
				c.sought = time.Now()
				a.search(false, false)
			}
			c.open = open
		}
		return healthEvery
	}

	note("no page through the running route at the third try either, %.0f s after the last one: %v", time.Since(c.watch.good).Seconds(), why(err))
	if a.astray(ctx, c) {
		return 0
	}
	if a.mayMove(c.key) && now != nil {
		n, _ := a.store.network(c.key)
		next := slices.DeleteFunc(slices.Clone(n.Picks), func(p Pick) bool {
			return a.has(p.Config) == nil || p.Config == now.Config && p.Addr == now.Addr
		})
		// After sleep only the old connections are dead, so the route in use may try once more on new ones. If that does
		// not last, it is left.
		if time.Since(c.again) > 10*time.Minute {
			c.again = time.Now().Round(0) // by the clock on the wall, which goes on during sleep
			next = append([]Pick{*now}, next...)
		}
		if p, ok := a.firstAnswering(ctx, next[:min(5, len(next))]); ok && a.bring(ctx, c, p) == nil {
			if now.Config != p.Config {
				a.set(func() { a.note = &Note{Kind: "good", Text: now.Name + " stopped answering. Now on " + p.Name + "."} })
			}
			return healthEvery
		}
	}
	if ctx.Err() != nil {
		return 0
	}
	return a.establish(ctx, c)
}

// mayMove says whether the app may change the config by itself on a network.
func (a *App) mayMove(key string) bool {
	auto := true
	a.store.read(func(d *data) { auto = !d.Stay })
	n, _ := a.store.network(key)
	return auto && a.has(n.Pinned) == nil
}

// improve moves a running connection to the winner of a search when that is clearly better than what is in use, or when
// what is in use did not pass.
func (a *App) improve(ctx context.Context, c *conn, o *offer) {
	a.mu.Lock()
	now, picks := a.now, o.picks
	a.mu.Unlock()
	if now == nil || len(picks) == 0 || !a.mayMove(c.key) || a.has(picks[0].Config) == nil {
		return
	}
	best, score, known := picks[0], math.Inf(1), picks
	if a.lastly(best) && !a.lastly(*now) { // should the one in use really be dead, health sees that soon enough
		return
	}
	if o.left[now.Config] { // connected while the search ran, with a config it did not look at: that has not failed
		n, _ := a.store.network(c.key)
		known = n.Picks
	}
	for _, p := range known {
		if p.same(*now) && time.Since(p.When) < freshFor {
			score = p.M.Score()
		}
	}
	if a.lastly(*now) && !a.lastly(best) {
		score = math.Inf(1) // anything is better, whatever was measured
	}
	if best.same(*now) || best.M.Score() > 0.85*score {
		if o.along == now.Config || o.asked && o.left[now.Config] {
			a.set(func() { a.note = stays(*now, picks) })
		}
		return
	}
	note("the search has something better, score %.1f against %.1f", best.M.Score(), score)
	if err := a.bring(ctx, c, best); err != nil {
		if ctx.Err() == nil && a.bring(ctx, c, *now) != nil && ctx.Err() == nil {
			a.remake(func() {})
		}
		return
	}
	text := "Moved to " + best.Name + "."
	if now.Config == best.Config {
		text = "Found a better way for " + best.Name + "."
	}
	said := &Note{Kind: "good", Text: text + gain(now.M, best.M)}
	if o.along == best.Config { // only a better way for the one in use: the person asked about the others
		said = stays(best, picks)
	}
	a.set(func() { a.note = said })
}

// stays says what came of a search among configs the person chose, when the one in use, which was not among them, is still the
// best.
func stays(now Pick, picks []Pick) *Note {
	for _, p := range picks {
		if p.Config != now.Config {
			return &Note{Text: fmt.Sprintf("%s is the best of them, but not clearly faster than %s.", p.Name, now.Name), Label: "Use it", Do: "use", Key: p.Config}
		}
	}
	return noneOf(true, "got through in this search", "")
}

// gain names what got better by the most.
func gain(old, new Measure) string {
	if old.Down <= 0 || old.Up <= 0 || old.Open <= 0 || new.Open <= 0 {
		return ""
	}
	down, up, open := new.Down/old.Down, new.Up/old.Up, old.Open/new.Open
	switch best := max(down, up, open); {
	case best < 1.15:
		return ""
	case best == down:
		return fmt.Sprintf(" %.0f Mbit/s, before %.0f.", new.Down, old.Down)
	case best == open:
		return fmt.Sprintf(" Pages open in %.1f s, before %.1f.", new.Open, old.Open)
	}
	return fmt.Sprintf(" Uploads %.0f Mbit/s, before %.0f.", new.Up, old.Up)
}

// ---- the tunnel itself ----

// bring puts the connection on a route: by exchanging the route of a running one, or by starting it.
func (a *App) bring(ctx context.Context, c *conn, p Pick) error {
	t0 := time.Now()
	r, ok := a.route(ctx, p)
	if !ok {
		return errors.New("this config is gone")
	}
	a.mu.Lock()
	line, declined, near := a.line, a.declined, slices.Clone(a.ownDNS)
	a.mu.Unlock()
	s := Spec{Link: r.Link.Raw, Front: r.Front, Addr: r.addr(), Setup: r.Setup, ECH: r.ECH, Iface: line.Iface}
	choice, last := "", 0
	var tunnels []Extra
	a.store.read(func(d *data) {
		s.Whole, s.IranDirect, choice, last = d.mode() == ModeVPN && !declined, d.IranDirect, d.DNS, d.Port
		if d.mode() == ModeProxy {
			door := d.door().at(line)
			s.Door = &door
		}
		s.RestDirect, tunnels = d.RestDirect, slices.Clone(d.Tunnels)
		for _, r := range d.Rules {
			if slices.Contains(extraWays, r.Way) && !slices.ContainsFunc(tunnels, func(t Extra) bool { return t.Way == r.Way }) {
				continue
			}
			if r, err := r.tidied(); err == nil { // the file may be another version's: a rule less is better than no connection
				r.Title = ""
				s.Rules = append(s.Rules, r)
			}
		}
	})
	if s.Whole {
		s.DNS = nameServers(ctx, choice, line)
		if slices.ContainsFunc(s.Rules, func(r Rule) bool { return r.Kind == RuleSite && r.Way == WayDirect }) {
			near = slices.DeleteFunc(near, func(d string) bool { return publicDNS[d] != "" }) // see there
			s.LineDNS = near[:min(2, len(near))]
		}
	}
	c.arrange(tunnels)
	if c.up {
		s.Extra = c.extras()
		s.Port, s.Own, s.OwnKey = c.spec.Port, c.spec.Own, c.spec.OwnKey
		err := errors.New("more than the route changes")
		if s.sameFrame(c.spec) {
			if err = c.swap(ctx, s); err == nil {
				note("on %s: route exchanged in %.1f s", a.words(p), time.Since(t0).Seconds())
				for _, way := range c.order() { // those that borrow it move along. Where that fails tend sees it and tries again
					if x := c.sides[way]; x.lent {
						if err := c.turn(ctx, x, s.main(way, x.exit.Own)); err != nil {
							note("%s: could not follow the main tunnel: %v", way, err)
						}
					}
				}
				a.settle(c, p)
				return nil
			}
			err = fmt.Errorf("exchanging the route: %w", err)
		}
		if err := c.ended(ctx); err != nil {
			return err
		}
		note("the connection is made anew for %s (%v)", a.words(p), err)
		a.set(func() { a.phase = Connecting }) // nothing is covered for a moment
	}
	c.down()
	if s.Door != nil {
		if err := s.Door.free(); err != nil {
			return err
		}
		s.Port = s.Door.Port
	} else if s.Port = freePort(last); s.Port != last {
		a.store.change(func(d *data) { d.Port = s.Port })
	}
	if s.Own, s.OwnKey = anyPort(s.Port), ownKey; s.Own == 0 && s.Door != nil {
		return errors.New("there is no free port on this computer")
	}
	taken := []int{s.Port, s.Own}
	for _, way := range c.order() {
		x := c.sides[way]
		x.exit.Own = anyPort(taken...)
		if taken = append(taken, x.exit.Own); x.lent {
			x.exit = s.main(way, x.exit.Own)
		}
	}
	s.Extra = c.extras()
	if err := a.start(ctx, c, &s); err != nil {
		note("%s did not start: %v", a.words(p), err)
		c.down()
		return err
	}
	c.spec, c.up = s, true
	if err := c.verify(ctx); err != nil {
		note("%s started but %v", a.words(p), err)
		c.down()
		return err
	}
	note("on %s: up in %.1f s, covers %s, local port %d, %d name servers of the person's own choice, %d rules, the rest direct %v, %d extra tunnels",
		a.words(p), time.Since(t0).Seconds(), s.covers(), s.Port, len(s.DNS), len(s.Rules), s.RestDirect, len(s.Extra))
	a.settle(c, p)
	return nil
}

func (a *App) settle(c *conn, p Pick) {
	c.recent, c.fails, c.hurried = nil, 0, false
	if c.watch != nil {
		c.watch.end()
	}
	c.watch = &watch{good: time.Now()}
	on := false
	a.set(func() {
		if on = a.want; !on {
			return // turned off in the last moment; the next step takes it down
		}
		if a.phase != On || a.now == nil || a.now.Config != p.Config { // on a better way for the same config what was known stays until there is an answer
			a.there, a.leak = nil, nil
		}
		a.now, a.phase, a.note, a.port = &p, On, a.hello, c.spec.ownPort() // connecting has cleared what the window said before
		a.hello = nil
		a.covers = c.spec.covers()
		a.now = a.standing()
		if a.config(p.Config) == nil { // removed while it came up
			a.redo++
			ring(a.wake)
		}
	})
	if on {
		a.lookOutside(c.spec)
	}
}

// Rehearsal, set by the development server, connects without changing anything on the computer: only the local port works.
var Rehearsal bool

func (a *App) start(ctx context.Context, c *conn, s *Spec) error {
	if Rehearsal {
		s.Whole, s.DNS = false, nil
		v, err := StartLive(*s)
		c.live = v
		return err
	}
	if s.Whole {
		h, err := openHelper()
		for t := time.Now(); errors.Is(err, errNoHelper) && helperInstalled() && time.Since(t) < 10*time.Second && ctx.Err() == nil; {
			pause(ctx, 200*time.Millisecond) // it is still starting, with the computer or after a crash
			h, err = openHelper()
		}
		refused := false
		if errors.Is(err, errNoHelper) || errors.Is(err, errOldHelper) {
			if err = installOnce(ctx); err == nil {
				h, err = openHelper()
			} else {
				refused = true
			}
		}
		if err == nil {
			c.helper = h
			if _, err = h.ask(ctx, request{Cmd: "begin"}, 5*time.Second); err == nil { // brings what the helper has written down so far
				_, err = h.ask(ctx, request{Cmd: "start", Spec: s}, 25*time.Second)
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		note("without the helper, browsers only: %v", err)
		// Without the helper the browsers can still be covered. The window says so. The next connection tries again,
		// unless it would only ask the same question.
		s.Whole, s.DNS = false, nil
		if refused {
			a.set(func() { a.declined = true })
		}
	}
	v, err := StartLive(*s)
	if err != nil {
		return err
	}
	c.live = v
	if s.Door == nil {
		c.undo, err = useSystemProxy(s.Port)
	}
	return err
}

// covers is the mode that a connection really has, which without the helper is not the one that was chosen.
func (s Spec) covers() string {
	switch {
	case s.Whole:
		return "whole"
	case s.Door != nil:
		return "proxy"
	}
	return "browsers"
}

// installOnce installs the helper without holding anyone up who stops waiting. The system's question stays on screen
// then; the next attempt joins it instead of asking a second time.
func installOnce(ctx context.Context) error {
	installing.Lock()
	if installing.done == nil {
		done := make(chan struct{})
		installing.done = done
		go func() {
			err := InstallHelper()
			installing.Lock()
			installing.err, installing.done = err, nil
			installing.Unlock()
			close(done)
		}()
	}
	done := installing.done
	installing.Unlock()
	select {
	case <-done:
		installing.Lock()
		defer installing.Unlock()
		return installing.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

var installing struct {
	sync.Mutex
	done chan struct{}
	err  error
}

// exchange has whoever runs the core move one tunnel to the route s has for it, the main one when way is empty.
// Once asked for it is seen through: to stop waiting for the helper closes the channel, and that ends the whole connection.
func (c *conn) exchange(ctx context.Context, s Spec, way string) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	ctx = context.WithoutCancel(ctx)
	switch {
	case c.helper != nil:
		_, err = c.helper.ask(ctx, request{Cmd: "swap", Spec: &s, Way: way}, 10*time.Second)
	case c.live != nil:
		err = c.live.Swap(s, way)
	default:
		err = errors.New("not connected")
	}
	return err
}

func (c *conn) swap(ctx context.Context, s Spec) error {
	err := c.exchange(ctx, s, "")
	if err == nil {
		c.spec = s
		err = c.verify(ctx)
	}
	return err
}

// down ends the connection and puts the system's settings back.
func (c *conn) down() {
	if c.up {
		note("connection taken down")
	}
	if c.watch != nil {
		c.watch.end()
	}
	if c.undo != nil {
		c.undo()
	}
	if c.live != nil {
		c.live.Stop()
	}
	if c.helper != nil {
		c.helper.ask(context.Background(), request{Cmd: "stop"}, 5*time.Second)
		c.helper.close() // the helper stops the tunnel on this as well
	}
	c.undo, c.live, c.helper, c.up = nil, nil, nil, false
}

// verify asks for a page through the running connection.
func (c *conn) verify(ctx context.Context) error {
	if c.until != nil {
		both, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(c.until, cancel)()
		ctx = both
	}
	for range 3 {
		if _, err := c.page(ctx, 6*time.Second); err == nil {
			return nil
		}
		if pause(ctx, 300*time.Millisecond); ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.New("the connection came up but no page answers through it")
}

func (c *conn) page(ctx context.Context, limit time.Duration) (time.Duration, error) {
	return get204(ctx, throughPort(c.spec.ownPort(), limit))
}

func throughPort(port int, limit time.Duration) *http.Client {
	return browser(portDial(port), true, limit)
}

// portDial connects through a local port of the running connection. The far end looks the name up.
func portDial(port int) dialFunc {
	d, _ := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), &proxy.Auth{User: "rah", Password: ownKey}, nil)
	return d.(proxy.ContextDialer).DialContext
}

// freePort keeps the port used last when it is free: programs set up by hand then stay right. The first time that is 21080. Where
// neither is free any other will do, which is what 0 asks for.
func freePort(last int) int {
	for _, p := range []int{first2(last, usualPort), usualPort, 0} {
		if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			defer l.Close()
			return l.Addr().(*net.TCPAddr).Port
		}
	}
	return usualPort
}

// anyPort is a free one besides those, 0 when there is none. Nobody has to know it, so it can be another one each time.
func anyPort(not ...int) int {
	for range 5 {
		if l, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
			l.Close()
			if p := l.Addr().(*net.TCPAddr).Port; !slices.Contains(not, p) {
				return p
			}
		}
	}
	return 0
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
