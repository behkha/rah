package engine

import (
	"context"
	"errors"
	"slices"
	"time"
)

// pong is what the last ping of a config on this line found.
type pong struct {
	ms   int  // to the far end and back, -1 when there was no answer, 0 when it was never asked
	wait bool // asked, and nothing heard yet
}

// pinging is what all pings under way have in common.
type pinging struct {
	ctx  context.Context
	end  context.CancelFunc
	runs int
}

// Ping measures the way through configs to the far end and back: through those with the given keys, or all of them. It tries
// only what is known or likely to work and loads nothing large, so it takes seconds. How fast a config is, only a search can
// say.
func (a *App) Ping(keys []string) (err error) {
	var p *pinging
	var list []*Config
	a.set(func() {
		switch {
		case a.root == nil || !a.known || !a.haveLine || a.reach != ReachWorld:
			err = errors.New("there is no internet at the moment")
		case a.find != nil:
			err = errors.New("a search is running and would be disturbed")
		}
		if err != nil {
			return
		}
		for _, c := range a.configs {
			if was := a.pings[c.Key]; !was.wait && (len(keys) == 0 || slices.Contains(keys, c.Key)) {
				a.pings[c.Key] = pong{was.ms, true}
				list = append(list, c)
			}
		}
		if len(list) == 0 {
			return
		}
		if a.pinging == nil {
			a.pinging = &pinging{}
			a.pinging.ctx, a.pinging.end = context.WithCancel(a.root)
		}
		p = a.pinging
		p.runs++
	})
	if p != nil {
		go a.runPings(p, list)
	}
	return
}

func (a *App) runPings(p *pinging, list []*Config) {
	t0, times := time.Now(), make(chan float64, len(list))
	pool(p.ctx, 20, list, func(c *Config) {
		ms := a.ping(p.ctx, c)
		a.set(func() {
			if p.ctx.Err() != nil {
				return // ended, by a change of line for example
			}
			if a.pings[c.Key] = (pong{ms: ms}); ms > 0 {
				times <- float64(ms)
			}
		})
	})
	stopped := p.ctx.Err() != nil
	a.set(func() {
		if p.runs--; p.runs == 0 && a.pinging == p {
			a.endPings()
		}
	})
	close(times)
	var all []float64
	for ms := range times {
		all = append(all, ms)
	}
	note("ping: %d of %d configs answer, median %.0f ms, done in %.1f s, stopped %v", len(all), len(list), median(all), time.Since(t0).Seconds(), stopped)
}

// EndPing stops all pings. What was heard so far stays.
func (a *App) EndPing() { a.set(a.endPings) }

// endPings is EndPing with mu held.
func (a *App) endPings() {
	if a.pinging != nil {
		a.pinging.end()
		a.pinging = nil
	}
	for k, p := range a.pings {
		a.pings[k] = pong{ms: p.ms}
	}
}

// ping returns the milliseconds through one config and back, or -1. The route in use and the ones that worked here before go
// first, then the likeliest others. Each has a short start before the next one joins in.
func (a *App) ping(ctx context.Context, c *Config) int {
	a.mu.Lock()
	key, iface, now := a.id.Key, a.line.Iface, a.now
	a.mu.Unlock()
	n, _ := a.store.network(key)
	known := n.Picks
	if now != nil {
		known = append([]Pick{*now}, known...)
	}
	var ways []Pick
	for _, p := range append(known, guesses(c, n.Picks)...) {
		if p.Config == c.Key && len(ways) < 4 && !slices.ContainsFunc(ways, p.same) {
			ways = append(ways, p)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	silence, heard := context.WithCancel(ctx) // over with the first answer: whoever has not started by then need not
	defer heard()
	answers := make(chan time.Duration, len(ways))
	for i, p := range ways {
		go func() {
			if pause(silence, time.Duration(i)*700*time.Millisecond); silence.Err() == nil {
				if r, ok := a.route(ctx, p); ok {
					answers <- roundTrip(ctx, r, iface, heard)
					return
				}
			}
			answers <- 0
		}()
	}
	for range ways {
		if d := <-answers; d > 0 {
			return max(1, int(d.Milliseconds()))
		}
	}
	return -1
}

// roundTrip asks for the same tiny page eight times over one connection. The first answer pays for setting the connection up,
// the quickest of the others is the way there and back: what other apps call the ping or the delay. Eight, because the core
// now and then sends over a new connection where XHTTP has none free, which costs a round more. 0 when nothing answers.
// heard is called when something does.
func roundTrip(ctx context.Context, r Route, iface string, heard func()) (best time.Duration) {
	t, err := OpenTunnel(r, iface)
	if err != nil {
		return 0
	}
	defer t.Close()
	c := browser(t.Dial, false, 6*time.Second)
	defer c.CloseIdleConnections()
	for range 8 {
		d, err := get204(ctx, c)
		if err != nil {
			break
		}
		if heard(); best == 0 || d < best {
			best = d
		}
	}
	return best
}
