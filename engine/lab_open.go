//go:build lab

package engine

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// LabOpen compares the two ways to search on the real line: the usual one, and the one that looks for open addresses first. SHUT lists
// addresses that count as shut, to see what happens on a day when none of the known ones is open.
func LabOpen(text string) {
	shut := strings.Fields(os.Getenv("SHUT"))
	links, _ := ParseLinks(text)
	line, err := CurrentLine()
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx := context.Background()
	pw, err := plainWay(line)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer pw.Close()
	configs := gather(links, serverNames(ctx, links, pw.Dial, nil), nil)
	knock := func(ctx context.Context, a string) bool { return !slices.Contains(shut, a) && greet(ctx, line, a) }
	run := func(name string, given []string) {
		t0 := time.Now()
		s := newSearch(line, pw.Dial, configs, Network{}, nil, false)
		s.greet, s.given = knock, given
		real := s.open
		s.open = func(r Route) (tunnel, error) {
			if slices.Contains(shut, r.addr()) {
				r.Addr = "192.0.2.1" // nobody is there
			}
			return real(r)
		}
		s.onFirst = func(r Route) { fmt.Printf("   first page after %.1f s over %s\n", time.Since(t0).Seconds(), r.addr()) }
		picks, _, err := s.run(ctx)
		fmt.Printf("%s: %.1f s, %v, %s\n", name, time.Since(t0).Seconds(), err, s.said())
		for _, p := range picks[:min(3, len(picks))] {
			fmt.Printf("   %-16s %-15s %-44s %s\n", p.Name, p.Addr, p.Setup.Words(), p.M.show())
		}
	}
	if os.Getenv("ONLY") != "scan" {
		run("the usual search", nil)
	}
	t0, last := time.Now(), Opened{}
	open := openEdges(ctx, knock, nil, func(o Opened) { last = o })
	fmt.Printf("open addresses: %d of %d tried, in %.1f s: %s\n", len(open), last.Tried, time.Since(t0).Seconds(), strings.Join(open, " "))
	id, reach := line.Look(ctx, open)
	fmt.Printf("over them the line is %q, reach %d\n", id.Name, reach)
	if len(open) > 0 {
		run("the search over these", open)
	}
}
