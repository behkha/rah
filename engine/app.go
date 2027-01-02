package engine

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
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
	Kind  string `json:"kind"` // good, warn, or neither
	Text  string `json:"text"`
	Label string `json:"label,omitempty"`
	Do    string `json:"do,omitempty"`
	Key   string `json:"key,omitempty"` // the config it is about
}

// App connects, finds the best route, watches it and follows the computer from network to network.
//
// Three loops share the work. watchLine follows the computer's own connection. keep (keep.go) owns the tunnel: nothing
// else starts, changes or stops it, so there is never more than one change under way. A search (find.go) runs beside
// them and only reports. Everything else writes a wish into the fields below and nudges keep, which drops what it is
// doing and looks again.
type App struct {
	store   *Store
	Changed func() // called after every change; must not block
	// Replaced is called when another version has taken this one's place. It has to end the program, or leaves that to the installer.
	Replaced func()

	wake  chan struct{}       // tells keep to look again
	peek  chan struct{}       // tells watchLine to look now
	gone  chan struct{}       // closed when keep has taken everything down
	load  sync.Mutex          // one reading of the configs at a time
	names map[string][]string // what the last lookup said about their servers, held by load

	mu      sync.Mutex
	root    context.Context
	version int
	halt    context.CancelFunc // ends what keep is doing at the moment

	want     bool // the person wants to be connected
	redo     int  // raised when the running connection has to be made anew
	declined bool // the person said no to the helper; not asked again until they turn the setting on

	line     Line
	haveLine bool
	lineNo   int  // counts the lines seen, so that late results of an old one are recognised
	known    bool // the present line has been looked at
	looked   time.Time
	id       Identity
	reach    Reach
	open     []string // Cloudflare addresses found open on this line, see open.go
	plain    *Tunnel
	ownDNS   []string
	other    string // the name of another VPN that is on

	configs   []*Config
	called    map[string]string
	pings     map[string]pong // what pings on this line found, by config
	pinging   *pinging        // nil when none is under way
	phase     string
	now       *Pick
	covers    string               // what the running connection covers: whole, browsers
	sides     map[string]sideShown // how its extra tunnels do, by way
	ends      map[string]sideEnd   // where those come out
	seen      map[string]Seen      // what the sites on the list see
	seeing    context.CancelFunc   // ends the check of those
	lent      map[string]bool      // those that shall use the main one until they find a way
	port      int                  // its local port for what the app itself asks for
	runs      Spec                 // the connection itself
	there     *Place               // where it comes out, nil while that is not known
	leak      *Leak                // who hears the names meanwhile, nil while that is not known
	outside   context.CancelFunc   // ends the look for those two
	outsideAt time.Time
	note      *Note
	progress  *Progress
	find      *finding
	offer     *offer
	rechecks  time.Time
	subsTry   time.Time
	update    *update
	tongues   []string // what browsers can tell sites about the person's languages
	hello     *Note    // what to tell once at the first start after an update
	before    []string // what shows that the version before this one is still there, see leftBehind
}

// NewApp opens the store in dir. Nothing on the computer is touched before Run.
func NewApp(dir string) (*App, error) {
	s, err := OpenStore(dir)
	if err != nil {
		return nil, err
	}
	journal.path = filepath.Join(dir, "rah.log")
	a := &App{store: s, phase: Off, called: map[string]string{}, pings: map[string]pong{}, ends: map[string]sideEnd{}, seen: map[string]Seen{}, update: &update{}, wake: make(chan struct{}, 1), peek: make(chan struct{}, 1), gone: make(chan struct{})}
	s.read(func(d *data) {
		for _, n := range d.Networks {
			for _, p := range n.Picks { // from an earlier run, under the names of that time
				a.called[p.Name] = p.Config
			}
		}
	})
	a.take(gather(s.configs(), nil, s.resolved()))
	return a, nil
}

// take makes these the configs, and adds what they are called to the names there have been since the start, see unnamed. Call with mu
// held.
func (a *App) take(configs []*Config) {
	a.configs = configs
	for _, c := range configs {
		a.called[c.Name] = c.Key
	}
}

// CleanUp takes back what a copy of the app that was ended by force may have left in the system's settings.
func CleanUp(dir string) error {
	s, err := OpenStore(dir)
	if err != nil {
		return err
	}
	if port := s.port(); port > 0 {
		clearSystemProxy(port)
	}
	return nil
}

// Run works until ctx ends. resume picks up a connection that was on last time.
func (a *App) Run(ctx context.Context, resume bool) {
	note("==== Rah %s starts, %s %s, wants helper %s", Version, runtime.GOOS, runtime.GOARCH, helperVersion)
	catchCrash(filepath.Join(filepath.Dir(a.store.path), "crash.txt"))
	a.store.read(func(d *data) {
		note("settings: mode %s, DNS %s, Iranian sites direct %v, %d rules, the rest direct %v, moves by itself %v, was on %v, %d links",
			d.mode(), first(d.DNS, "automatic"), d.IranDirect, len(d.Rules), d.RestDirect, !d.Stay, d.WasOn, len(d.Links))
	})
	proxy := false // then the person may have set the system's proxy to it by hand
	a.store.read(func(d *data) { proxy = d.mode() == ModeProxy })
	if port := a.store.port(); port > 0 && !Rehearsal && !proxy {
		clearSystemProxy(port) // a crash may have left it behind
	}
	a.set(func() {
		a.root = ctx
		if resume {
			a.store.read(func(d *data) { a.want = d.WasOn })
		}
		a.phase = a.rest()
	})
	go a.findUpdate()
	go func() { l := languages(); a.set(func() { a.tongues = l }) }()
	go a.keep(ctx)
	a.watchLine(ctx)
}

// Wait returns when the connection is down after ctx ended, or when limit is over.
func (a *App) Wait(limit time.Duration) {
	select {
	case <-a.gone:
	case <-time.After(limit):
	}
	a.proven() // who ends like this has not fallen over
}

func (a *App) set(f func()) {
	a.mu.Lock()
	phase, told := a.phase, a.note
	f()
	if a.phase != On && a.outside != nil { // what sites see is only asked about a connection that is up
		a.outside()
		a.outside = nil
	}
	a.version++
	if a.phase != phase {
		note("shows %s, was %s", a.phase, phase)
	}
	if a.note != nil && a.note != told {
		note("says: %s", a.unnamed(a.note.Text))
	}
	a.mu.Unlock()
	if a.Changed != nil {
		a.Changed()
	}
}

func ring(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// nudge makes keep drop what it is doing and look at the wishes again.
func (a *App) nudge() {
	a.mu.Lock()
	if a.halt != nil {
		a.halt()
	}
	a.mu.Unlock()
	ring(a.wake)
}

var errOffline = errors.New("there is no internet at the moment")

// online says whether sites abroad can be asked, on the computer's own line or through the connection. Call with mu held.
func (a *App) online() bool {
	return a.root != nil && a.known && a.haveLine && (a.reach == ReachWorld || a.phase == On)
}

// passable says whether it is worth connecting. Whether a line reaches the world is judged by Cloudflare. Some lines are cut off from
// that and from nearly everything else, and still let single servers through. Call with mu held.
func (a *App) passable() bool {
	return a.root != nil && a.known && a.haveLine && (a.reach == ReachWorld || slices.ContainsFunc(a.configs, (*Config).direct))
}

// rest is the phase to show while there is no connection. Call with mu held.
func (a *App) rest() string {
	switch {
	case !a.known && a.want:
		return Connecting
	case !a.known:
		return Off
	case !a.haveLine || a.reach == ReachNone:
		return NoLine
	case a.reach == ReachLocal:
		return LocalOnly
	}
	return Off
}

// ---- the computer's own connection ----

func (a *App) watchLine(ctx context.Context) {
	for round := 0; ; round++ {
		if round%5 == 0 {
			o := otherVPN()
			a.mu.Lock()
			news := o != a.other
			a.mu.Unlock()
			if news {
				a.set(func() { a.other = o })
			}
			a.refreshSubs()
			a.watchUpdates()
			a.lookAtNames()
		}
		line, err := CurrentLine()
		a.mu.Lock()
		was := a.line
		changed := err == nil && (!a.haveLine || !line.Same(a.line))
		lost := err != nil && (a.haveLine || !a.known)
		again := err == nil && !changed && a.reach != ReachWorld && time.Since(a.looked) > map[bool]time.Duration{true: time.Minute, false: 5 * time.Second}[a.phase == On]
		a.mu.Unlock()
		switch {
		case lost:
			note("line: lost, %v", err)
			a.leaveLine(func() { a.haveLine, a.reach, a.known = false, ReachNone, true })
		case changed:
			note("line: now %s behind %s (%s, %s), before %q behind %q", line.IP, line.Gateway, line.Kind, line.Iface, was.IP, was.Gateway)
			a.leaveLine(func() {
				if a.plain != nil {
					go a.plain.Close()
				}
				if !line.Same(a.line) {
					a.id, a.now, a.open = Identity{}, nil, nil // whose line it is comes out in a moment
				}
				a.line, a.haveLine, a.known = line, true, false
				a.plain, _ = plainWay(line)
			})
			a.lookAt(ctx, line)
		case again:
			a.lookAt(ctx, line)
		}
		before := time.Now().Round(0) // by the clock on the wall, which goes on during sleep
		select {
		case <-ctx.Done():
			return
		case <-a.peek:
			a.mu.Lock()
			a.looked = time.Time{}
			a.mu.Unlock()
		case <-time.After(3 * time.Second):
		}
		if slept := time.Since(before); slept > 30*time.Second {
			note("the computer slept for %s", slept.Round(time.Second))
		}
	}
}

// leaveLine ends everything that belonged to the old line, the attempt under way and the search, and takes in what is
// known about the new one.
func (a *App) leaveLine(f func()) {
	a.set(func() {
		a.lineNo++
		if a.find != nil {
			a.find.end()
		}
		a.progress, a.offer = nil, nil
		a.endPings()
		a.pings = map[string]pong{}
		f()
		a.phase = a.rest()
	})
	a.nudge()
}

// lookAt finds out whose line this is and how far it reaches.
func (a *App) lookAt(ctx context.Context, line Line) {
	a.mu.Lock()
	a.looked = time.Now().Round(0) // by the clock on the wall, which goes on during sleep
	open := a.open
	a.mu.Unlock()
	t0 := time.Now()
	id, reach := line.Look(ctx, open)
	a.mu.Lock()
	since := a.open
	a.mu.Unlock()
	if reach != ReachWorld && !slices.Equal(open, since) { // found while it was looking
		id, reach = line.Look(ctx, since)
	}
	if ctx.Err() != nil {
		return
	}
	took := time.Since(t0)
	own := ownNameServers(line)
	if reach != ReachWorld {
		a.mu.Lock()
		id = a.id // from before it was cut off, if it was not always
		a.mu.Unlock()
		if id.Key == "" {
			id = cutOff
		}
	}
	a.store.change(func(d *data) { d.network(id) })
	news := false
	a.set(func() {
		news = !a.known || (a.reach == ReachWorld) != (reach == ReachWorld) || reach == ReachWorld && a.id.Key != id.Key
		if a.id.Key != id.Key {
			a.now = nil
		}
		a.known, a.id = true, id
		a.reach, a.ownDNS = reach, own
		if a.phase != On && (news || a.phase != Connecting) { // configs may just be tried on a line that is cut off
			if a.phase = a.rest(); a.phase == Off && a.want {
				a.phase = Connecting
			}
			a.now = a.standing()
		}
	})
	if news {
		note("line: %s, %d name servers of its own, looked at in %.1f s", whose(id, reach), len(own), took.Seconds())
		if reach == ReachWorld {
			if a.reload(ctx, noNames); a.placed() { // the addresses from before do for a start. Looking them up can take seconds
				go func() {
					if a.reload(ctx, allNames) && a.State().Phase != On { // a server has another one by now
						a.nudge()
					}
				}()
			} else {
				a.reload(ctx, allNames)
			}
		} else {
			a.reload(ctx, newNames)
		}
		a.nudge()
	}
}

// lookAtNames reads the computer's own name servers again. They can change while the line stays the same: a person enters others in
// the system's settings.
func (a *App) lookAtNames() {
	a.mu.Lock()
	line, no, known := a.line, a.lineNo, a.haveLine && a.known
	a.mu.Unlock()
	if !known {
		return
	}
	own := ownNameServers(line)
	if len(own) == 0 { // none for a moment, while the system changes them
		return
	}
	used := false // by the connection that is up
	a.store.read(func(d *data) {
		used = d.mode() == ModeVPN && (d.DNS == SystemDNS || slices.ContainsFunc(d.Rules, func(r Rule) bool { return r.Kind == RuleSite && r.Way == WayDirect }))
	})
	a.mu.Lock()
	news := no == a.lineNo && !slices.Equal(own, a.ownDNS)
	if news {
		a.ownDNS = own
	}
	used = used && a.want && a.covers != "browsers" // also while it is coming up, with the servers from before
	a.mu.Unlock()
	if !news {
		return
	}
	note("line: %d name servers of its own now, others than before", len(own))
	if used {
		a.remake(func() {})
	} else {
		a.set(func() {})
	}
}

func whose(id Identity, reach Reach) string {
	switch reach {
	case ReachNone:
		return "nothing answers"
	case ReachLocal:
		return "only addresses in Iran answer"
	}
	key, _, _ := strings.Cut(id.Key, "-") // abroad half of the public address comes after it
	return id.Name + " (" + key + ")"
}

// Which of the servers' names reload looks up.
const (
	noNames  = iota // the answers from before count, and the list is right at once
	newNames        // those nobody has asked for on this line
	allNames
)

// reload groups the stored links into configs, looking up server names on the current line. It says whether a config leads to another
// address than before.
func (a *App) reload(ctx context.Context, which int) (moved bool) {
	a.load.Lock()
	defer a.load.Unlock()
	a.mu.Lock()
	var plain dialFunc
	if which != noNames && a.plain != nil && a.known && a.haveLine {
		plain = a.plain.Dial
	}
	a.mu.Unlock()
	links := a.store.configs()
	if plain != nil {
		if which == allNames {
			a.names = nil
		}
		a.names = serverNames(ctx, links, plain, a.names)
	}
	configs := gather(links, a.names, a.store.resolved())
	a.store.change(func(d *data) {
		for _, c := range configs {
			if !c.Front && !isIP(c.Link.Address) && len(c.Addrs) > 0 {
				d.Resolved[c.Link.Address] = c.Addrs[0]
			}
		}
	})
	a.set(func() {
		moved = slices.ContainsFunc(configs, func(c *Config) bool {
			was := a.config(c.Key)
			return was != nil && !slices.Equal(slices.Sorted(slices.Values(was.Addrs)), slices.Sorted(slices.Values(c.Addrs)))
		})
		a.take(configs)
		a.now = a.standing()
	})
	return
}

// placed says whether the address of every config is known, or any will do because it goes through Cloudflare.
func (a *App) placed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !slices.ContainsFunc(a.configs, func(c *Config) bool { return !c.Front && len(c.Addrs) == 0 })
}

// standing is what the window shows for this network: the running route, else the best remembered one. Call with mu held.
func (a *App) standing() *Pick {
	n, _ := a.store.network(a.id.Key)
	if a.now != nil && a.phase == On {
		for _, p := range n.Picks {
			if p.same(*a.now) {
				return &p
			}
		}
		return a.now
	}
	pinned := a.config(n.Pinned)
	for _, p := range n.Picks {
		if (pinned == nil || pinned.Key == p.Config) && a.config(p.Config) != nil {
			return &p
		}
	}
	return nil
}

func (p Pick) same(o Pick) bool {
	return p.Config == o.Config && p.Addr == o.Addr && p.Setup == o.Setup
}

// config finds a config by its key, or nil. Call with mu held; has is the same without.
func (a *App) config(key string) *Config {
	for _, c := range a.configs {
		if c.Key == key {
			return c
		}
	}
	return nil
}

func (a *App) has(key string) *Config { a.mu.Lock(); defer a.mu.Unlock(); return a.config(key) }

// ---- wishes ----

// Connect turns the connection on and keeps it on, on whatever network the computer is.
func (a *App) Connect() {
	note("asked to connect")
	a.store.change(func(d *data) { d.WasOn = true })
	running := false
	a.set(func() {
		if running = a.want && a.phase == On; running {
			return
		}
		a.want, a.note = true, nil
		if a.phase = a.rest(); a.phase == Off {
			a.phase = Connecting
		}
	})
	if !running {
		ring(a.peek)
		a.nudge()
	}
}

// Retry makes the connection anew.
func (a *App) Retry() {
	note("asked to try again")
	a.store.change(func(d *data) { d.WasOn = true })
	a.remake(func() { a.want = true })
	ring(a.peek)
}

// Disconnect turns it off.
func (a *App) Disconnect() {
	note("asked to disconnect")
	a.store.change(func(d *data) { d.WasOn = false })
	a.set(func() {
		a.want, a.note = false, nil
		if a.find != nil {
			a.find.end()
		}
		a.progress = nil
	})
	a.nudge()
}

// remake renews the connection after a change of settings or of the chosen config.
func (a *App) remake(f func()) {
	a.set(func() { a.redo++; a.note = nil; f() })
	a.nudge()
}
