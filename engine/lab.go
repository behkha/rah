//go:build lab

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// LabFind runs a whole search from a list of links and prints it. Used by cmd/lab only.
func LabFind(text string, saver bool) {
	links, bad := ParseLinks(text)
	for _, b := range bad {
		fmt.Println("skipped:", b.Name, "-", b.Reason)
	}
	t0 := time.Now()
	line, err := CurrentLine()
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx := context.Background()
	id, reach := line.Look(ctx, nil)
	fmt.Printf("%5.1fs line %s (%s) %s reach=%d operator=%s key=%s\n", time.Since(t0).Seconds(), line.Iface, line.Kind, line.IP, reach, id.Name, id.Key)
	pw, err := plainWay(line)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer pw.Close()
	configs := gather(links, serverNames(ctx, links, pw.Dial, nil), nil)
	fmt.Printf("%5.1fs %d links, %d configs\n", time.Since(t0).Seconds(), len(links), len(configs))
	for _, c := range configs {
		fmt.Printf("        %-22s front=%-5v %s/%s port %d, %d addresses\n", c.Name, c.Front, c.Link.Network, c.Link.Security, c.Link.Port, len(c.Addrs))
	}
	s := newSearch(line, pw.Dial, configs, Network{}, nil, saver)
	s.onFirst = func(r Route) {
		fmt.Printf("%5.1fs ONLINE with %s: %s\n", time.Since(t0).Seconds(), r.Link.Name, r.Setup.Words())
	}
	last := [stages]bool{}
	s.report = func(p Progress) {
		for i, name := range []string{"pages over every config", "and over other addresses", "side by side", "alone"} {
			if p.Parts[i] > 0 && !last[i] {
				last[i] = true
				fmt.Printf("%5.1fs %s, %d s left\n", time.Since(t0).Seconds(), name, p.Left)
			}
		}
	}
	from := time.Now()
	picks, dead, err := s.run(ctx)
	fmt.Printf("%5.1fs finished %v, %d silent, ECH keys for %d domains, %d addresses answer, the line carried %.0f down and %.0f up\nthe search took %.1f s\n",
		time.Since(t0).Seconds(), err, len(dead), len(s.ech), len(s.edges), s.down, s.up, time.Since(from).Seconds())
	s.table(nil)
	if out := os.Getenv("PICKS"); out != "" {
		b, _ := json.Marshal(picks)
		os.WriteFile(out, b, 0o600)
	}
	list := func(picks []Pick) {
		for i, p := range picks {
			fmt.Printf("%2d. %-18s %-15s %-52s %s\n", i+1, p.Name, p.Addr, p.Setup.Words(), p.M.show())
		}
	}
	list(picks)
	if os.Getenv("LAB") == "again" && len(picks) > 1 { // what the app does when pages have become slow, with the second one in use
		from = time.Now()
		s = newSearch(line, pw.Dial, configs, Network{Picks: picks}, &picks[1], saver)
		best := s.again(ctx, picks[:min(4, len(picks))])
		fmt.Printf("the best known ones again took %.1f s\n", time.Since(from).Seconds())
		list(best)
		from = time.Now()
		picks, _, _ = s.run(ctx) // and a full one after that, on a network it knows
		fmt.Printf("a full search after that took %.1f s\n", time.Since(from).Seconds())
		list(picks)
	}
}

func (m Measure) show() string {
	return fmt.Sprintf("down %5.1f up %5.1f first %.2f open %.2f fails %d/%d score %.2f", m.Down, m.Up, m.First, m.Open, m.Fails, m.Tries, m.Score())
}

// table prints the routes that took part in the race, with what they are really worth where that is known.
func (s *search) table(truth func(Route) Measure) {
	s.each(func(r *runner) {
		if r.share == 0 && !r.alone {
			return
		}
		fmt.Printf("   %-18s %-15s %-52s %s  beside others %.1f", r.e.Name, r.addr, r.setup.Words(), r.m.show(), r.share)
		if r.alone {
			fmt.Print(", measured alone")
		}
		if truth != nil {
			t := truth(Route{Link: r.e.Link, Front: r.e.Front, Addr: r.addr, Setup: r.setup})
			fmt.Printf("   really %.0f/%.0f, %.2f", t.Down, t.Up, t.Score())
		}
		fmt.Println()
	})
}
