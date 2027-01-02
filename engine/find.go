package engine

import (
	"context"
	"slices"
	"sync"
	"time"
)

// finding is a search under way.
type finding struct {
	cancel context.CancelFunc
	key    string // the network and line it runs on
	lineNo int
	again  bool          // only the best known routes, once more
	asked  bool          // the person wants it
	wide   bool          // it looked for open addresses first, see open.go
	opened *Opened       // and how that went
	beside bool          // it only asks whether anything gets through but the name lookups in use, see prepare
	part   bool          // the person chose which configs it looks at
	looks  []*Config     // what it looks at
	along  string        // the config in use, when it is not among those and runs along to be compared with them
	got    chan struct{} // closed when a first route is known
	first  Pick
	once   sync.Once
	done   chan struct{} // closed when it has tidied up

	mu    sync.Mutex
	ended bool
}

func (f *finding) end() {
	f.mu.Lock()
	f.ended = true
	f.mu.Unlock()
	f.cancel()
}

func (f *finding) over() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.ended }

// offer is the result of a search, for keep to look at.
type offer struct {
	key    string
	lineNo int
	picks  []Pick
	left   map[string]bool // the configs it did not look at
	asked  bool            // as in finding: the person wants to know what came of it
	along  string
}

// Phone lines are usually paid by volume.
var byVolume = map[string]bool{"as44244": true, "as197207": true, "as57218": true, "as209596": true}

// Find starts a full search for the person.
func (a *App) Find() {
	a.set(func() { a.note = nil })
	go func() {
		for f := a.search(false, true); f != nil && f.over(); f = a.search(false, true) {
			<-f.done // one that was just stopped is still tidying up
		}
	}()
}

// Choose says which configs searches look at from now on, also those the app starts by itself. Where only a part of a
// subscription is chosen, or of the links added by hand, the store holds the keys of that part, under the subscription's
// address or "". What is not in there counts as a whole, with whatever its provider changes about it later.
func (a *App) Choose(keys []string) {
	on, part := map[string]bool{}, map[string][]string{}
	for _, k := range keys {
		on[k] = true
	}
	a.mu.Lock()
	configs := a.configs
	here, _ := a.store.network(a.id.Key)
	a.mu.Unlock()
	if here.All && !slices.ContainsFunc(configs, func(c *Config) bool { return !on[c.Key] }) {
		return // "Try all" has ticked them for this network. Whoever leaves it at that chooses nothing new for the others
	}
	for _, c := range configs {
		if !on[c.Key] {
			part[c.Link.Sub] = []string{}
		}
	}
	for _, c := range configs {
		if list, some := part[c.Link.Sub]; some && on[c.Key] {
			part[c.Link.Sub] = append(list, c.Key)
		}
	}
	a.store.change(func(d *data) {
		d.Chosen = part
		for _, n := range d.Networks {
			n.All = false
		}
	})
}

// chosen lists the configs searches look at, and says whether others are left out. Call with mu held.
func (a *App) chosen() (list []*Config, part bool) {
	n, _ := a.store.network(a.id.Key)
	a.store.read(func(d *data) {
		on := map[string]bool{}
		for _, keys := range d.Chosen {
			for _, k := range keys {
				on[k] = true
			}
		}
		for _, c := range a.configs {
			if _, some := d.Chosen[c.Link.Sub]; !some || on[c.Key] {
				list = append(list, c)
			}
		}
	})
	if n.All || len(list) == 0 { // or nothing of the choice is left, after a subscription has changed for example
		return a.configs, false
	}
	return list, len(list) < len(a.configs)
}

// noneOf is what to say when nothing gets through. again repeats what was tried. After only a part the rest is worth more.
func noneOf(part bool, where, again string) *Note {
	if part {
		return &Note{Kind: "warn", Text: "None of the configs you chose " + where + ".", Label: "Try all", Do: "all"}
	}
	return &Note{Kind: "warn", Text: "None of your configs " + where + ".", Label: "Try again", Do: again}
}

// StopFind ends a search. What it had measured is dropped, the earlier results stay.
func (a *App) StopFind() {
	a.set(func() {
		if a.find != nil {
			a.find.end()
		}
		a.progress = nil
	})
}

// search starts a search on the current line, or returns the one under way. again only races the best known routes once
// more, asked says that the person wants it. It returns nil when there is nothing to search on.
func (a *App) search(again, asked bool) *finding {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.find != nil {
		return a.find
	}
	if !a.passable() || a.root.Err() != nil || a.plain == nil || len(a.configs) == 0 {
		return nil
	}
	a.endPings() // the two would get in each other's way
	ctx, cancel := context.WithCancel(a.root)
	f := &finding{cancel: cancel, key: a.id.Key, lineNo: a.lineNo, again: again, asked: asked, got: make(chan struct{}), done: make(chan struct{})}
	a.find = f
	n, _ := a.store.network(f.key)
	s := a.prepare(f, n, again)
	note("search: starts, %d of %d configs, only the best known again %v", len(f.looks), len(a.configs), again)
	go a.runSearch(ctx, f, s, n)
	return f
}

// prepare makes the search for a finding: what it looks at, and what it tells on the way. Call with mu held.
func (a *App) prepare(f *finding, n Network, again bool) *search {
	var configs []*Config
	configs, f.part = a.chosen()
	add := func(key string) bool {
		c := a.config(key)
		if c == nil || slices.Contains(configs, c) {
			return false
		}
		configs = append(slices.Clip(configs), c) // a copy: the list may be the app's own
		return true
	}
	var now *Pick
	if a.phase == On && a.now != nil {
		if now = a.now; add(now.Config) && f.asked {
			f.along = now.Config
		}
	}
	if again {
		for _, p := range n.Picks[:min(4, len(n.Picks))] {
			add(p.Config)
		}
	}
	if now != nil && !f.asked {
		if c := a.config(now.Config); c != nil && c.Link.zone != "" { // measuring that as well would take the little it carries from the person
			f.beside, now = true, nil
			configs = slices.DeleteFunc(slices.Clone(configs), func(c *Config) bool { return c.Link.zone != "" })
		}
	}
	if a.reach != ReachWorld { // the others have no chance now
		configs = slices.DeleteFunc(slices.Clone(configs), func(c *Config) bool { return !c.direct() })
	}
	f.looks = configs
	s := newSearch(a.line, a.plain.Dial, configs, n, now, a.line.Kind == "mobile" || byVolume[f.key])
	s.on(a.reach != ReachWorld)
	s.report = func(p Progress) {
		if p.Open = f.opened; !f.over() {
			a.set(func() { a.progress = &p })
		}
	}
	s.onFirst = func(r Route) {
		for _, c := range configs {
			if c.Link == r.Link {
				f.once.Do(func() {
					f.first = Pick{Config: c.Key, Name: c.Name, Addr: r.addr(), Setup: r.Setup}
					close(f.got)
				})
			}
		}
	}
	return s
}

func (a *App) runSearch(ctx context.Context, f *finding, s *search, n Network) {
	offered, t0 := false, time.Now()
	defer func() {
		f.cancel()
		a.set(func() { a.find, a.progress = nil, nil; a.now = a.standing() })
		close(f.done)
		if offered { // else keep, which may be pausing after a failure, would start the next search at once
			ring(a.wake)
		}
	}()
	var picks []Pick
	var dead []string
	var err error
	if f.again && len(n.Picks) > 0 {
		picks = s.again(ctx, n.Picks[:min(4, len(n.Picks))])
	}
	partly := len(picks) > 0
	if !partly {
		picks, dead, err = s.run(ctx)
	}
	a.mu.Lock()
	stale := a.lineNo != f.lineNo || a.id.Key != f.key
	a.mu.Unlock()
	if ctx.Err() != nil || stale {
		note("search: stopped after %.0f s", time.Since(t0).Seconds())
		return
	}
	if err != nil {
		note("search: nothing got through in %.0f s: %v", time.Since(t0).Seconds(), err)
		a.set(func() {
			if a.phase != Connecting && !f.beside { // else keep explains it, or it was to be expected
				a.note = noneOf(f.part, "got through in this search", map[bool]string{false: "find", true: "scan"}[f.wide])
			}
		})
		return
	}
	picks = slices.DeleteFunc(picks, func(p Pick) bool { return a.has(p.Config) == nil }) // removed meanwhile
	note("search: done in %.0f s, %d routes work, %d configs silent", time.Since(t0).Seconds(), len(picks), len(dead))
	note("search: %s", s.said())
	for i, p := range picks[:min(3, len(picks))] {
		note("search: no. %d is %s, page %.2f s, down %.0f, up %.0f Mbit/s, %d of %d pages missing", i+1, a.words(p), p.M.Open, p.M.Down, p.M.Up, p.M.Fails, p.M.Tries)
	}
	left := map[string]bool{} // what it did not look at: that stays as it was
	a.mu.Lock()
	for _, c := range a.configs {
		left[c.Key] = !slices.ContainsFunc(s.entries, func(e *entry) bool { return e.Key == c.Key })
	}
	a.mu.Unlock()
	a.store.change(func(d *data) {
		n := d.Networks[f.key]
		if n == nil {
			return // forgotten meanwhile
		}
		if partly {
			rest := slices.DeleteFunc(slices.Clone(n.Picks), func(p Pick) bool { return slices.ContainsFunc(picks, p.same) })
			n.Picks = append(slices.Clone(picks), rest...)
			return
		}
		n.Picks = together(picks, slices.DeleteFunc(n.Picks, func(p Pick) bool { return !left[p.Config] }))
		n.Dead = append(dead, slices.DeleteFunc(n.Dead, func(k string) bool { return !left[k] })...)
		n.Checked = time.Now()
	})
	a.set(func() { a.offer = &offer{f.key, f.lineNo, picks, left, f.asked, f.along} })
	offered = true
}

// together puts what a search found and what is known about the configs it did not look at into one order: best first, spare
// addresses last. What was measured days ago comes after what was measured now, however good it was then.
func together(found, others []Pick) []Pick {
	var fresh, old, all, spare []Pick
	for _, p := range others {
		if time.Since(p.When) > freshFor {
			old = append(old, p)
		} else {
			fresh = append(fresh, p)
		}
	}
	for _, p := range found { // both are in order already
		for len(fresh) > 0 && fresh[0].M.Score() < p.M.Score() {
			all, fresh = append(all, fresh[0]), fresh[1:]
		}
		all = append(all, p)
	}
	seen := map[string]bool{}
	all = slices.DeleteFunc(slices.Concat(all, fresh, old), func(p Pick) bool {
		if seen[p.Config] {
			spare = append(spare, p)
			return true
		}
		seen[p.Config] = true
		return false
	})
	return append(all, spare...)
}

// firstFromSearch returns the first route a full search lets a page through on. The search goes on.
func (a *App) firstFromSearch(ctx context.Context) (Pick, bool) {
	for ctx.Err() == nil {
		f := a.search(false, false)
		if f == nil {
			return Pick{}, false
		}
		if f.again { // it has nothing new to find
			f.end()
		}
		if !f.over() {
			select {
			case <-f.got:
			case <-f.done:
			case <-ctx.Done():
				return Pick{}, false
			}
			select { // both may have happened at once
			case <-f.got:
				if a.has(f.first.Config) != nil {
					return f.first, true
				}
				f.end() // removed since then, and it names no other
			default:
			}
			if !f.over() {
				return Pick{}, false
			}
		}
		select { // stopped, by a change of line for example: let it tidy up, then start afresh
		case <-f.done:
		case <-ctx.Done():
		}
	}
	return Pick{}, false
}
