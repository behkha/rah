package engine

import (
	"cmp"
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

// Row is one config's standing while a search runs.
type Row struct {
	Config string  `json:"config"`
	Name   string  `json:"name"`
	State  string  `json:"state"` // waiting, trying, passed, silent, racing, done
	M      Measure `json:"m"`
}

// Progress is a snapshot of a running search.
type Progress struct {
	Parts [stages]float64 `json:"parts"` // how far each stage is, 0 to 1
	Left  int             `json:"left"`  // seconds, estimated
	Rows  []Row           `json:"rows"`
	Tried int             `json:"tried"` // combinations of config, setting and address tried so far
}

const (
	stagePass    = iota // which configs get through, and with which settings
	stageAddress        // which Cloudflare addresses are fast on this line
	stageTune           // which settings make each working config faster
	stageRace           // the best against each other, one at a time
	stages
)

type attempt struct {
	setup Setup
	addr  string
	m     Measure
}

type entry struct {
	*Config
	row    Row
	passed []attempt // setups that got through, best first
	failed map[Setup]bool
	base   attempt // the plain working setup on the best address
	tuned  attempt // the best one found for it
}

// search tests every config with every setting that fits it on one line, and ranks the results.
type search struct {
	line    Line
	plain   dialFunc
	entries []*entry
	known   []string // addresses that were good on this operator before
	prefer  []Pick   // what worked here before, tried first
	saver   bool     // spare the data volume (phone lines)
	ech     map[string]string

	onFirst func(Route) // called once, with the first route that lets a page through
	report  func(Progress)

	mu    sync.Mutex
	p     Progress
	first bool
	est   [stages]float64 // seconds each stage is expected to take
	edges []string        // best addresses found

	tested []tested // every single-setting trial, for looking into a search
}

type tested struct {
	name, knob string
	at         attempt
}

var errNothingPasses = errors.New("none of the configs gets through on this line")

func newSearch(line Line, plain dialFunc, configs []*Config, net Network, saver bool) *search {
	s := &search{line: line, plain: plain, saver: saver, prefer: net.Picks, est: [stages]float64{20, 45, 85, 130}, ech: map[string]string{}}
	for _, p := range net.Picks {
		if isCloudflare(p.Addr) && !slices.Contains(s.known, p.Addr) {
			s.known = append(s.known, p.Addr)
		}
	}
	for _, c := range configs {
		s.entries = append(s.entries, &entry{Config: c, row: Row{Config: c.Key, Name: c.Name, State: "waiting"}, failed: map[Setup]bool{}})
	}
	return s
}

func (s *search) update(f func()) {
	s.mu.Lock()
	if f != nil {
		f()
	}
	p := s.p
	p.Rows = make([]Row, len(s.entries))
	left := 0.0
	for i, e := range s.entries {
		p.Rows[i] = e.row
	}
	for i := range p.Parts {
		left += s.est[i] * (1 - min(p.Parts[i], 1))
	}
	p.Left = int(left)
	s.mu.Unlock()
	if s.report != nil {
		s.report(p)
	}
}

func (s *search) route(e *entry, addr string, setup Setup) Route {
	return Route{Link: e.Link, Front: e.Front, Addr: addr, Setup: setup, ECH: s.ech[e.Link.domain()]}
}

func (s *search) hasECH(e *entry) bool { return e.Front && s.ech[e.Link.domain()] != "" }

// run returns the picks best first, and the keys of configs that did not answer.
func (s *search) run(ctx context.Context) (picks []Pick, dead []string, err error) {
	s.update(nil)
	s.passStage(ctx)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	var alive []*entry
	for _, e := range s.entries {
		if len(e.passed) > 0 {
			alive = append(alive, e)
		} else {
			dead = append(dead, e.Key)
		}
	}
	if len(alive) == 0 {
		return nil, dead, errNothingPasses
	}
	slices.SortStableFunc(alive, func(a, b *entry) int { return cmp.Compare(a.passed[0].cost(), b.passed[0].cost()) })
	for _, stage := range []func(context.Context, []*entry){s.addressStage, s.tuneStage} {
		if stage(ctx, alive); ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}
	picks = s.raceStage(ctx, alive)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if len(picks) == 0 {
		return nil, dead, errNothingPasses
	}
	return picks, dead, nil
}

// pool runs jobs on a few workers and stops handing out new ones when ctx ends.
func pool[T any](ctx context.Context, workers int, jobs []T, do func(T)) {
	ch := make(chan T)
	var wg sync.WaitGroup
	for range min(workers, len(jobs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				do(j)
			}
		}()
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

// ---- which configs get through, and with which settings ----

type job struct {
	e     *entry
	setup Setup
	addr  string
}

func (s *search) passStage(ctx context.Context) {
	s.learnKeys(ctx)
	// Two addresses that answer well on this line stand in for "Cloudflare" while the configs are compared.
	edges := slices.Clone(s.known)
	for _, e := range s.entries {
		if e.Front {
			for _, a := range e.Addrs {
				if isCloudflare(a) && !slices.Contains(edges, a) {
					edges = append(edges, a)
				}
			}
		}
	}
	if len(edges) > 14 {
		rest := edges[4:]
		rand.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
		edges = edges[:14]
	}
	edges = append(edges, knownEdges...)
	for _, g := range scanEdges(ctx, s.line, edges, 443, true, len(edges), nil) {
		if s.edges = append(s.edges, g.addr); len(s.edges) == 2 {
			break
		}
	}
	addrs := func(e *entry) []string {
		if e.Front {
			return s.edges
		}
		return e.Addrs
	}

	run := func(jobs []job, from, to float64) {
		done := 0
		pool(ctx, 10, jobs, func(j job) {
			s.update(func() {
				if j.e.row.State == "waiting" {
					j.e.row.State = "trying"
				}
			})
			m := s.knock(ctx, s.route(j.e, j.addr, j.setup))
			s.update(func() {
				done++
				s.p.Tried++
				s.p.Parts[stagePass] = from + (to-from)*float64(done)/float64(len(jobs))
				if m.Fails == 0 && m.Tries > 1 {
					j.e.passed = append(j.e.passed, attempt{j.setup, j.addr, m})
					j.e.row.State = "passed"
				} else if ctx.Err() == nil {
					j.e.failed[j.setup] = true
				}
			})
		})
	}

	var jobs []job
	for _, p := range s.prefer { // what worked here last time goes first
		for _, e := range s.entries {
			if e.Key == p.Config && len(jobs) < 4 {
				jobs = append(jobs, job{e, p.Setup, p.Addr})
			}
		}
	}
	for round := range 2 {
		for _, e := range s.entries {
			if d, a := e.Link.doors(e.Front, s.hasECH(e)), addrs(e); round < len(d) && len(a) > 0 {
				jobs = append(jobs, job{e, d[round], a[0]})
			}
		}
	}
	run(jobs, 0, 0.5)

	// Whatever is still silent gets every other setting, one after the other, and the second address.
	jobs = nil
	for _, e := range s.entries {
		if a := addrs(e); len(e.passed) == 0 && len(a) > 0 {
			for i, d := range e.Link.doors(e.Front, s.hasECH(e)) {
				if i >= 2 {
					jobs = append(jobs, job{e, d, a[0]})
				} else if len(a) > 1 {
					jobs = append(jobs, job{e, d, a[1]})
				}
			}
		}
	}
	// One setting of every config before the next setting of any, so that a config found early is not kept waiting.
	slices.SortStableFunc(jobs, func(a, b job) int { return s.rank(a) - s.rank(b) })
	limit, cancel := context.WithTimeout(ctx, 40*time.Second)
	inner := ctx
	ctx = limit
	run(jobs, 0.5, 1)
	ctx = inner
	cancel()
	s.update(func() {
		for _, e := range s.entries {
			slices.SortStableFunc(e.passed, func(a, b attempt) int { return cmp.Compare(a.cost(), b.cost()) })
			if len(e.passed) == 0 {
				e.row.State = "silent"
			}
		}
		s.p.Parts[stagePass] = 1
	})
}

func (s *search) rank(j job) int {
	return slices.Index(j.e.Link.doors(j.e.Front, s.hasECH(j.e)), j.setup)
}

// learnKeys asks once per domain for the key that hides its name.
func (s *search) learnKeys(ctx context.Context) {
	if s.plain == nil {
		return
	}
	var names []string
	for _, e := range s.entries {
		if d := e.Link.domain(); e.Front && e.Link.Security == "tls" && !slices.Contains(names, d) {
			names = append(names, d)
		}
	}
	var mu sync.Mutex
	pool(ctx, 6, names, func(d string) {
		if k := echKey(ctx, s.plain, d); k != "" {
			mu.Lock()
			s.ech[d] = k
			mu.Unlock()
		}
	})
}

// cost ranks setups that got through before their speed is known. Where a filter reads names, a hello that hides the
// name is the safer start: many lines let an open one through and slow it down later.
func (a attempt) cost() float64 {
	c := a.m.First + a.m.Open
	if a.setup.Hello == "" && a.setup.Name == "" && !a.setup.H3 {
		c += 0.15
	}
	return c
}

// knock asks for two pages over a route.
func (s *search) knock(ctx context.Context, r Route) (m Measure) {
	t, err := OpenTunnel(r, s.line.Iface)
	if err != nil {
		return
	}
	defer t.Close()
	c := httpClient(t.Dial, true, 6*time.Second)
	for i := range 2 {
		m.Tries++
		d, err := get204(ctx, c)
		if err != nil {
			m.Fails++
			return
		}
		if i == 0 {
			m.First = d.Seconds()
			s.mu.Lock()
			tell := !s.first && s.onFirst != nil
			s.first = true
			s.mu.Unlock()
			if tell {
				s.onFirst(r)
			}
		} else {
			m.Open = d.Seconds()
		}
	}
	return
}

// ---- which Cloudflare addresses are fast on this line ----

func (s *search) addressStage(ctx context.Context, alive []*entry) {
	var lead *entry
	for _, e := range alive {
		if e.Front && (lead == nil || lead.Link.Security != "tls" && e.Link.Security == "tls") {
			lead = e
		}
	}
	defer s.update(func() { s.p.Parts[stageAddress] = 1 })
	if lead == nil {
		return
	}
	count, deep := 600, 21
	if s.saver {
		count, deep = 300, 12
	}
	addrs := append(randomEdges(count), s.known...)
	good := scanEdges(ctx, s.line, addrs, lead.Link.Port, lead.Link.Security == "tls", 40, func(done, _ int) {
		if done%10 == 0 || done == len(addrs) {
			s.update(func() { s.p.Parts[stageAddress] = 0.5 * float64(done) / float64(len(addrs)) })
		}
	})
	// The quickest to answer, the ones known to work here, and a few others: the nearest is not always the fastest.
	var try []string
	add := func(a string) {
		if !slices.Contains(try, a) {
			try = append(try, a)
		}
	}
	for _, a := range s.edges {
		add(a)
	}
	for _, a := range s.known[:min(4, len(s.known))] {
		add(a)
	}
	for _, g := range good[:min(deep*2/3, len(good))] {
		add(g.addr)
	}
	for i := len(try); i < deep && len(good) > deep; i++ {
		add(good[rand.IntN(len(good)/2+1)].addr)
	}
	var results []attempt
	pool(ctx, 5, try, func(a string) {
		m := s.screen(ctx, s.route(lead, a, lead.passed[0].setup))
		s.update(func() {
			results = append(results, attempt{addr: a, m: m})
			s.p.Tried++
			s.p.Parts[stageAddress] = 0.5 + 0.5*float64(len(results))/float64(len(try))
		})
	})
	results = slices.DeleteFunc(results, func(r attempt) bool { return !r.m.Works() || r.m.Fails > 0 })
	slices.SortFunc(results, func(a, b attempt) int { return cmp.Compare(a.m.Score(), b.m.Score()) })
	if len(results) > 0 {
		s.edges = nil
		for _, r := range results[:min(4, len(results))] {
			s.edges = append(s.edges, r.addr)
		}
	}
}

// screen is a short trial, good enough to compare many setups: three pages, about 1 MB down, a little up.
func (s *search) screen(ctx context.Context, r Route) (m Measure) {
	t, err := OpenTunnel(r, s.line.Iface)
	if err != nil {
		m.Tries, m.Fails = 1, 1
		return
	}
	defer t.Close()
	if open(ctx, t.Dial, 3, 5*time.Second, &m); m.Fails > 0 {
		return
	}
	down, up := int64(1_200_000), int64(80_000)
	if s.saver {
		down, up = 500_000, 40_000
	}
	if m.Down = download(ctx, t.Dial, down, 2*time.Second); m.Down == 0 {
		m.Down = download(ctx, t.Dial, down, 2*time.Second) // once more: the far end may have hiccuped, not the route
	}
	m.Up, _ = send(ctx, t.Dial, up, 3*time.Second)
	return
}

// ---- which settings make each working config faster ----

func (s *search) tuneStage(ctx context.Context, alive []*entry) {
	defer s.update(func() { s.p.Parts[stageTune] = 1 })
	type trial struct {
		e    *entry
		knob string
		at   attempt
	}
	// First the working setup itself, on the best address, as the yardstick.
	var bases []*trial
	for _, e := range alive {
		a := attempt{setup: e.passed[0].setup, addr: e.passed[0].addr}
		if e.Front && len(s.edges) > 0 {
			a.addr = s.edges[0]
		}
		bases = append(bases, &trial{e: e, at: a})
	}
	measure := func(t *trial) {
		t.at.m = s.screen(ctx, s.route(t.e, t.at.addr, t.at.setup))
		s.update(func() { s.p.Tried++ })
	}
	pool(ctx, 3, bases, func(t *trial) {
		if measure(t); !t.at.m.Works() && t.at.addr != t.e.passed[0].addr {
			t.at.addr = t.e.passed[0].addr
			measure(t)
		} else if one := t.at.m; one.Works() { // twice: everything else is compared with this
			if measure(t); t.at.m.Works() {
				t.at.m = one.merge(t.at.m)
			} else {
				t.at.m = one
			}
		}
		t.e.base, t.e.tuned = t.at, t.at
	})
	s.update(func() { s.p.Parts[stageTune] = 0.12 })

	// Then every setting that fits it, one change at a time.
	var trials []*trial
	ports := map[string]bool{}
	for _, e := range alive {
		if e.base.m.Tries == 0 {
			continue
		}
		for _, k := range e.Link.knobs(e.base.setup, e.Front, s.hasECH(e)) {
			if k.name == "port" {
				// Whether other ports lead to the server depends on the domain, not on the config.
				if ports[e.Link.domain()] {
					continue
				}
				ports[e.Link.domain()] = true
			}
			for _, v := range k.values {
				if !e.failed[v] {
					trials = append(trials, &trial{e: e, knob: k.name, at: attempt{setup: v, addr: e.base.addr}})
				}
			}
		}
	}
	s.update(func() { s.est[stageTune] = 12 + 0.8*float64(len(trials)) })
	done := 0
	pool(ctx, 5, trials, func(t *trial) {
		measure(t)
		s.update(func() {
			done++
			s.tested = append(s.tested, tested{t.e.Name, t.knob, t.at})
			s.p.Parts[stageTune] = 0.12 + 0.78*float64(done)/float64(len(trials))
		})
	})

	// The settings that helped are put together, and the sum has to prove itself.
	var sums []*trial
	for _, e := range alive {
		sum, helped := e.base.setup, 0
		best := map[string]*trial{}
		for _, t := range trials {
			if t.e == e && t.at.m.Works() && t.at.m.Fails == 0 && t.at.m.Score() < 0.88*e.base.m.Score() &&
				(best[t.knob] == nil || t.at.m.Score() < best[t.knob].at.m.Score()) {
				best[t.knob] = t
			}
		}
		for _, name := range []string{"port", "http", "mode", "pool", "look", "hello", "name", "mux"} {
			if t := best[name]; t != nil {
				if t.at.m.Score() < e.tuned.m.Score() {
					e.tuned = t.at
				}
				if !(sum.H3 && (name == "hello" || name == "look")) {
					sum, helped = sum.take(name, t.at.setup), helped+1
				}
			}
		}
		if helped > 1 {
			sums = append(sums, &trial{e: e, at: attempt{setup: sum, addr: e.base.addr}})
		}
	}
	pool(ctx, 3, sums, func(t *trial) {
		if measure(t); t.at.m.Fails == 0 && t.at.m.Score() < t.e.tuned.m.Score() {
			t.e.tuned = t.at
		}
	})
}

// ---- the best against each other: one at a time, nothing else running ----

type runner struct {
	e     *entry
	setup Setup
	addr  string
	m     Measure
}

func (s *search) raceStage(ctx context.Context, alive []*entry) []Pick {
	size := func(big, small int64) int64 {
		if s.saver {
			return small * megabyte
		}
		return big * megabyte
	}
	slices.SortStableFunc(alive, func(a, b *entry) int { return cmp.Compare(a.tuned.m.Score(), b.tuned.m.Score()) })
	var field []*runner
	for i, e := range alive[:min(6, len(alive))] {
		field = append(field, &runner{e: e, setup: e.tuned.setup, addr: e.tuned.addr})
		// Short trials flatter a lucky setting. For the front runners the plain setup races as well.
		if i < 3 && e.base.setup != e.tuned.setup {
			field = append(field, &runner{e: e, setup: e.base.setup, addr: e.base.addr})
		}
	}
	const light, full = 9.0, 20.0
	total := light*float64(len(field)) + full*float64(min(3, len(field))+2)
	s.update(func() { s.est[stageRace] = total })
	spent := 0.0
	trial := func(r *runner, whole bool) {
		s.update(func() { r.e.row.State = "racing" })
		var m Measure
		if t, err := OpenTunnel(s.route(r.e, r.addr, r.setup), s.line.Iface); err == nil {
			open(ctx, t.Dial, 4, 7*time.Second, &m)
			if m.Fails < m.Tries {
				if whole {
					m.Down = download(ctx, t.Dial, size(16, 6), 4*time.Second)
					m.Up = upload(ctx, t.Dial, size(12, 4), 3*time.Second)
					steady(ctx, t.Dial, 9, &m)
				} else {
					m.Down = download(ctx, t.Dial, size(8, 3), 3*time.Second)
					m.Up = upload(ctx, t.Dial, size(6, 2), 2*time.Second)
				}
			}
			t.Close()
		}
		if ctx.Err() != nil {
			return
		}
		r.m = r.m.merge(m)
		if whole {
			spent += full
		} else {
			spent += light
		}
		s.update(func() {
			s.p.Tried++
			s.p.Parts[stageRace] = min(spent/total, 1)
			r.e.row.State = "done"
			if r.e.row.M.Tries == 0 || r.m.Score() < r.e.row.M.Score() {
				r.e.row.M = r.m
			}
		})
	}
	byScore := func(a, b *runner) int { return cmp.Compare(a.m.Score(), b.m.Score()) }
	for _, r := range field {
		if ctx.Err() == nil {
			trial(r, false)
		}
	}
	slices.SortStableFunc(field, byScore)
	last := slices.Clone(field[:min(3, len(field))])
	if w := field[0]; w.e.Front { // the leader also on the next best addresses
		for _, a := range s.edges {
			if a != w.addr && len(last) < min(3, len(field))+2 {
				r := &runner{e: w.e, setup: w.setup, addr: a}
				field, last = append(field, r), append(last, r)
			}
		}
	}
	for _, r := range last {
		if ctx.Err() == nil {
			trial(r, true)
		}
	}
	slices.SortStableFunc(field, byScore)

	var picks, spare []Pick
	seen := map[string]bool{}
	for _, r := range field {
		if !r.m.Works() {
			continue
		}
		p := Pick{Config: r.e.Key, Name: r.e.Name, Addr: r.addr, Setup: r.setup, M: r.m, When: time.Now()}
		if seen[r.e.Key] {
			spare = append(spare, p)
			continue
		}
		seen[r.e.Key] = true
		picks = append(picks, p)
	}
	for _, e := range alive { // working configs that did not make the race keep their short result
		if !seen[e.Key] && e.tuned.m.Works() {
			seen[e.Key] = true
			picks = append(picks, Pick{Config: e.Key, Name: e.Name, Addr: e.tuned.addr, Setup: e.tuned.setup, M: e.tuned.m, When: time.Now()})
		}
	}
	return append(picks, spare...)
}

// again races known routes once more, one at a time, and returns the ones that work, best first.
func (s *search) again(ctx context.Context, picks []Pick) []Pick {
	s.learnKeys(ctx)
	s.update(func() {
		s.p.Parts = [stages]float64{1, 1, 1, 0}
		s.est[stageRace] = 18 * float64(len(picks))
	})
	var out []Pick
	for i, p := range picks {
		for _, e := range s.entries {
			if e.Key != p.Config || ctx.Err() != nil {
				continue
			}
			var m Measure
			if t, err := OpenTunnel(s.route(e, p.Addr, p.Setup), s.line.Iface); err == nil {
				if open(ctx, t.Dial, 4, 7*time.Second, &m); m.Fails < m.Tries {
					m.Down = download(ctx, t.Dial, 6*megabyte, 3*time.Second)
					m.Up = upload(ctx, t.Dial, 3*megabyte, 2*time.Second)
					steady(ctx, t.Dial, 6, &m)
				}
				t.Close()
			}
			if ctx.Err() == nil && m.Works() {
				p.M, p.When = m, time.Now()
				out = append(out, p)
			}
		}
		s.update(func() { s.p.Parts[stageRace] = float64(i+1) / float64(len(picks)) })
	}
	slices.SortStableFunc(out, func(a, b Pick) int { return cmp.Compare(a.M.Score(), b.M.Score()) })
	return out
}
