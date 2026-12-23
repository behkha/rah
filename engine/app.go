package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Phases of the connection, as the window shows them.
const (
	Off        = "off"
	Connecting = "connecting"
	On         = "on"
	NoLine     = "noline" // the computer's own connection gives no answer
	LocalOnly  = "local"  // only addresses inside Iran answer
)

// Note is one message with at most one thing to do about it.
type Note struct {
	Kind   string `json:"kind"` // good, warn
	Text   string `json:"text"`
	Label  string `json:"label,omitempty"`
	Do     string `json:"do,omitempty"`
	Config string `json:"config,omitempty"`
}

const (
	freshFor     = 3 * 24 * time.Hour // results older than this are renewed after connecting
	healthEvery  = 15 * time.Second
	recheckPause = 20 * time.Minute
)

// App connects, finds the best route, watches it and follows the computer from network to network.
type App struct {
	store   *Store
	Changed func() // called after every change; must not block

	mu       sync.Mutex
	want     bool // the person wants to be connected
	phase    string
	line     Line
	haveLine bool
	looked   time.Time
	id       Identity
	reach    Reach
	plain    *Tunnel
	configs  []*Config
	now      *Pick
	note     *Note
	progress *Progress
	stopFind context.CancelFunc
	session  context.Context
	end      context.CancelFunc
	rechecks time.Time
	other    string // the name of another VPN that is on
	ownDNS   []string
	version  int

	op     sync.Mutex // one change of the connection at a time
	up     bool
	spec   Spec
	live   *Live
	helper *helperLink
	undo   func()
}

// NewApp opens the store in dir and puts right what a crash may have left behind.
func NewApp(dir string) (*App, error) {
	s, err := OpenStore(dir)
	if err != nil {
		return nil, err
	}
	a := &App{store: s, phase: Off}
	if port := s.port(); port > 0 {
		clearSystemProxy(port)
	}
	return a, nil
}

func (s *Store) port() (p int) { s.read(func(d *data) { p = d.Port }); return }

// Run follows the computer's connection until ctx ends. autoConnect resumes a connection that was on last time.
func (a *App) Run(ctx context.Context, autoConnect bool) {
	if autoConnect {
		a.store.read(func(d *data) { a.want = d.WasOn })
	}
	for round := 0; ; round++ {
		if round%5 == 0 {
			if o := otherVPN(); o != a.otherNow() {
				a.set(func() { a.other = o })
			}
			if a.isOn() {
				go a.refreshSubs(ctx)
			}
		}
		line, err := CurrentLine()
		a.mu.Lock()
		changed := err == nil && (!a.haveLine || !line.Same(a.line))
		lost := err != nil && (a.haveLine || a.looked.IsZero())
		again := err == nil && !changed && a.reach != ReachWorld && time.Since(a.looked) > 6*time.Second
		a.mu.Unlock()
		switch {
		case lost:
			a.set(func() {
				a.haveLine, a.reach, a.looked = false, ReachNone, time.Now()
				a.phase = NoLine
			})
		case changed || again:
			a.arrive(ctx, line, changed)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (a *App) set(f func()) {
	a.mu.Lock()
	f()
	a.version++
	a.mu.Unlock()
	if a.Changed != nil {
		a.Changed()
	}
}

// arrive takes in a new or recovered line: who is the operator, how far does it reach, and what is known about it.
func (a *App) arrive(ctx context.Context, line Line, changed bool) {
	a.mu.Lock()
	a.line, a.haveLine, a.looked = line, true, time.Now()
	if changed || a.plain == nil {
		if a.plain != nil {
			go a.plain.Close()
		}
		a.plain, _ = plainWay(line)
	}
	a.mu.Unlock()
	id, reach := line.Look(ctx)
	fresh, own := false, ownNameServers(line)
	a.set(func() {
		a.ownDNS = own
		fresh = reach == ReachWorld && (changed || a.reach != ReachWorld || a.id.Key != id.Key)
		if a.reach = reach; reach == ReachWorld {
			if a.id.Key != id.Key {
				a.now = nil
			}
			a.id = id
		}
		switch {
		case reach == ReachNone:
			a.phase = NoLine
		case reach == ReachLocal:
			a.phase = LocalOnly
		case a.phase == NoLine || a.phase == LocalOnly:
			if a.phase = Off; a.want {
				a.phase = Connecting
			}
		}
	})
	if reach != ReachWorld {
		return
	}
	a.store.change(func(d *data) {
		d.LastKey = id.Key
		if n := d.Networks[id.Key]; n == nil {
			d.Networks[id.Key] = &Network{Key: id.Key, Name: id.Name, Color: id.Color}
		}
	})
	a.reload(ctx)
	if fresh && a.wanted() {
		go a.connect()
	}
}

func (a *App) otherNow() string { a.mu.Lock(); defer a.mu.Unlock(); return a.other }

func (a *App) isOn() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.phase == On }

func (a *App) wanted() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.want }

// reload groups the stored links into configs, looking up server names on the current line.
func (a *App) reload(ctx context.Context) {
	a.mu.Lock()
	var plain dialFunc
	if a.plain != nil && a.reach == ReachWorld {
		plain = a.plain.Dial
	}
	a.mu.Unlock()
	known := map[string]string{}
	a.store.read(func(d *data) {
		for k, v := range d.Resolved {
			known[k] = v
		}
	})
	configs := gather(ctx, a.store.configs(), plain, known)
	a.store.change(func(d *data) {
		for _, c := range configs {
			if !c.Front && !isIP(c.Link.Address) && len(c.Addrs) > 0 {
				d.Resolved[c.Link.Address] = c.Addrs[0]
			}
		}
	})
	a.set(func() { a.configs = configs; a.now = a.standing() })
}

// standing is what the window shows for this network: the running route, else the best remembered one. Call with mu held.
func (a *App) standing() *Pick {
	n, _ := a.store.network(a.id.Key)
	if a.now != nil && a.phase == On {
		for _, p := range n.Picks {
			if p.Config == a.now.Config && p.Addr == a.now.Addr && p.Setup == a.now.Setup {
				return &p
			}
		}
		return a.now
	}
	for _, p := range n.Picks {
		if (n.Pinned == "" || n.Pinned == p.Config) && a.config(p.Config) != nil {
			return &p
		}
	}
	return nil
}

func (a *App) config(key string) *Config {
	for _, c := range a.configs {
		if c.Key == key {
			return c
		}
	}
	return nil
}

// ---- connecting ----

// Connect turns the connection on and keeps it on, on whatever network the computer is.
func (a *App) Connect() {
	a.set(func() {
		a.want, a.note = true, nil
		if a.phase == Off {
			a.phase = Connecting
		}
		if a.end != nil {
			a.end()
		}
	})
	a.store.change(func(d *data) { d.WasOn = true })
	go a.connect()
}

// Disconnect turns it off and returns when the system's settings are back as they were.
func (a *App) Disconnect() {
	a.store.change(func(d *data) { d.WasOn = false })
	a.turnOff()
}

func (a *App) turnOff() {
	a.set(func() {
		a.want = false
		if a.end != nil {
			a.end()
		}
		if a.stopFind != nil {
			a.stopFind()
		}
	})
	a.op.Lock()
	defer a.op.Unlock()
	a.takeDown()
	a.set(func() {
		if a.phase == On || a.phase == Connecting {
			a.phase = Off
		}
		a.note = nil
		a.now = a.standing()
	})
}

// Close is for quitting: the connection ends, but it is remembered as on, so the next start resumes it.
func (a *App) Close() { a.turnOff() }

func (a *App) connect() {
	a.op.Lock()
	defer a.op.Unlock()
	a.mu.Lock()
	if a.end != nil {
		a.end()
	}
	ctx, end := context.WithCancel(context.Background())
	a.session, a.end = ctx, end
	reach, id, want, configs := a.reach, a.id, a.want, a.configs
	a.mu.Unlock()
	if !want || reach != ReachWorld {
		return // Run calls again when the line is there
	}
	if len(configs) == 0 {
		a.fail(&Note{Kind: "warn", Text: "There are no configs yet.", Label: "Add configs", Do: "add"}, false)
		return
	}
	a.set(func() { a.phase = Connecting })

	n, _ := a.store.network(id.Key)
	picks := slices.DeleteFunc(slices.Clone(n.Picks), func(p Pick) bool { return a.config(p.Config) == nil })
	if n.Pinned != "" {
		if c := a.config(n.Pinned); c != nil {
			picks = slices.DeleteFunc(picks, func(p Pick) bool { return p.Config != n.Pinned })
			if len(picks) == 0 {
				picks = a.guesses(c)
			}
		}
	}
	p, ok := a.firstAnswering(ctx, picks[:min(4, len(picks))])
	if !ok && ctx.Err() == nil {
		if n.Pinned != "" {
			c := a.config(n.Pinned)
			a.fail(&Note{Kind: "warn", Text: c.Name + " doesn’t get through here.", Label: "Use the best one", Do: "best"}, false)
			return
		}
		p, ok = a.firstFromSearch(ctx)
	}
	if ctx.Err() != nil {
		return
	}
	if !ok {
		a.fail(a.explain(ctx), true)
		return
	}
	if err := a.bring(p); err != nil {
		if ctx.Err() == nil {
			a.fail(&Note{Kind: "warn", Text: capital(err.Error()) + ".", Label: "Try again", Do: "connect"}, false)
		}
		return
	}
	go a.watchHealth(ctx)
	if len(n.Picks) > 0 && time.Since(n.Checked) > freshFor && n.Pinned == "" {
		go a.find(ctx, nil)
	}
}

// fail ends an attempt with a reason. With retry the app tries again by itself in a minute.
func (a *App) fail(n *Note, retry bool) {
	a.takeDown()
	a.set(func() {
		a.want, a.note = retry, n
		if a.phase == Connecting || a.phase == On {
			a.phase = Off
		}
	})
	if ctx := a.session; retry {
		time.AfterFunc(time.Minute, func() {
			if ctx.Err() == nil && a.wanted() {
				a.connect()
			}
		})
	}
}

// guesses are untested routes for a config, likeliest first.
func (a *App) guesses(c *Config) (out []Pick) {
	addrs := c.Addrs
	if c.Front {
		a.mu.Lock()
		if n, ok := a.store.network(a.id.Key); ok {
			for _, p := range n.Picks {
				if isCloudflare(p.Addr) {
					addrs = append([]string{p.Addr}, addrs...)
					break
				}
			}
		}
		a.mu.Unlock()
		addrs = append(slices.Clone(addrs), knownEdges[0])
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

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// firstAnswering knocks on several routes at once and takes the best-ranked one that answers soon.
func (a *App) firstAnswering(ctx context.Context, picks []Pick) (Pick, bool) {
	a.mu.Lock()
	iface := a.line.Iface
	a.mu.Unlock()
	answers := make(chan int, len(picks))
	for i, p := range picks {
		go func() {
			if r, ok := a.route(ctx, p); ok && knockOnce(ctx, r, iface) {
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
				best = i
			}
			if best == 0 {
				return picks[0], true
			}
			if best > 0 && grace == nil {
				grace = time.After(700 * time.Millisecond)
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

func (a *App) configLocked(key string) *Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config(key)
}

func knockOnce(ctx context.Context, r Route, iface string) bool {
	t, err := OpenTunnel(r, iface)
	if err != nil {
		return false
	}
	defer t.Close()
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	_, err = get204(ctx, httpClient(t.Dial, true, 6*time.Second))
	return err == nil
}

// firstFromSearch starts a full search and returns the first route that lets a page through. The search goes on.
func (a *App) firstFromSearch(ctx context.Context) (Pick, bool) {
	found := make(chan Pick, 1)
	over := make(chan struct{})
	go func() {
		defer close(over)
		a.find(ctx, func(r Route) {
			for _, c := range a.configsNow() {
				if c.Link == r.Link {
					found <- Pick{Config: c.Key, Name: c.Name, Addr: r.addr(), Setup: r.Setup}
					return
				}
			}
		})
	}()
	select {
	case p := <-found:
		return p, true
	case <-over:
		select {
		case p := <-found:
			return p, true
		default:
			return Pick{}, false
		}
	case <-ctx.Done():
		return Pick{}, false
	}
}

func (a *App) configsNow() []*Config { a.mu.Lock(); defer a.mu.Unlock(); return a.configs }

// explain finds out why nothing gets through, in words a person can use.
func (a *App) explain(ctx context.Context) *Note {
	a.mu.Lock()
	plain, configs, name := a.plain, a.configs, a.id.Name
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
			return &Note{Kind: "warn", Text: "Cloudflare has shut the domain " + d + ". Its configs need a new domain."}
		case "down":
			down++
		}
	}
	if down > 0 {
		return &Note{Kind: "warn", Text: "Your server doesn’t answer. The line itself is fine.", Label: "Try again", Do: "connect"}
	}
	return &Note{Kind: "warn", Text: "None of your configs gets through on " + name + ".", Label: "Try again", Do: "connect"}
}

// ---- the running connection. All of these are called with op held. ----

// bring puts the connection on a route: by exchanging the route of a running one, or by starting it.
func (a *App) bring(p Pick) error {
	r, ok := a.route(context.Background(), p)
	if !ok {
		return errors.New("this config is gone")
	}
	a.mu.Lock()
	iface := a.line.Iface
	a.mu.Unlock()
	line := a.line
	var browsers, iran bool
	port, dns := 0, ""
	a.store.read(func(d *data) { browsers, iran, port, dns = d.Browsers, d.IranDirect, d.Port, d.DNS })
	spec := Spec{Link: r.Link.Raw, Front: r.Front, Addr: r.addr(), Setup: r.Setup, ECH: r.ECH, Iface: iface, Whole: !browsers, IranDirect: iran}
	spec.DNS = nameServers(context.Background(), dns, line)
	if a.up {
		spec.Port = a.spec.Port
		spec.Whole = a.spec.Whole
	}
	if a.up && spec.sameFrame(a.spec) {
		if err := a.swap(spec); err == nil {
			a.settle(p)
			return nil
		}
	}
	a.takeDown()
	if spec.Port = freePort(port); spec.Port != port {
		a.store.change(func(d *data) { d.Port = spec.Port })
	}
	if err := a.start(&spec); err != nil {
		a.takeDown()
		return err
	}
	a.spec, a.up = spec, true
	if err := a.verify(); err != nil {
		a.takeDown()
		return err
	}
	a.settle(p)
	return nil
}

func (a *App) settle(p Pick) {
	a.set(func() {
		a.now, a.phase = &p, On
		a.now = a.standing()
	})
}

func (a *App) start(spec *Spec) error {
	if spec.Whole {
		h, err := openHelper()
		if errors.Is(err, errNoHelper) {
			if err = InstallHelper(); err == nil {
				h, err = openHelper()
			}
		}
		if err == nil {
			if _, err = h.ask(request{Cmd: "start", Spec: spec}, 25*time.Second); err == nil {
				a.helper = h
				return nil
			}
			h.close()
			return err
		}
		// Without the permission the browsers can still be covered.
		spec.Whole = false
		a.set(func() {
			a.note = &Note{Kind: "warn", Text: "Only browsers and similar apps are covered.", Label: "Cover everything", Do: "whole"}
		})
	}
	v, err := StartLive(*spec)
	if err != nil {
		return err
	}
	undo, err := useSystemProxy(spec.Port)
	if err != nil {
		v.Stop()
		return err
	}
	a.live, a.undo = v, undo
	return nil
}

func (a *App) swap(spec Spec) error {
	var err error
	if a.helper != nil {
		_, err = a.helper.ask(request{Cmd: "swap", Spec: &spec}, 10*time.Second)
	} else if a.live != nil {
		err = a.live.Swap(spec)
	} else {
		err = errors.New("not connected")
	}
	if err == nil {
		a.spec = spec
		err = a.verify()
	}
	return err
}

func (a *App) takeDown() {
	if a.undo != nil {
		a.undo()
	}
	if a.live != nil {
		a.live.Stop()
	}
	if a.helper != nil {
		a.helper.ask(request{Cmd: "stop"}, 10*time.Second)
		a.helper.close()
	}
	a.undo, a.live, a.helper, a.up = nil, nil, nil, false
}

// verify asks for a page through the running connection.
func (a *App) verify() error {
	var err error
	for range 3 {
		if _, err = a.throughLocal(6 * time.Second); err == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return errors.New("the connection came up but no page answers through it")
}

func (a *App) throughLocal(limit time.Duration) (time.Duration, error) {
	u := &url.URL{Scheme: "socks5", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(a.spec.Port))}
	c := &http.Client{Timeout: limit, Transport: &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true}}
	return get204(context.Background(), c)
}

// freePort keeps the port used last when it is free: programs set up by hand then stay right.
func freePort(last int) int {
	for _, p := range []int{last, 21080, 0} {
		if p == 0 && last == 0 {
			p = 21080
		}
		if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			defer l.Close()
			return l.Addr().(*net.TCPAddr).Port
		}
	}
	return 21080
}

// ---- watching ----

// watchHealth asks for a page every few seconds. When that stops working it moves to the next good route; when it
// gets much slower than it was, it tests the best ones again.
func (a *App) watchHealth(ctx context.Context) {
	var recent []float64
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(healthEvery):
		}
		d, err := a.throughLocal(7 * time.Second)
		for i := 0; err != nil && i < 2 && ctx.Err() == nil; i++ {
			time.Sleep(time.Second)
			d, err = a.throughLocal(5 * time.Second)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.mu.Lock()
			line := a.line
			a.mu.Unlock()
			if cur, e := CurrentLine(); e != nil || !cur.Same(line) {
				continue // the computer is moving; Run takes care of it
			}
			if _, reach := line.Look(ctx); reach != ReachWorld {
				a.set(func() {
					a.reach, a.looked = reach, time.Now()
					a.phase = map[Reach]string{ReachNone: NoLine, ReachLocal: LocalOnly}[reach]
				})
				return // Run reconnects when the line is back
			}
			a.leave(ctx)
			return
		}
		if recent = append(recent, d.Seconds()); len(recent) > 6 {
			recent = recent[1:]
		}
		a.mu.Lock()
		usual := 0.0
		if a.now != nil {
			usual = a.now.M.Open
		}
		due := time.Since(a.rechecks) > recheckPause && a.progress == nil
		a.mu.Unlock()
		if len(recent) == 6 && usual > 0 && median(recent) > max(1.2, 4*usual) && due && a.mayMove() {
			recent = nil
			a.recheck(ctx, "")
		}
	}
}

// mayMove says whether the app may change the config by itself.
func (a *App) mayMove() bool {
	auto := true
	a.store.read(func(d *data) { auto = !d.Stay })
	a.mu.Lock()
	key := a.id.Key
	a.mu.Unlock()
	n, _ := a.store.network(key)
	return auto && n.Pinned == ""
}

// leave moves away from a route that stopped answering.
func (a *App) leave(ctx context.Context) {
	a.mu.Lock()
	old, key := a.now, a.id.Key
	a.mu.Unlock()
	n, _ := a.store.network(key)
	if !a.mayMove() {
		go a.connect() // the same config again, from the start
		return
	}
	picks := slices.DeleteFunc(slices.Clone(n.Picks), func(p Pick) bool {
		return a.configLocked(p.Config) == nil || old != nil && p.Config == old.Config && p.Addr == old.Addr
	})
	p, ok := a.firstAnswering(ctx, picks[:min(5, len(picks))])
	if !ok {
		go a.connect()
		return
	}
	a.op.Lock()
	defer a.op.Unlock()
	if ctx.Err() != nil {
		return
	}
	if err := a.bring(p); err != nil {
		go a.connect()
		return
	}
	if old != nil && old.Config != p.Config {
		a.set(func() { a.note = &Note{Kind: "good", Text: old.Name + " stopped answering. Now on " + p.Name + "."} })
	}
	go a.watchHealth(ctx)
}

// ---- finding ----

// Find starts a full search. Stop ends it.
func (a *App) Find() {
	a.mu.Lock()
	ctx := a.session
	a.mu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	a.set(func() { a.note = nil })
	go a.find(ctx, nil)
}

// StopFind ends a running search. What it had measured so far is dropped, the earlier results stay.
func (a *App) StopFind() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopFind != nil {
		a.stopFind()
	}
}

// Phone lines are usually paid by volume.
var byVolume = map[string]bool{"as44244": true, "as197207": true, "as57218": true}

func (a *App) begin(ctx context.Context) (context.Context, *search, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopFind != nil || a.reach != ReachWorld || a.plain == nil || len(a.configs) == 0 {
		return ctx, nil, false
	}
	ctx, a.stopFind = context.WithCancel(ctx)
	n, _ := a.store.network(a.id.Key)
	s := newSearch(a.line, a.plain.Dial, a.configs, n, a.line.Kind == "mobile" || byVolume[a.id.Key])
	s.report = func(p Progress) { a.set(func() { a.progress = &p }) }
	return ctx, s, true
}

func (a *App) finish() {
	a.set(func() {
		if a.stopFind != nil {
			a.stopFind()
		}
		a.stopFind, a.progress = nil, nil
		a.now = a.standing()
	})
}

func (a *App) find(ctx context.Context, first func(Route)) {
	ctx, s, ok := a.begin(ctx)
	if !ok {
		return
	}
	s.onFirst = first
	a.mu.Lock()
	id, before := a.id, a.now
	a.mu.Unlock()
	picks, dead, err := s.run(ctx)
	if err != nil {
		a.finish()
		if errors.Is(err, errNothingPasses) && first == nil {
			a.set(func() { a.note = a.explainLater() })
		}
		return
	}
	a.store.change(func(d *data) {
		n := d.Networks[id.Key]
		if n == nil {
			n = &Network{Key: id.Key, Name: id.Name, Color: id.Color}
			d.Networks[id.Key] = n
		}
		n.Picks, n.Dead, n.Checked = picks, dead, time.Now()
	})
	a.finish()
	a.improve(ctx, picks, before)
}

func (a *App) explainLater() *Note {
	return &Note{Kind: "warn", Text: "None of your configs got through in this search.", Label: "Try again", Do: "find"}
}

// recheck races the few best routes again, about half a minute, and moves if another is clearly better.
func (a *App) recheck(ctx context.Context, _ string) {
	a.mu.Lock()
	a.rechecks = time.Now()
	id, before := a.id, a.now
	a.mu.Unlock()
	n, _ := a.store.network(id.Key)
	run, s, ok := a.begin(ctx)
	if !ok || len(n.Picks) == 0 {
		return
	}
	fresh := s.again(run, n.Picks[:min(4, len(n.Picks))])
	if len(fresh) == 0 || run.Err() != nil {
		a.finish()
		if ctx.Err() == nil {
			go a.find(ctx, nil)
		}
		return
	}
	a.store.change(func(d *data) {
		if n := d.Networks[id.Key]; n != nil {
			rest := slices.DeleteFunc(slices.Clone(n.Picks), func(p Pick) bool {
				return slices.ContainsFunc(fresh, func(f Pick) bool { return f.Config == p.Config && f.Addr == p.Addr && f.Setup == p.Setup })
			})
			n.Picks = append(fresh, rest...)
		}
	})
	a.finish()
	a.improve(ctx, fresh, before)
}

// improve moves a running connection to the winner when that is clearly better than what is in use.
func (a *App) improve(ctx context.Context, picks []Pick, before *Pick) {
	a.op.Lock()
	defer a.op.Unlock()
	a.mu.Lock()
	on, now := a.phase == On && a.want, a.now
	a.mu.Unlock()
	if !on || !a.up || ctx.Err() != nil && a.session.Err() != nil || now == nil || !a.mayMove() || len(picks) == 0 {
		return
	}
	best, score := picks[0], math.Inf(1)
	for _, p := range picks {
		if p.Config == now.Config && p.Addr == now.Addr && p.Setup == now.Setup {
			score = p.M.Score()
		}
	}
	if math.IsInf(score, 1) && before != nil && before.M.Tries > 0 {
		score = before.M.Score()
	}
	same := best.Config == now.Config && best.Addr == now.Addr && best.Setup == now.Setup
	if same || best.M.Score() > 0.85*score {
		return
	}
	old := *now
	if err := a.bring(best); err != nil {
		a.bring(old)
		return
	}
	text := "Moved to " + best.Name + "."
	if old.Config == best.Config {
		text = "Found a faster way for " + best.Name + "."
	}
	if old.M.Down > 0 {
		text = fmt.Sprintf("%s %.0f Mbit/s, before %.0f.", text, best.M.Down, old.M.Down)
	}
	a.set(func() { a.note = &Note{Kind: "good", Text: text} })
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
