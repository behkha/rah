package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"
)

// A search goes from many to few. Pages are tiny, so every config is asked for some at once. Downloads fill the line, so there the
// configs run side by side: whatever the line does at that moment, it does to all of them, and those far behind need no test of their
// own. Only the best are measured alone, and only until no other can be clearly better. When the best one falls short of what the line
// carries, something holds it back: then a few run side by side once more, and its other addresses and settings have their turn.

// Row is one config's standing while a search runs.
type Row struct {
	Config string  `json:"config"`
	Name   string  `json:"name"`
	State  string  `json:"state"` // waiting, trying, passed, silent, racing, done
	M      Measure `json:"m"`
}

// Progress is a snapshot of a running search.
type Progress struct {
	Open  *Opened         `json:"open,omitempty"` // before the search: how far the look for open addresses is
	Parts [stages]float64 `json:"parts"`          // how far each stage is, 0 to 1
	Left  int             `json:"left"`           // seconds, estimated
	Rows  []Row           `json:"rows"`
}

const (
	stagePass    = iota // which configs get through
	stageAddress        // which Cloudflare addresses do
	stageHeat           // those that do, side by side
	stageAlone          // the best of them, one at a time
	stages
)

const (
	atOnce = 128 // routes asked for pages at the same time
	lane   = 14  // routes side by side in one heat; with more, too little is left for each to tell them apart
)

// searchTakes is how many seconds a search takes as a rule: at least, and more for each config.
var searchTakes = [2]float64{12, 0.1}

// entry is one config in a search.
type entry struct {
	*Config
	row    Row
	heard  int       // its routes with a first page
	passed []*runner // those with a second one: they got through
	last   bool      // it has a turn only when no other config gets through, and comes after all others, see on
}

// runner is one route of a config, with a tunnel of its own.
type runner struct {
	e      *entry
	setup  Setup
	addr   string
	sample bool // it stands in for its address, not for its config
	drawn  bool // a random address, not one of the nearest
	trial  bool // whether another setting or address does better than the best route
	t      tunnel
	m      Measure
	pages  []float64   // seconds, of those after the first while the line was quiet
	share  float64     // Mbit/s down beside the others
	whole  float64     // what that may mean alone, were the line the only limit
	few    bool        // that was in a small heat
	alone  bool        // it was measured alone
	proof  float64     // seconds for the pages and the small load, see prove
	spare  chan second // for that test
	old    []tunnel    // what it does not need any more
}

// second is another tunnel over the same route, with the connections for a test. Which way through the network a connection takes is
// luck, and this draws again.
type second struct {
	t        tunnel
	host     int // where the downloads begin
	down, up *http.Client
}

// ready makes the connections for a test over a tunnel.
func ready(ctx context.Context, t tunnel, wait time.Duration) second {
	x := second{t: t, host: int(turn.Add(1))}
	var wg sync.WaitGroup
	wg.Go(func() { x.down = loader(ctx, t.Dial, x.host, wait) })
	wg.Go(func() { x.up = uploader(ctx, t.Dial, wait) })
	wg.Wait()
	return x
}

type tunnel interface {
	Dial(ctx context.Context, network, addr string) (net.Conn, error)
	Close()
}

// cost ranks routes that got through before their speed is known. Where a filter reads names, a hello that hides the name
// is the safer start: many lines let an open one through and slow it down later.
func (r *runner) cost() float64 {
	c := r.m.First + r.m.Open
	if r.openly() {
		c += 0.15
	}
	if r.setup.Mux > 0 { // only where nothing else gets through, see knobs
		c += 100
	}
	return c
}

func (r *runner) openly() bool {
	return r.setup.Hello == "" && r.setup.Name == "" && !r.setup.H3
}

// byWorth ranks routes with what is known about their speed. Call with the search's mu held.
func byWorth(a, b *runner) int {
	return cmp.Or(b2i(a.e.last)-b2i(b.e.last), b2i(a.setup.Mux > 0)-b2i(b.setup.Mux > 0), cmp.Compare(a.m.Score(), b.m.Score()), cmp.Compare(a.cost(), b.cost()))
}

func (r *runner) is(p Pick) bool {
	return r.e.Key == p.Config && r.addr == p.Addr && r.setup == p.Setup
}

// search looks for the best way through on one line.
type search struct {
	plain   dialFunc
	entries []*entry
	prefer  []Pick // what worked here before, tried first
	now     *Pick  // the route in use: always measured alone, so that the winner can be compared with it
	saver   bool   // spare the data volume (phone lines)
	cut     bool   // the line is cut off from the world

	open    func(Route) (tunnel, error)
	greet   func(ctx context.Context, addr string) bool
	given   []string    // Cloudflare addresses known to be open, quickest first: then no others are looked for
	onFirst func(Route) // called once, with the first route that lets a page through
	report  func(Progress)

	wg       sync.WaitGroup // everything that runs beside the search
	mu       sync.Mutex
	p        Progress
	since    [stages]time.Time
	began    time.Time
	stop     func()            // ends the race, with what is known by then
	est      [stages]float64   // seconds each stage is expected to take
	ech      map[string]string // the keys that hide a domain's name
	keys     chan struct{}     // closed when they are there
	edges    []string          // Cloudflare addresses that answer here, quickest first
	places   []string          // three of them, on which every config begins
	heard    []*runner         // routes with a first page
	proven   []*runner         // on a line that is cut off: those that have carried a small load as well
	told     bool              // onFirst has been called
	first    chan struct{}     // closed with the first of them
	carries  map[string]bool   // addresses that have carried a page
	best     *runner           // of those measured alone
	small    bool              // the small heat has been
	cap      float64           // what most got in it, if that is about all the best one can carry, else 0
	slow     map[string]bool   // the kinds that got no more there
	down, up float64           // the most the line has carried so far, Mbit/s
}

var errNothingPasses = errors.New("none of the configs gets through on this line")

func newSearch(line Line, plain dialFunc, configs []*Config, network Network, now *Pick, saver bool) *search {
	s := &search{plain: plain, now: now, saver: saver, ech: map[string]string{}}
	s.open = func(r Route) (tunnel, error) { return OpenTunnel(r, line.Iface) }
	s.greet = func(ctx context.Context, addr string) bool { return greet(ctx, line, addr) }
	if now != nil && now.Setup.Mux > 0 { // earlier versions took mux for the fastest, see knobs: nothing has to be clearly better than that
		s.now = nil
	}
	if s.now != nil {
		s.prefer = append(s.prefer, *now)
	}
	for _, p := range network.Picks {
		if p.Setup.Mux == 0 && (s.now == nil || !p.same(*now)) {
			s.prefer = append(s.prefer, p)
		}
	}
	for _, c := range configs {
		s.entries = append(s.entries, &entry{Config: c})
	}
	s.on(false)
	s.reset()
	return s
}

// on says what line it is. Name lookups carry a hundredth of what a line does, and the less they are used, the longer nobody minds them. So
// a config inside them only has a turn when none of the others gets through. On a line that is cut off it is as good as the few others, or
// better, and takes part like any config.
func (s *search) on(cut bool) {
	s.cut = cut
	others := slices.ContainsFunc(s.entries, func(e *entry) bool { return e.Link.zone == "" && (s.now == nil || e.Key != s.now.Config) })
	for _, e := range s.entries {
		e.last = e.Link.zone != "" && others && !cut
	}
}

// reset forgets what was found so far: a full search may follow one of the best known routes.
func (s *search) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		*e = entry{Config: e.Config, last: e.last, row: Row{Config: e.Key, Name: e.Name, State: "waiting"}}
	}
	s.p, s.since = Progress{}, [stages]time.Time{}
	s.est = [stages]float64{1, 2, 2.5, searchTakes[0] - 5.5 + searchTakes[1]*float64(len(s.entries))}
	s.edges, s.places, s.heard, s.best = nil, nil, nil, nil
	s.small, s.cap, s.slow, s.began = false, 0, map[string]bool{}, time.Now()
	s.first, s.keys, s.carries = make(chan struct{}), make(chan struct{}), map[string]bool{}
	s.down, s.up = 0, 0
	s.proven, s.told = nil, false
}

// begin says that a stage starts now, and how many seconds it should take. The bars run by the clock.
func (s *search) begin(stage int, secs float64) {
	s.update(func() { s.since[stage], s.est[stage] = time.Now(), secs })
}

func (s *search) update(f func()) {
	s.mu.Lock()
	if f != nil {
		f()
	}
	left, past := 0.0, false
	for i := stages - 1; i >= 0; i-- { // a stage is over when a later one has begun
		switch {
		case past:
			s.p.Parts[i] = 1
		case !s.since[i].IsZero():
			past, s.p.Parts[i] = true, min(time.Since(s.since[i]).Seconds()/s.est[i], 0.95)
		}
		left += s.est[i] * (1 - s.p.Parts[i])
	}
	s.p.Left = int(left + 0.5)
	p := s.p
	p.Rows = make([]Row, len(s.entries))
	for i, e := range s.entries {
		p.Rows[i] = e.row
	}
	s.mu.Unlock()
	if s.report != nil {
		s.report(p)
	}
}

func (s *search) route(r *runner) Route {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Route{Link: r.e.Link, Front: r.e.Front, Addr: r.addr, Setup: r.setup, ECH: s.ech[r.e.Link.domain()]}
}

func (s *search) hasECH(e *entry) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return e.Front && s.ech[e.Link.domain()] != ""
}

// run returns the picks best first, and the keys of configs that did not answer.
func (s *search) run(ctx context.Context) (picks []Pick, dead []string, err error) {
	s.reset()
	whole := ctx
	ctx, end := s.start(ctx)
	defer end()
	if field := s.passStage(ctx); len(field) > 0 {
		s.race(ctx, field, true)
	}
	s.lastTurn(ctx)
	if whole.Err() != nil {
		return nil, nil, whole.Err()
	}
	end() // what is still being tried has had its chance
	for _, e := range s.entries {
		if len(e.passed) == 0 && (e.Link.zone == "" || e.row.State != "waiting") { // one that never had its turn is not dead
			dead = append(dead, e.Key)
		}
	}
	if picks = s.picks(); len(picks) == 0 {
		return nil, dead, errNothingPasses
	}
	for _, e := range s.entries { // in case none has proved itself
		if e.Key == picks[0].Config {
			s.tell(s.route(&runner{e: e, addr: picks[0].Addr, setup: picks[0].Setup}))
		}
	}
	return picks, dead, nil
}

// start keeps the progress moving until the search is over. The function it returns ends whatever is left and waits for it.
func (s *search) start(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	s.wg.Go(func() {
		for ctx.Err() == nil {
			s.update(nil)
			pause(ctx, 250*time.Millisecond)
		}
	})
	return ctx, func() {
		cancel()
		s.wg.Wait()
		for _, e := range s.entries {
			for _, r := range e.passed {
				if r.t != nil {
					r.close()
				}
			}
		}
	}
}

func (r *runner) close() {
	if r.spare != nil {
		if x := <-r.spare; x.t != nil {
			r.old = append(r.old, x.t)
		}
		r.spare = nil
	}
	for _, t := range append(r.old, r.t) {
		t.Close()
	}
	r.t, r.old = nil, nil
}

// pool runs jobs on a few workers and stops handing out new ones when ctx ends.
func pool[T any](ctx context.Context, workers int, jobs []T, do func(T)) {
	ch := make(chan T)
	var wg sync.WaitGroup
	for range min(workers, len(jobs)) {
		wg.Go(func() {
			for j := range ch {
				do(j)
			}
		})
	}
feed:
	for _, j := range jobs {
		select {
		case ch <- j:
		case <-ctx.Done():
			break feed
		}
	}
	close(ch)
	wg.Wait()
}

// ---- pages, while the line is quiet ----

// passStage asks for pages over every config at once, and over other Cloudflare addresses with the first config that gets
// through. It returns the routes for the race as soon as the quick ones have answered. The silent ones go on being tried,
// with every other setting, until the search ends.
func (s *search) passStage(ctx context.Context) []*runner {
	s.begin(stagePass, s.est[stagePass])
	quiet, hush := context.WithCancel(ctx)
	defer hush()
	handed, early, all := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.wg.Go(func() { s.learnKeys(ctx) })
	s.findEdges(ctx)
	t0 := time.Now()
	s.wg.Go(func() { s.knock(ctx, quiet, s.earlyJobs(), func() { close(handed) }); close(early) })
	s.wg.Go(func() {
		defer close(all)
		<-handed
		select {
		case <-early:
		case <-s.first:
			pause(ctx, 1200*time.Millisecond)
		case <-time.After(2500 * time.Millisecond):
		case <-ctx.Done():
		}
		select { // whether hiding the name is one of the settings
		case <-s.keys:
		case <-time.After(1200 * time.Millisecond):
		case <-ctx.Done():
		}
		limit, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		s.knock(limit, quiet, s.silentJobs(), func() {})
		<-early
	})
	select {
	case <-s.first:
	case <-all: // nothing at all
	case <-ctx.Done():
	}
	took := time.Since(t0) // a poor line needs more time for everything
	s.begin(stageAddress, s.est[stageAddress])
	other := make(chan struct{})
	s.wg.Go(func() { defer close(other); s.spread(ctx, quiet) })
	<-handed
	patience := time.After(min(max(1800*time.Millisecond, 3*took), 6*time.Second))
	for _, done := range []chan struct{}{early, other} {
		select {
		case <-done:
		case <-patience:
			patience = closed
		case <-ctx.Done():
		}
	}
	for { // the first page may have come over a route that broke off after it, while the others are still being tried
		if field := s.field(); len(field) > 0 {
			return field
		}
		select {
		case <-all:
			return s.field()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// closed is patience that is over.
var closed = func() <-chan time.Time { c := make(chan time.Time); close(c); return c }()

// job is one route to try. A later one is left out once its config has got through, one on another address also once some config has
// got through on the first.
type job struct {
	r              *runner
	later, another bool
	last           bool // only when no other config gets through for a while
}

func (s *search) earlyJobs() (jobs []job) {
	for _, p := range s.prefer { // what worked here last time goes first
		for _, e := range s.entries {
			if e.Key == p.Config && len(jobs) < 4 {
				jobs = append(jobs, job{r: &runner{e: e, setup: p.Setup, addr: p.Addr}, last: e.last})
			}
		}
	}
	// The likeliest setting on the first address, then on two others, then the second setting. One address in ten greets like the
	// others and then refuses every site.
	for round, try := range []struct{ door, place int }{{0, 0}, {0, 1}, {1, 0}, {0, 2}} {
		for _, e := range s.entries {
			if e.Link.zone != "" && slices.ContainsFunc(jobs, func(j job) bool { return j.r.e == e }) {
				continue // there is only one way for it
			}
			if d, a := e.Link.doors(e.Front, false), s.addrs(e); try.door < len(d) && try.place < len(a) {
				jobs = append(jobs, job{&runner{e: e, setup: d[try.door], addr: a[try.place]}, round > 0, e.Front && try.place > 0, e.last})
			}
		}
	}
	return
}

// silentJobs lists, for whatever is still silent, every other setting on the address that got most configs through: one setting of
// every config before the next setting of any, so that one found early is not kept waiting. Without such an address they are tried on
// all three, and the likeliest setting on some more.
func (s *search) silentJobs() (jobs []job) {
	s.mu.Lock()
	places, more := s.places, slices.Clone(s.edges)
	if a := s.common(); a != "" {
		places, more = []string{a}, nil
	}
	s.mu.Unlock()
	add := func(from, to int, places []string) {
		for i := from; i < to; i++ {
			for n, place := range places {
				for _, e := range s.entries {
					a := place
					if !e.Front {
						if n > 0 || i < 2 || len(e.Addrs) == 0 {
							continue
						}
						a = e.Addrs[0]
					}
					if d := e.Link.doors(e.Front, s.hasECH(e)); i < len(d) && a != "" {
						jobs = append(jobs, job{r: &runner{e: e, setup: d[i], addr: a}, later: true})
					}
				}
			}
		}
	}
	rand.Shuffle(len(more), func(i, j int) { more[i], more[j] = more[j], more[i] })
	add(0, 1, more[:min(5, len(more))])
	if len(places) == 0 {
		places = []string{""} // none of them goes through Cloudflare
	}
	add(1, 32, places)
	return
}

// addrs are the addresses a config begins on.
func (s *search) addrs(e *entry) []string {
	if !e.Front {
		return e.Addrs
	}
	return s.places
}

// common is the Cloudflare address most configs got through on, the quickest of them if there are several. Call with mu held.
func (s *search) common() (best string) {
	n, cost := map[string]int{}, map[string]float64{}
	s.each(func(r *runner) {
		if r.e.Front {
			n[r.addr], cost[r.addr] = n[r.addr]+1, cost[r.addr]+r.cost()
		}
	})
	for _, a := range s.places {
		if n[a] > 0 && (best == "" || n[a] > n[best] || n[a] == n[best] && cost[a] < cost[best]) {
			best = a
		}
	}
	return
}

// knock tries routes, a hundred or so at the same time. handed is called when the last one has begun.
func (s *search) knock(ctx, quiet context.Context, jobs []job, handed func()) {
	limit, pages := 6*time.Second, 3
	if len(jobs) > atOnce { // the dead ones of a long list must not hold up the rest, nor the ones that answer
		limit, pages = 3*time.Second, 0
	}
	busy := make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	for _, j := range jobs {
		select {
		case busy <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-busy }()
			e := j.r.e
			if j.last && !s.stuck(ctx) {
				return
			}
			s.mu.Lock()
			skip := j.later && e.heard > 0 || j.another && s.carries[s.places[0]]
			if !skip && e.row.State == "waiting" {
				e.row.State = "trying"
			}
			s.mu.Unlock()
			if skip {
				return
			}
			if e.Link.zone != "" { // it takes its time at first, and a few pages more would only fill it
				s.ask(ctx, quiet, j.r, 12*time.Second, 0)
				return
			}
			s.ask(ctx, quiet, j.r, limit, pages)
		})
	}
	handed()
	wg.Wait()
}

// ask opens a tunnel over a route and asks for pages. With the second one the route has got through. Then come some more
// while the line is quiet, to find out how long a page takes once the route is warm.
func (s *search) ask(ctx, quiet context.Context, r *runner, limit time.Duration, more int) {
	if r.setup.Name == NameECH {
		select {
		case <-s.keys:
		case <-ctx.Done():
		}
	}
	t, err := s.open(s.route(r))
	if err != nil {
		return
	}
	c := browser(t.Dial, true, limit)
	if !s.page(ctx, quiet, r, c) {
		t.Close()
		return
	}
	s.mu.Lock()
	r.e.heard++
	s.heard, s.carries[r.addr] = append(s.heard, r), true
	first := len(s.heard) == 1
	s.mu.Unlock()
	if first {
		if !s.cut {
			s.tell(s.route(r))
		}
		close(s.first)
	}
	// XHTTP keeps three connections and opens one with each of the first three pages. Two at once get that over with.
	two := make(chan bool, 2)
	for range 2 {
		s.wg.Go(func() { two <- s.page(ctx, quiet, r, c) })
	}
	if !<-two && !<-two {
		t.Close()
		s.mu.Lock()
		r.e.heard--
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	r.t = t
	if r.e.passed = append(r.e.passed, r); r.e.row.State == "waiting" || r.e.row.State == "trying" {
		r.e.row.State = "passed"
	}
	s.mu.Unlock()
	if s.cut {
		s.wg.Go(func() { s.prove(ctx, r, t) })
	}
	for i := 0; i < more && quiet.Err() == nil; i++ {
		s.page(ctx, quiet, r, c)
	}
}

// tell names the first route that will do, once.
func (s *search) tell(r Route) {
	s.mu.Lock()
	told := s.told
	s.told = true
	s.mu.Unlock()
	if !told && s.onFirst != nil {
		s.onFirst(r)
	}
}

// prove loads a little over a route. On a line that is cut off a page is not enough to go by: what still answers there may take five
// seconds for each, or hold back whatever is larger. So the quickest of those that carry something is taken, not the first that says hello.
func (s *search) prove(ctx context.Context, r *runner, t tunnel) {
	t0 := time.Now()
	if !loads(ctx, t.Dial, 8*time.Second) {
		return
	}
	s.mu.Lock()
	r.proof = r.cost() + time.Since(t0).Seconds()
	s.proven = append(s.proven, r)
	first := len(s.proven) == 1
	s.mu.Unlock()
	if !first {
		return
	}
	pause(ctx, 1500*time.Millisecond)
	s.mu.Lock()
	best := slices.MinFunc(s.proven, func(a, b *runner) int { return cmp.Compare(a.proof, b.proof) })
	s.mu.Unlock()
	if ctx.Err() == nil {
		s.tell(s.route(best))
	}
}

// page asks for one page over a runner's tunnel, on a new connection as a browser would for a new site. How long it took
// counts only while the line is quiet.
func (s *search) page(ctx, quiet context.Context, r *runner, c *http.Client) bool {
	d, err := get204(ctx, c)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil {
			r.m.Tries, r.m.Fails = r.m.Tries+1, r.m.Fails+1
		}
		return false
	}
	r.m.Tries++
	switch {
	case r.m.First == 0:
		r.m.First, r.m.Open = d.Seconds(), d.Seconds()
	case quiet.Err() == nil:
		r.pages = append(r.pages, d.Seconds())
		r.m.Open = median(r.pages[min(2, len(r.pages)-1):]) // without those that warmed it up
	}
	return true
}

// learnKeys asks once per domain for the key that hides its name.
func (s *search) learnKeys(ctx context.Context) {
	defer close(s.keys)
	if s.plain == nil {
		return
	}
	var names []string
	for _, e := range s.entries {
		if d := e.Link.domain(); e.Front && e.Link.Security == "tls" && !slices.Contains(names, d) {
			names = append(names, d)
		}
	}
	pool(ctx, 6, names, func(d string) {
		if k := echKey(ctx, s.plain, d); k != "" {
			s.mu.Lock()
			s.ech[d] = k
			s.mu.Unlock()
		}
	})
}

// ---- which Cloudflare addresses to use ----

// findEdges greets Cloudflare addresses, all at once, and returns when there are three to begin with, each from another network. The
// first is one that has carried pages before: on this operator, in the person's links or for us. The other two are the quickest; of
// those one in ten refuses every site. The rest is listed as it answers.
func (s *search) findEdges(ctx context.Context) {
	var good, linked []string
	for _, p := range s.prefer {
		if isCloudflare(p.Addr) {
			good = append(good, p.Addr)
		}
	}
	here := len(good) // what follows was good elsewhere
	for _, e := range s.entries {
		if e.Front {
			linked = append(linked, e.Addrs...)
		}
	}
	if !slices.ContainsFunc(s.entries, func(e *entry) bool { return e.Front }) {
		return
	}
	if len(s.given) > 0 {
		s.mu.Lock()
		s.edges, s.places = slices.Clone(s.given), apart(s.given, 3)
		s.mu.Unlock()
		return
	}
	n := 180
	if s.saver {
		n = 90
	}
	good = slices.Concat(good, linked[:min(14, len(linked))], knownEdges)
	all := slices.Concat(good, randomEdges(n))
	all = slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(all))), func(a string) bool { return !opensPages(a) })
	s.wg.Go(func() {
		pool(ctx, len(all), all, func(a string) {
			if s.greet(ctx, a) {
				s.mu.Lock()
				s.edges = append(s.edges, a)
				s.mu.Unlock()
			}
		})
	})
	for t0 := time.Now(); ctx.Err() == nil && time.Since(t0) < 3*time.Second; pause(ctx, 20*time.Millisecond) {
		s.mu.Lock()
		edges := slices.Clone(s.edges)
		s.mu.Unlock()
		best := slices.IndexFunc(good, func(a string) bool { return slices.Contains(edges, a) })
		if s.places = nil; best >= 0 {
			s.places = []string{good[best]}
		}
		for _, a := range edges {
			if len(s.places) < 3 && !slices.ContainsFunc(s.places, func(b string) bool { return a[:5] == b[:5] }) {
				s.places = append(s.places, a)
			}
		}
		waited := time.Since(t0) > 400*time.Millisecond
		if len(s.places) == 3 && best >= 0 && (best < here || here == 0) || waited && len(s.places) > 0 {
			return
		}
	}
	s.places = good[:min(3, len(good))] // nothing answers a greeting: maybe a page gets through all the same
}

// spread asks for pages over other addresses with the config that stands in for all of them there. A config with TLS is
// the better judge: what a filter does to an address it does to those first.
func (s *search) spread(ctx, quiet context.Context) {
	var lead *runner
	var near []string
	for t0 := time.Now(); ctx.Err() == nil && time.Since(t0) < 400*time.Millisecond; pause(ctx, 20*time.Millisecond) {
		s.mu.Lock()
		for _, r := range s.heard {
			if r.e.Front && (lead == nil || r.e.Link.Security == "tls" && lead.e.Link.Security != "tls" ||
				r.e.Link.Security == lead.e.Link.Security && r.cost() < lead.cost()) {
				lead = r
			}
		}
		near = slices.Clone(s.edges)
		s.mu.Unlock()
		if lead != nil && lead.e.Link.Security == "tls" && !lead.openly() {
			break
		}
	}
	if lead == nil {
		return
	}
	// The quickest to answer, and as many others: the nearest are not always the fastest.
	n := 12
	if s.saver {
		n = 6
	}
	try := slices.Clone(near[:min(n, len(near))])
	rest := near[len(try):]
	rand.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	try = slices.DeleteFunc(append(try, rest[:min(n, len(rest))]...), func(a string) bool { return slices.Contains(s.places, a) })
	pool(ctx, len(try), try, func(a string) {
		s.ask(ctx, quiet, &runner{e: lead.e, setup: lead.setup, addr: a, sample: true, drawn: slices.Contains(rest, a)}, 4*time.Second, 3)
	})
}

// field lists the routes for the race: one of each config, the route in use, and one config on a few more addresses, which shows
// whether the one that all of them are on is held back. A filter may do that to a whole range of near ones, so most are drawn.
func (s *search) field() (field []*runner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byCost := func(a, b *runner) int { return cmp.Compare(a.cost(), b.cost()) }
	common := s.common()
	var more []*runner
	for _, e := range s.entries {
		if len(e.passed) == 0 || s.spared(e) {
			continue
		}
		slices.SortStableFunc(e.passed, byCost)
		base := e.passed[0]
		for _, r := range e.passed { // all on the same address, unless another is clearly quicker
			if e.Front && r.addr == common && r.cost() < 1.25*base.cost() {
				base = r
				break
			}
		}
		field = append(field, base)
		for _, r := range e.passed {
			if r != base && s.now != nil && r.is(*s.now) {
				field = append(field, r)
			} else if r.sample && r.addr != base.addr {
				more = append(more, r)
			}
		}
	}
	slices.SortStableFunc(field, byCost)
	return append(sample(more, min(max(12-len(field), 2), 5)), field...)
}

// lastTurn is for the last resort after all, when those that answered have turned out to be useless.
func (s *search) lastTurn(ctx context.Context) {
	s.mu.Lock()
	useful := false
	s.each(func(r *runner) { useful = useful || r.m.Works() })
	s.mu.Unlock()
	if useful || ctx.Err() != nil {
		return
	}
	var field []*runner
	for _, e := range s.entries {
		if e.last && len(e.passed) == 0 {
			r := &runner{e: e, addr: e.Addrs[0]}
			if s.ask(ctx, ctx, r, 12*time.Second, 0); r.t != nil {
				field = append(field, r)
			}
		}
	}
	s.race(ctx, field, false)
}

// stuck waits for one of the other configs to get through, and is true when none does for a while. A first page alone is not enough: on
// bad days servers give one and then nothing more.
func (s *search) stuck(ctx context.Context) bool {
	wait := 3 * time.Second
	for t0 := time.Now(); ctx.Err() == nil && time.Since(t0) < wait; pause(ctx, 50*time.Millisecond) {
		s.mu.Lock()
		through := slices.ContainsFunc(s.entries, func(o *entry) bool { return o.Link.zone == "" && len(o.passed) > 0 })
		if len(s.heard) > 0 {
			wait = 6 * time.Second
		}
		s.mu.Unlock()
		if through {
			return false
		}
	}
	return ctx.Err() == nil
}

// spared says whether a config stays out of the race, because others have got through since it had its turn. Call with mu held.
func (s *search) spared(e *entry) bool {
	return e.last && slices.ContainsFunc(s.entries, func(o *entry) bool { return o.Link.zone == "" && len(o.passed) > 0 })
}

// sample takes the first of some routes and fills up with others on a random address, whichever.
func sample(routes []*runner, n int) (out []*runner) {
	var drawn []*runner
	for i, r := range routes {
		if i == 0 {
			out = append(out, r)
		} else if r.drawn {
			drawn = append(drawn, r)
		}
	}
	rand.Shuffle(len(drawn), func(i, j int) { drawn[i], drawn[j] = drawn[j], drawn[i] })
	return append(out, drawn[:min(max(n-1, 0), len(drawn))]...)
}

// ---- loads, side by side and then alone ----

// race measures what the routes carry: all of them side by side, then the best alone. challenge allows a second round for the best
// one, with its other settings and addresses, when that can bring something.
func (s *search) race(ctx context.Context, field []*runner, challenge bool) {
	if len(field) == 0 {
		return
	}
	s.begin(stageHeat, 2.5*float64((len(field)+lane-1)/lane))
	s.update(func() {
		for _, r := range field {
			r.e.row.State = "racing"
		}
	})
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	s.stop = stop
	s.heats(ctx, field)
	s.begin(stageAlone, s.est[stageAlone])
	s.final(ctx, field, 3, challenge)
	if s.best == nil || !challenge || ctx.Err() != nil {
		return
	}
	// Then the configs without a result, and the other settings and addresses of the best one. Those can only help where the line has
	// something left that this route does not get.
	more := s.late()
	s.heats(ctx, more)
	if len(field) < 3 || s.short(0.6) {
		for _, few := range s.challengers(ctx) {
			if ctx.Err() != nil {
				break
			}
			s.heats(ctx, few)
			s.mu.Lock()
			var shares []float64
			for _, r := range few {
				shares = append(shares, r.share)
			}
			best := s.best.m.Down
			was, found := min(median(shares), best), false // most of them change nothing
			if s.cap > 0 && best <= 1.5*s.cap {
				was = s.cap
			}
			for _, r := range few {
				if r.share > 1.3*was {
					more, found = append(more, r), found || r.share > 1.7*was && r.share > 1.3*best
				}
			}
			s.mu.Unlock()
			if found {
				break
			}
		}
	}
	if s.cap > 0 { // the first round left these for now
		more = append(more, field...)
	}
	s.final(ctx, more, 2, false)
}

// heats has routes download side by side, a lane of them at a time, and works out what each may carry alone.
func (s *search) heats(ctx context.Context, field []*runner) {
	most := int64(40 * megabyte)
	if s.saver {
		most = 8 * megabyte
	}
	for heat := range slices.Chunk(field, lane) {
		if ctx.Err() != nil {
			return
		}
		for _, r := range s.firsts(heat)[:min(3, len(heat))] { // going by their pages these will be measured alone
			s.prepare(ctx, r)
		}
		host, routes := int(turn.Add(1)), make([]*http.Client, len(heat))
		var wg sync.WaitGroup
		for i, r := range heat {
			wg.Go(func() { routes[i] = loader(ctx, r.t.Dial, host, s.patience()/2) })
		}
		wg.Wait()
		got := pull(ctx, routes, host, 1500*time.Millisecond, s.patience(), most)
		all, top := 0.0, max(slices.Max(got), 0.01)
		for _, v := range got {
			all += v
		}
		s.mu.Lock()
		s.down = max(s.down, all)
		for i, r := range heat {
			if r.share, r.whole, r.few = got[i], all*math.Sqrt(got[i]/top), false; !r.alone {
				r.m.Down = s.alike(r)
			}
		}
		s.mu.Unlock()
		s.show(heat)
	}
}

// alike is what a route may carry down alone, going by its part of a heat: the best one as much as all of them together. That part says
// little where the line was full, because how many connections a config makes counts for more there, so the root of it is taken. Where
// a small heat has shown that the best one can carry no more than it got there, the others are taken at their word, too, but for those
// that got clearly more. Call with mu held.
func (s *search) alike(r *runner) float64 {
	if s.held(r) {
		return min(r.share, s.cap)
	}
	var all []float64
	s.each(func(x *runner) {
		if x.alone && x.whole > 0 && x.m.Down > 1.5*x.share {
			all = append(all, x.m.Down/x.whole)
		}
	})
	if len(all) == 0 {
		return r.whole
	}
	return r.whole * median(all)
}

// held says whether a small heat has shown a limit for a route, for itself or for others of its kind. Call with mu held.
func (s *search) held(r *runner) bool {
	return s.cap > 0 && !r.trial && (r.few && r.share <= 1.25*s.cap || !r.few && s.slow[r.kind()])
}

// free says whether it has shown that a route is not under that limit. Call with mu held.
func (s *search) free(r *runner) bool { return s.cap > 0 && r.few && r.share > 1.25*s.cap }

// short says whether the best route would be clearly better if it carried all that the line does.
func (s *search) short(than float64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.best == nil {
		return false
	}
	full := s.best.m
	full.Down = max(full.Down, s.down)
	return full.Score() < than*s.best.m.Score()
}

// smallHeat has only a few side by side: the best one, one of every kind that was not measured alone, some on other addresses, then
// the next best. A limit that is higher than what each got among a dozen shows only here.
func (s *search) smallHeat(ctx context.Context, field []*runner) {
	const most, moved = 7, 3
	few := []*runner{s.best}
	kinds, drawn := map[string]bool{s.best.kind(): true}, 0
	rest := slices.DeleteFunc(s.ranked(field), func(r *runner) bool { return r.alone })
	for _, want := range []func(*runner) bool{
		func(r *runner) bool { return !kinds[r.kind()] && !r.drawn },
		func(r *runner) bool { return r.drawn && drawn < moved },
		func(*runner) bool { return true },
	} {
		for _, r := range rest {
			if len(few) < most && !slices.Contains(few, r) && want(r) {
				few, kinds[r.kind()], drawn = append(few, r), true, drawn+b2i(r.drawn)
			}
		}
	}
	if len(few) < 3 {
		return
	}
	s.heats(ctx, few)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range few {
		r.few = true
	}
	s.settle()
}

// settle works out anew what the routes may carry that were not measured alone. What most got in the small heat is a limit when those
// measured alone carry no more than that. But where the small heat filled the line and all got about the same, it says nothing: the
// others may carry far more. Call with mu held.
func (s *search) settle() {
	var few []*runner
	var shares []float64
	sum := 0.0
	s.each(func(r *runner) {
		if r.few {
			few, shares, sum = append(few, r), append(shares, r.share), sum+r.share
		}
	})
	most, alone, more := median(shares), false, false
	full := sum > 0.85*s.down && slices.Max(append(shares, 0)) < 1.5*most
	for _, r := range few {
		if r.alone && r.share <= 1.25*most {
			alone, more = true, more || r.m.Down > 1.5*most
		}
	}
	s.cap, s.slow = 0, map[string]bool{}
	if alone && !more && !full && most >= 1 { // below 1 Mbit/s it is the line that is poor
		s.cap = most
		for _, r := range few {
			s.slow[r.kind()] = true
		}
		for _, r := range few {
			if s.free(r) {
				s.slow[r.kind()] = false
			}
		}
	}
	s.each(func(r *runner) {
		if !r.alone {
			r.m.Down = s.alike(r)
		}
	})
}

// kind is what a filter may treat alike: configs of one sort, and one config on all sorts of addresses.
func (r *runner) kind() string {
	if r.drawn {
		return "drawn"
	}
	return r.e.Link.Network + " " + r.e.Link.Security
}

// each goes through all routes that got through. Call with mu held.
func (s *search) each(f func(*runner)) {
	for _, e := range s.entries {
		for _, r := range e.passed {
			f(r)
		}
	}
}

// patience is how long a load may take to begin.
func (s *search) patience() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []float64
	s.each(func(r *runner) { all = append(all, r.m.First) })
	return min(max(3*time.Second, time.Duration(3*median(all)*float64(time.Second))), 10*time.Second)
}

// ranked returns the routes best first.
func (s *search) ranked(field []*runner) []*runner {
	field = slices.Clone(field)
	s.mu.Lock()
	defer s.mu.Unlock()
	slices.SortStableFunc(field, byWorth)
	return field
}

// firsts returns the best route of each config, best first, and then the others.
func (s *search) firsts(field []*runner) (out []*runner) {
	var rest []*runner
	seen := map[*entry]bool{}
	for _, r := range s.ranked(field) {
		if seen[r.e] {
			rest = append(rest, r)
			continue
		}
		seen[r.e] = true
		out = append(out, r)
	}
	return append(out, rest...)
}

// show puts what is known now into the list.
func (s *search) show(field []*runner) {
	s.update(func() {
		for _, r := range field {
			if r.e.row.State = "done"; r.e.row.M.Tries == 0 || r.alone || r.m.Score() < r.e.row.M.Score() {
				r.e.row.M = r.m
			}
		}
	})
}

// hope is the best score a route can still reach. Its pages are known. Down it cannot carry more than the line did, nor much more than
// a limit that has shown. What it can carry up is anybody's guess until one with the same security to the same server was measured
// alone: filters choke one kind and leave the other.
func (s *search) hope(r *runner) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, down, up := r.m, s.down, 1e9
	if s.held(r) {
		down = 1.1 * m.Down
	}
	s.each(func(x *runner) {
		if x.alone && x.e.Link.Security == r.e.Link.Security && x.e.Link.domain() == r.e.Link.domain() {
			up = s.up
		}
	})
	m.Down, m.Up = max(m.Down, down), max(m.Up, up)
	return m.Score()
}

// next is the route to measure alone next, nil when no other can be clearly better than the best one. Of those that look about as good
// a kind of config that was not measured yet goes first, then another address: what a filter does to one, it mostly does to all of the
// kind. A second route of a config has to look clearly better than the first one was. Before all of them go those that a small heat has
// shown to be free. Those it has shown to be held back can wait when there is a second round, which looks for a way around that.
// The route in use always comes second, because the winner is compared with it.
func (s *search) next(field []*runner, second bool) *runner {
	if s.now != nil && s.best != nil {
		if i := slices.IndexFunc(field, func(r *runner) bool { return r.is(*s.now) && !r.alone }); i >= 0 {
			return field[i]
		}
	}
	blind := !slices.ContainsFunc(field, func(r *runner) bool { return s.measure(r).Works() }) // the heat told nothing
	var free, other, moved, likely []*runner
	for _, r := range s.ranked(field) {
		seen, known := math.Inf(1), false
		s.mu.Lock()
		s.each(func(x *runner) {
			if x.alone {
				if known = known || x.kind() == r.kind(); x.e == r.e {
					seen = min(seen, x.m.page())
				}
			}
		})
		m, isFree, isHeld := r.m, s.free(r), s.held(r)
		s.mu.Unlock()
		switch {
		case r.alone || !m.Works() && !blind || second && isHeld || s.best != nil && s.hope(r) > 0.9*s.measure(s.best).Score():
		case isFree:
			free = append(free, r)
		case m.page() > 0.85*seen:
		case !known && (len(likely) == 0 || m.page() < 1.5*s.measure(likely[0]).page()):
			if r.drawn {
				moved = append(moved, r)
			} else {
				other = append(other, r)
			}
		default:
			likely = append(likely, r)
		}
	}
	for _, list := range [][]*runner{free, other, moved, likely} {
		if len(list) > 0 {
			return list[0]
		}
	}
	return nil
}

func (s *search) measure(r *runner) Measure {
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.m
}

// final measures the best routes alone, one after the other, until no other can be clearly better, or most are done. It goes on, up to
// twice as many, while one may still be twice as good as the best. second says that there will be another round.
func (s *search) final(ctx context.Context, field []*runner, most int, second bool) {
	for n := 0; ctx.Err() == nil; n++ {
		r := s.next(field, second)
		if r == nil || n >= most && (n >= 2*most || s.hope(r) > 0.5*s.measure(s.best).Score()) {
			break
		}
		s.prepare(ctx, r)
		if n+1 < most { // one of these will be the next, and by then its connections are there
			for i, x := range slices.DeleteFunc(s.firsts(field), func(x *runner) bool { return x.alone || x == r }) {
				if i < 3 {
					s.prepare(ctx, x)
				}
			}
		}
		s.single(ctx, r)
		if !s.small && s.short(0.75) && ctx.Err() == nil {
			s.small = true
			s.smallHeat(ctx, field)
		}
		s.show(field)
	}
}

// prepare gets the test alone ready while something else is going on.
func (s *search) prepare(ctx context.Context, r *runner) {
	if r.spare != nil || r.alone {
		return
	}
	r.spare = make(chan second, 1)
	route, wait := s.route(r), s.patience()
	s.wg.Go(func() {
		t, err := s.open(route)
		if err != nil {
			r.spare <- second{}
			return
		}
		if _, err = get204(ctx, browser(t.Dial, true, wait)); err != nil {
			t.Close()
			r.spare <- second{}
			return
		}
		r.spare <- ready(ctx, t, wait)
	})
}

// single measures a route with nothing beside it but a page.
func (s *search) single(ctx context.Context, r *runner) {
	s.prepare(ctx, r)
	x, wait := <-r.spare, s.patience()
	if r.spare = nil; x.t != nil {
		r.old, r.t = append(r.old, r.t), x.t
	} else {
		x = ready(ctx, r.t, wait)
	}
	defer x.up.CloseIdleConnections()
	most := int64(12 * megabyte)
	if s.saver {
		most = 4 * megabyte
	}
	loud, hush := context.WithCancel(ctx)
	hush()
	c := browser(r.t.Dial, true, max(4*time.Second, wait))
	s.wg.Go(func() { pause(ctx, 500*time.Millisecond); s.page(ctx, loud, r, c) })
	down := pull(ctx, []*http.Client{x.down}, x.host, 1300*time.Millisecond, wait, most)[0]
	if down < 0.7*r.share { // less than beside all the others: a hiccup, or a real weakness. One more look
		down = (down + pull(ctx, []*http.Client{x.down}, x.host, 1300*time.Millisecond, wait, most)[0]) / 2
	}
	s.mu.Lock()
	size := int64(min(max(s.up*1e6/8*0.35/uploads, 16_000), megabyte)) // as much on the way as fits in a trip there and back
	s.mu.Unlock()
	up := push(ctx, x.up, size, 1200*time.Millisecond, wait, most)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if s.best == nil { // there is a result: the others get only so much time. Many configs and a poor line need more of it
		most := 18*time.Second + time.Duration(len(s.entries))*200*time.Millisecond + 2*wait
		time.AfterFunc(max(most-time.Since(s.began), 10*time.Second), s.stop)
	}
	r.alone, r.m.Down, r.m.Up = true, down, up
	s.down, s.up = max(s.down, down), max(s.up, up)
	if s.best == nil || byWorth(r, s.best) < 0 {
		s.best = r
	}
	s.settle() // it says something about the others, too
}

// late lists the best route of each config that got through and has no result: it did so after the race began, or nothing came in time
// beside all the others. Two lanes at most.
func (s *search) late() (late []*runner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if len(e.passed) > 0 && !s.spared(e) && !slices.ContainsFunc(e.passed, func(r *runner) bool { return r.alone || r.share > 0 }) {
			late = append(late, slices.MinFunc(e.passed, byWorth))
		}
	}
	slices.SortStableFunc(late, byWorth)
	return late[:min(2*lane, len(late))]
}

// challengers asks for pages over routes that may beat the best one, and returns them in small groups, where each gets more of the line.
// First come those that were measured alone, once more and beside each other: the line may have had a bad moment when it was their
// turn, unless a small heat has shown that it was not that. Then the best config on other addresses and with its other settings. Of
// configs that did about as well it takes the one with the most settings.
func (s *search) challengers(ctx context.Context) (groups [][]*runner) {
	var alone, fresh []*runner
	s.mu.Lock()
	s.each(func(r *runner) {
		if r.alone {
			alone = append(alone, r)
		} else if r.drawn && r.share == 0 { // not in a heat yet
			fresh = append(fresh, r)
		}
	})
	s.mu.Unlock()
	best, knobs := s.best, []Setup(nil)
	for _, r := range alone {
		if k := r.e.Link.knobs(r.setup, r.e.Front, s.hasECH(r.e)); len(k) > len(knobs) && s.measure(r).Score() < 1.25*s.measure(s.best).Score() {
			best, knobs = r, k
		}
	}
	var once, others []*runner
	for _, r := range alone {
		if s.cap == 0 {
			once = append(once, &runner{e: r.e, setup: r.setup, addr: r.addr, trial: true})
		}
	}
	if best.e.Front {
		for _, r := range sample(fresh, 8) {
			others = append(others, &runner{e: best.e, setup: best.setup, addr: r.addr, trial: true})
		}
	}
	for _, d := range knobs {
		others = append(others, &runner{e: best.e, setup: d, addr: best.addr, trial: true})
	}
	quiet, hush := context.WithTimeout(ctx, max(1800*time.Millisecond, s.patience()/2))
	defer hush()
	var wg sync.WaitGroup
	for _, r := range slices.Concat(once, others) {
		wg.Go(func() { s.ask(quiet, quiet, r, 3*time.Second, 1) })
	}
	wg.Wait()
	silent := func(r *runner) bool { return r.t == nil }
	if once = slices.DeleteFunc(once, silent); len(once) > 1 {
		groups = append(groups, once)
	}
	others = slices.DeleteFunc(others, func(r *runner) bool { return silent(r) || s.hope(r) > 0.9*s.measure(s.best).Score() })
	return slices.AppendSeq(groups, slices.Chunk(others, 8))
}

// picks lists the routes that work: the best one, then one of each other config, then a few more. None that was only seen beside others
// gets a higher number than the best of those measured alone.
func (s *search) picks() (picks []Pick) {
	var all []*runner
	most := 0.0
	s.each(func(r *runner) {
		if all = append(all, r); r.alone {
			most = max(most, r.m.Down)
		}
	})
	for _, r := range all {
		if !r.alone && most > 0 {
			r.m.Down = min(r.m.Down, most)
		}
	}
	all = s.firsts(all)
	if i := slices.Index(all, s.best); i > 0 {
		all = slices.Insert(slices.Delete(all, i, i+1), 0, s.best)
	}
	if s.cut { // what still gets through there is often half shut itself: whatever never failed goes before what is quicker when it works
		slices.SortStableFunc(all, func(a, b *runner) int { return b2i(a.m.Fails > 0) - b2i(b.m.Fails > 0) })
	}
	for _, r := range all {
		p := Pick{Config: r.e.Key, Name: r.e.Name, Addr: r.addr, Setup: r.setup, M: r.m, When: time.Now()}
		if r.m.Works() && len(picks) < len(s.entries)+5 && !slices.ContainsFunc(picks, p.same) {
			picks = append(picks, p)
		}
	}
	return
}

// said sums up for the log what the search saw.
func (s *search) said() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	through, beside, alone := 0, 0, 0
	s.each(func(r *runner) {
		through, beside, alone = through+1, beside+b2i(r.share > 0), alone+b2i(r.alone)
	})
	return fmt.Sprintf("%d Cloudflare addresses answered, %d routes got through, %d ran side by side, %d alone; the line carried %.0f Mbit/s down and %.0f up",
		len(s.edges), through, beside, alone, s.down, s.up)
}

// again races known routes once more and returns the ones that work, best first.
func (s *search) again(ctx context.Context, picks []Pick) []Pick {
	whole := ctx
	ctx, end := s.start(ctx)
	defer end()
	s.begin(stageAddress, s.est[stageAddress])
	if slices.ContainsFunc(picks, func(p Pick) bool { return p.Setup.Name == NameECH }) {
		s.wg.Go(func() { s.learnKeys(ctx) })
	}
	var field []*runner
	for _, p := range picks {
		for _, e := range s.entries {
			if e.Key == p.Config {
				field = append(field, &runner{e: e, setup: p.Setup, addr: p.Addr})
			}
		}
	}
	quiet, hush := context.WithTimeout(ctx, 2*time.Second)
	defer hush()
	var wg sync.WaitGroup
	for _, r := range field {
		wg.Go(func() { s.ask(ctx, quiet, r, 4*time.Second, 3) })
	}
	wg.Wait()
	s.race(ctx, slices.DeleteFunc(field, func(r *runner) bool { return r.t == nil }), false)
	if end(); whole.Err() != nil {
		return nil
	}
	return s.picks()
}
