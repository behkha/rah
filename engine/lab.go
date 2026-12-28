//go:build lab

package engine

import (
	"context"
	"fmt"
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
	id, reach := line.Look(ctx)
	fmt.Printf("%5.1fs line %s (%s) %s reach=%d operator=%s key=%s\n", time.Since(t0).Seconds(), line.Iface, line.Kind, line.IP, reach, id.Name, id.Key)
	pw, err := plainWay(line)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer pw.Close()
	configs := gather(links, serverNames(ctx, links, pw.Dial), nil)
	fmt.Printf("%5.1fs %d links, %d configs\n", time.Since(t0).Seconds(), len(links), len(configs))
	for _, c := range configs {
		fmt.Printf("        %-22s front=%-5v %s/%s port %d, %d addresses\n", c.Name, c.Front, c.Link.Network, c.Link.Security, c.Link.Port, len(c.Addrs))
	}
	s := newSearch(line, pw.Dial, configs, Network{}, saver)
	s.onFirst = func(r Route) {
		fmt.Printf("%5.1fs ONLINE with %s: %s\n", time.Since(t0).Seconds(), r.Link.Name, r.Setup.Words())
	}
	last := ""
	s.report = func(p Progress) {
		line := fmt.Sprintf("%3.0f%% %3.0f%% %3.0f%% %3.0f%%  left %3ds", p.Parts[0]*100, p.Parts[1]*100, p.Parts[2]*100, p.Parts[3]*100, p.Left/10*10)
		if line != last {
			last = line
			fmt.Printf("%5.1fs %s  tried %d\n", time.Since(t0).Seconds(), line, p.Tried)
		}
	}
	picks, dead, err := s.run(ctx)
	fmt.Printf("%5.1fs finished %v, %d silent, ECH keys for %d domains, tried %d\n", time.Since(t0).Seconds(), err, len(dead), len(s.ech), s.p.Tried)
	show := func(m Measure) string {
		return fmt.Sprintf("down %5.1f up %5.1f first %.2f open %.2f fails %d/%d stalls %d/%d score %.1f", m.Down, m.Up, m.First, m.Open, m.Fails, m.Tries, m.Stall, m.Secs, m.Score())
	}
	for _, e := range s.entries {
		fmt.Printf("   %-18s", e.Name)
		for _, a := range e.passed {
			fmt.Printf("  [%s] %.2f/%.2f", a.setup.Words(), a.m.First, a.m.Open)
		}
		fmt.Println()
		if e.base.m.Tries > 0 {
			fmt.Printf("      base  %-46s %s\n", e.base.setup.Words(), show(e.base.m))
			fmt.Printf("      tuned %-46s %s\n", e.tuned.setup.Words(), show(e.tuned.m))
		}
	}
	for _, t := range s.tested {
		fmt.Printf("   try %-16s %-6s %-58s %s\n", t.name, t.knob, t.at.setup.Words(), show(t.at.m))
	}
	for i, p := range picks {
		fmt.Printf("%2d. %-18s %-15s %s\n        %s\n", i+1, p.Name, p.Addr, p.Setup.Words(), show(p.M))
	}
}
