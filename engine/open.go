package engine

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"
	"time"
)

// On some days a line is cut off from nearly all of the world. The five addresses that say whose line it is stay silent then, and so do
// the 200 a search tries. A few of Cloudflare's are open all the same: on 2027-01-02 one in forty of them, and one in fourteen of those
// that well-known sites have. They stayed open, and the shut ones stayed shut.
//
// So there is a second way to search, which the person starts: it knocks on many more addresses, those of well-known sites first, until
// it has enough that are open. The usual search then runs over these. Nothing starts it by itself, and the usual search knows nothing of it.

const (
	openEnough = 16 // to choose among
	openFew    = 5  // will do once it has looked for openSoon
	openSoon   = 5 * time.Second
	openAtMost = 1600
	openAtOnce = 160 // a home router loses track of more
)

// Opened is how far the look for open addresses is.
type Opened struct {
	Tried int     `json:"tried"`
	Found int     `json:"found"`
	Part  float64 `json:"part"` // 0 to 1, by whichever of the two ends it first
}

func opened(tried, found int) Opened {
	return Opened{tried, found, min(1, max(float64(found)/openEnough, float64(tried)/openAtMost))}
}

// openEdges knocks on Cloudflare addresses, those in first before all others, until enough are open. They come back quickest first.
func openEdges(ctx context.Context, greet func(context.Context, string) bool, first []string, tell func(Opened)) []string {
	sites := slices.Clone(siteEdges)
	rand.Shuffle(len(sites), func(i, j int) { sites[i], sites[j] = sites[j], sites[i] })
	list := slices.Concat(first, sites)
	list = append(list, randomEdges(max(0, openAtMost-len(list)))...)
	seen := map[string]bool{}
	list = slices.DeleteFunc(list, func(a string) bool {
		twice := seen[a]
		seen[a] = true
		return twice || !opensPages(a)
	})
	type open struct {
		addr string
		took time.Duration
	}
	var mu sync.Mutex
	var found []open
	var told time.Time
	tried := 0
	knocks, enough := context.WithCancel(ctx)
	defer enough()
	late := false
	defer time.AfterFunc(openSoon, func() {
		mu.Lock()
		defer mu.Unlock()
		if late = true; len(found) >= openFew {
			enough()
		}
	}).Stop()
	pool(knocks, openAtOnce, list, func(a string) {
		t0 := time.Now()
		ok := greet(knocks, a)
		mu.Lock()
		defer mu.Unlock()
		if !ok && knocks.Err() != nil {
			return
		}
		if tried++; ok {
			if found = append(found, open{a, time.Since(t0)}); len(found) >= openEnough || late && len(found) >= openFew {
				enough()
			}
		}
		if ok || time.Since(told) > 250*time.Millisecond {
			told = time.Now()
			tell(opened(tried, len(found)))
		}
	})
	tell(opened(tried, len(found)))
	slices.SortFunc(found, func(a, b open) int { return cmp.Compare(a.took, b.took) })
	out := make([]string, len(found))
	for i, o := range found {
		out[i] = o.addr
	}
	return out
}

// apart picks n addresses to begin on, the quickest of different networks before more of the same.
func apart(addrs []string, n int) (out []string) {
	for _, same := range []bool{false, true} {
		for _, a := range addrs {
			if len(out) < n && !slices.Contains(out, a) && (same || !slices.ContainsFunc(out, func(b string) bool { return a[:6] == b[:6] })) {
				out = append(out, a)
			}
		}
	}
	return
}

// Scan starts the second way to search. It takes the place of a search under way. connect means over whatever it finds.
func (a *App) Scan(connect bool) {
	if connect {
		a.store.change(func(d *data) { d.WasOn = true })
	}
	a.set(func() {
		if a.note = nil; connect {
			a.want = true
		}
	})
	go func() {
		for {
			a.mu.Lock()
			f := a.find
			a.mu.Unlock()
			if f == nil {
				if a.scan() {
					return
				}
				continue // somebody was quicker
			}
			f.end()
			<-f.done
		}
	}()
}

// scan is false when a search is under way.
func (a *App) scan() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.find != nil {
		return false
	}
	if a.root == nil || a.root.Err() != nil || !a.haveLine || a.plain == nil || !a.fronts() {
		return true // there is nothing to look for, or nowhere to look
	}
	a.endPings()
	ctx, cancel := context.WithCancel(a.root)
	f := &finding{cancel: cancel, key: a.id.Key, lineNo: a.lineNo, asked: true, wide: true, got: make(chan struct{}), done: make(chan struct{})}
	a.find = f
	// What worked here before comes first, then what the links say.
	var first []string
	n, _ := a.store.network(f.key)
	for _, p := range n.Picks {
		first = append(first, p.Addr)
	}
	for _, c := range a.configs {
		if c.Front {
			first = append(first, c.Addrs...)
		}
	}
	go a.runScan(ctx, f, a.line, slices.Concat(a.open, first, knownEdges))
	return true
}

// grouped writes a number below a million as people do: 1,600.
func grouped(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%d,%03d", n/1000, n%1000)
}

// fronts says whether any config goes through Cloudflare. Call with mu held.
func (a *App) fronts() bool {
	return slices.ContainsFunc(a.configs, func(c *Config) bool { return c.Front })
}

func (a *App) runScan(ctx context.Context, f *finding, line Line, first []string) {
	over := func(n *Note) {
		f.cancel()
		a.set(func() {
			a.find, a.progress = nil, nil
			a.now = a.standing()
			if n != nil {
				a.note = n
			}
		})
		close(f.done)
	}
	t0, last := time.Now(), Opened{}
	note("open addresses: looking for some")
	open := openEdges(ctx, func(ctx context.Context, addr string) bool { return greet(ctx, line, addr) }, first, func(o Opened) {
		f.opened = &o // the knocks are over when prepare reads it
		if last = o; !f.over() {
			a.set(func() { a.progress = &Progress{Open: &o, Rows: []Row{}} })
		}
	})
	note("open addresses: %d of the %d tried, in %.0f s", len(open), last.Tried, time.Since(t0).Seconds())
	if ctx.Err() != nil {
		over(nil)
		return
	}
	a.mu.Lock()
	same, lost := a.lineNo == f.lineNo, a.reach != ReachWorld
	if same {
		a.open = open
	}
	others := slices.ContainsFunc(a.configs, (*Config).direct)
	a.mu.Unlock()
	if len(open) == 0 {
		n := &Note{Kind: "warn", Text: fmt.Sprintf("None of %s Cloudflare addresses is open now.", grouped(last.Tried)), Label: "Scan again", Do: "scan"}
		if !same || !others {
			over(n)
			return
		}
		a.set(func() { a.note = n })
		lost = false // and the search goes on with the configs that need none of them, down to the last resort
		ring(a.wake) // whoever wants to connect takes the first that gets through
	}
	if same && lost {
		a.lookAt(ctx, line) // over one of these it shows whose line it is, and that there is a way out
	}
	a.mu.Lock()
	if same = a.lineNo == f.lineNo && ctx.Err() == nil; !same {
		a.mu.Unlock()
		over(nil)
		return
	}
	f.key = a.id.Key
	n, _ := a.store.network(f.key)
	s := a.prepare(f, n, false)
	s.given = open
	a.mu.Unlock()
	a.runSearch(ctx, f, s, n)
}
