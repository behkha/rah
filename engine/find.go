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
}

// Phone lines are usually paid by volume.
var byVolume = map[string]bool{"as44244": true, "as197207": true, "as57218": true, "as209596": true}

// Find starts a full search for the person.
func (a *App) Find() {
	a.set(func() { a.note = nil })
	go func() {
		for f := a.search(false); f != nil && f.over(); f = a.search(false) {
			<-f.done // one that was just stopped is still tidying up
		}
	}()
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
// more. It returns nil when there is nothing to search on.
func (a *App) search(again bool) *finding {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.find != nil {
		return a.find
	}
	if a.root == nil || a.root.Err() != nil || !a.known || !a.haveLine || a.reach != ReachWorld || a.plain == nil || len(a.configs) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(a.root)
	f := &finding{cancel: cancel, key: a.id.Key, lineNo: a.lineNo, again: again, got: make(chan struct{}), done: make(chan struct{})}
	a.find = f
	configs := a.configs
	n, _ := a.store.network(f.key)
	s := newSearch(a.line, a.plain.Dial, configs, n, a.line.Kind == "mobile" || byVolume[f.key])
	s.report = func(p Progress) {
		if !f.over() {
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
	note("search: starts, %d configs, only the best known again %v", len(configs), again)
	go a.runSearch(ctx, f, s, n)
	return f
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
			if a.phase != Connecting { // else keep explains it
				a.note = &Note{Kind: "warn", Text: "None of your configs got through in this search.", Label: "Try again", Do: "find"}
			}
		})
		return
	}
	note("search: done in %.0f s, %d routes work, %d configs silent", time.Since(t0).Seconds(), len(picks), len(dead))
	for i, p := range picks[:min(3, len(picks))] {
		note("search: no. %d is %s, page %.2f s, down %.0f, up %.0f Mbit/s, %d of %d pages missing", i+1, a.words(p), p.M.Open, p.M.Down, p.M.Up, p.M.Fails, p.M.Tries)
	}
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
		n.Picks, n.Dead, n.Checked = picks, dead, time.Now()
	})
	a.set(func() { a.offer = &offer{f.key, f.lineNo, picks} })
	offered = true
}

// firstFromSearch returns the first route a full search lets a page through on. The search goes on.
func (a *App) firstFromSearch(ctx context.Context) (Pick, bool) {
	for ctx.Err() == nil {
		f := a.search(false)
		if f == nil {
			return Pick{}, false
		}
		if f.again { // it has nothing new to find
			f.end()
		}
		if !f.over() {
			select {
			case <-f.got:
				return f.first, true
			case <-f.done:
			case <-ctx.Done():
				return Pick{}, false
			}
			select { // both may have happened at once
			case <-f.got:
				return f.first, true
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
